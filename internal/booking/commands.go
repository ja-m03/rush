package booking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"rush/internal/admission"
	"rush/internal/id"

	"github.com/jackc/pgx/v5"
)

// Every path takes its locks in this order, so no two can wait in a circle:
//
//  1. the buyer, which also covers all of that buyer's idempotency keys
//  2. the buyer's ticket, in a run with a waiting room
//  3. seat rows, sorted by seat ID when a command needs two
//  4. reservation rows, only ever changed by whoever holds their seat's lock
//
// The sweeper has no buyer and starts at 3. A payment answer locks its job
// first and then continues at 3, see Settle.

// Hold claims one seat for one buyer. With a waiting room it needs a grant that
// is still good at the moment the seat is decided.
func (s *Service) Hold(ctx context.Context, a Actor, seatID, key string) (Outcome, error) {
	return s.command(ctx, a, "hold", key, seatID, func(tx pgx.Tx, out *Outcome) error {
		pass, err := admission.Check(ctx, tx, a.RunID, a.BuyerID)
		if err != nil {
			return err
		}
		if pass.State != admission.Admitted && pass.Needed { // must not make others wait for a seat row
			out.SeatID = seatID
			if out.DecidedAt, err = s.now(ctx, tx); err != nil {
				return err
			}
			refuseUnadmitted(pass, out)
			return nil
		}
		// The buyer may still have a hold on another seat that ran out but was
		// not cleaned up, or an unpaid checkout. Closing it needs that seat's lock too. The buyer lock
		// means no new hold can appear between this look and the lock.
		wanted := []string{seatID}
		var other string
		err = tx.QueryRow(ctx, `SELECT seat_id FROM reservations WHERE run_id = $1 AND buyer_id = $2 AND `+active,
			a.RunID, a.BuyerID).Scan(&other)
		switch {
		case err == nil && other != seatID:
			wanted = append(wanted, other)
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		seats, decided, err := s.lockSeats(ctx, tx, a.RunID, out.CommandID, wanted)
		if err != nil {
			return err
		}
		out.SeatID, out.DecidedAt, out.Status = seatID, decided, 409
		var target *lockedSeat
		mine := "" // the state of what this buyer already has
		for _, seat := range seats {
			if seat.id == seatID {
				target, out.SeatVersion = seat, seat.version
			}
			if seat.buyerID == a.BuyerID {
				mine = seat.state
			}
		}
		switch {
		case target == nil:
			out.Status, out.Code = 404, CodeSeatNotFound
		case !pass.Good(decided):
			refuseUnadmitted(pass, out)
		case mine == confirmed:
			out.Code = CodeBuyerHasOrder
		case mine != "":
			out.Code = CodeBuyerHasHold
		case target.holdID != "":
			out.Code = CodeSeatUnavailable
		default:
			return claim(ctx, tx, a, pass.Ticket, out)
		}
		return nil
	})
}

func refuseUnadmitted(pass admission.Pass, out *Outcome) {
	switch pass.State {
	case admission.Served:
		out.Status, out.Code = 409, CodeBuyerHasOrder
	case admission.SoldOut:
		out.Status, out.Code = 409, CodeSoldOut
	case admission.Admitted, admission.Lapsed:
		out.Status, out.Code = 410, CodeGrantExpired
	default:
		out.Status, out.Code = 403, CodeNotAdmitted
	}
}

// Cancel gives a live hold back. Only its owner can, and only before the
// deadline.
func (s *Service) Cancel(ctx context.Context, a Actor, holdID, key string) (Outcome, error) {
	return s.command(ctx, a, "cancel", key, holdID, func(tx pgx.Tx, out *Outcome) error {
		seat, err := s.ownHold(ctx, tx, a, holdID, out)
		if err != nil || seat == nil {
			return err
		}
		if seat.holdID != holdID || seat.state != held {
			return refuseEnded(ctx, tx, a.RunID, holdID, out)
		}
		if err := release(ctx, tx, a.RunID, cause{command: out.CommandID}, seat, "CANCELLED", out.DecidedAt); err != nil {
			return err
		}
		out.Status, out.SeatVersion = 200, seat.version
		return nil
	})
}

// ownHold locks the seat behind a hold that this buyer wants to act on. It
// returns no seat when the answer is already settled: there is no such hold, or
// it is somebody else's.
func (s *Service) ownHold(ctx context.Context, tx pgx.Tx, a Actor, holdID string, out *Outcome) (*lockedSeat, error) {
	out.HoldID = holdID
	var owner string // seat and owner of a reservation never change
	err := tx.QueryRow(ctx, `SELECT seat_id, buyer_id FROM reservations WHERE run_id = $1 AND reservation_id = $2`,
		a.RunID, holdID).Scan(&out.SeatID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		out.Status, out.Code = 404, CodeHoldNotFound
		out.DecidedAt, err = s.now(ctx, tx)
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	seats, decided, err := s.lockSeats(ctx, tx, a.RunID, out.CommandID, []string{out.SeatID})
	if err != nil {
		return nil, err
	}
	out.DecidedAt, out.SeatVersion = decided, seats[0].version
	if owner != a.BuyerID {
		out.Status, out.Code = 403, CodeNotHoldOwner
		return nil, nil
	}
	return seats[0], nil
}

// refuseEnded explains why a buyer's own hold is no longer just a hold.
func refuseEnded(ctx context.Context, tx pgx.Tx, runID, holdID string, out *Outcome) error {
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM reservations WHERE run_id = $1 AND reservation_id = $2`,
		runID, holdID).Scan(&state); err != nil {
		return err
	}
	out.Status = 409
	switch state {
	case "CANCELLED":
		out.Code = CodeHoldCancelled
	case "EXPIRED":
		out.Status, out.Code = 410, CodeHoldExpired
	case "DECLINED":
		out.Code = CodePaymentDeclined
	case paymentPending:
		out.Code = CodePaymentStarted
	case confirmed:
		out.Code = CodeBookingFinal
	default:
		return fmt.Errorf("hold %s is %s but not on its seat", holdID, state)
	}
	return nil
}

// command runs decide once per idempotency key and stores its answer in the
// same transaction as whatever decide changed. A repeat gets the stored answer
// and never reaches decide, so an old success cannot take a seat again.
func (s *Service) command(ctx context.Context, a Actor, operation, key, target string, decide func(pgx.Tx, *Outcome) error) (out Outcome, err error) {
	fingerprint := digest(operation, target)
	err = pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// The lock ends with the transaction, so a crash cannot leave a command
		// stuck half done.
		if err := admission.LockBuyer(ctx, tx, a.RunID, a.BuyerID); err != nil {
			return err
		}
		// A new statement sees whatever the previous lock holder committed.
		replayed, err := settled(ctx, tx, a, operation, key, fingerprint, &out)
		if err != nil || replayed {
			return err
		}
		arrived, err := s.now(ctx, tx)
		if err != nil {
			return err
		}
		out = Outcome{CommandID: id.New("cmd")}
		if err := decide(tx, &out); err != nil {
			return err
		}
		body, err := json.Marshal(out)
		if err != nil {
			return err
		}
		changed := "" // refusals change no reservation
		if out.Status < 300 {
			changed = out.HoldID
		}
		_, err = tx.Exec(ctx, `INSERT INTO commands
			(run_id, buyer_id, operation, idempotency_key, command_id, fingerprint, status, response, seat_id, reservation_id, arrived_at, decided_at, backend_pid, request_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9, ''), nullif($10, ''), $11, $12, pg_backend_pid(), nullif($13, ''))`,
			a.RunID, a.BuyerID, operation, key, out.CommandID, fingerprint, out.Status, body, out.SeatID, changed, arrived, out.DecidedAt, a.RequestID)
		return err
	})
	return out, err
}

// settled loads the stored answer for a repeated command, if there is one.
func settled(ctx context.Context, tx pgx.Tx, a Actor, operation, key, fingerprint string, out *Outcome) (bool, error) {
	var stored string
	var status int
	var body []byte
	err := tx.QueryRow(ctx, `SELECT fingerprint, status, response FROM commands
		WHERE run_id = $1 AND buyer_id = $2 AND operation = $3 AND idempotency_key = $4`,
		a.RunID, a.BuyerID, operation, key).Scan(&stored, &status, &body)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	case stored != fingerprint:
		return false, ErrKeyReused
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, err
	}
	out.Status, out.Replayed = status, true
	_, err = tx.Exec(ctx, `INSERT INTO command_replays (run_id, command_id, request_id, replayed_at) VALUES ($1, $2, nullif($3, ''), clock_timestamp())`,
		a.RunID, out.CommandID, a.RequestID)
	return true, err
}

// now reads the database clock. now() would report when the transaction
// began, which may be long before it got its locks.
func (s *Service) now(ctx context.Context, tx pgx.Tx) (t time.Time, err error) {
	if s.clock != nil {
		return s.clock(), nil
	}
	err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&t)
	return t.UTC(), err
}

// pinned is the test clock for statements that read the time themselves, and
// null in every program, where they read the database's.
func (s *Service) pinned() *time.Time {
	if s.clock == nil {
		return nil
	}
	t := s.clock()
	return &t
}

// overdue is the whole deadline rule. At the exact deadline expiry wins.
func overdue(now, deadline time.Time) bool { return !now.Before(deadline) }

// The states in which a seat belongs to somebody.
const (
	held           = "HELD"
	paymentPending = "PAYMENT_PENDING"
	confirmed      = "CONFIRMED"
	active         = `state IN ('HELD', 'PAYMENT_PENDING', 'CONFIRMED')`
)

// lockedSeat is a seat whose row lock this transaction holds. The hold fields
// are empty when nobody has it. state is then empty too.
type lockedSeat struct {
	id, holdID, buyerID string
	state               string
	version             int64
	expired             bool // lockSeats just closed an overdue hold here
}

// lockSeats waits for the seat rows, then reads the clock, then closes any
// hold or unpaid checkout on them that has run out by that time. Seats that do not exist are left
// out. Callers use the returned time for everything they decide.
func (s *Service) lockSeats(ctx context.Context, tx pgx.Tx, runID, commandID string, seatIDs []string) (seats []*lockedSeat, decided time.Time, err error) {
	asked := time.Now()
	rows, err := tx.Query(ctx, `SELECT seat_id, version, coalesce(active_reservation_id, '')
		FROM seats WHERE run_id = $1 AND seat_id = ANY($2)
		ORDER BY seat_id FOR UPDATE`, runID, seatIDs)
	if err != nil {
		return nil, decided, err
	}
	seats, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*lockedSeat, error) {
		var v lockedSeat
		return &v, row.Scan(&v.id, &v.version, &v.holdID)
	})
	if err != nil {
		return nil, decided, err
	}
	if s.Meter != nil {
		s.Meter.SeatLocked(time.Since(asked))
	}
	if decided, err = s.now(ctx, tx); err != nil {
		return nil, decided, err
	}
	for _, seat := range seats {
		if seat.holdID == "" {
			continue
		}
		var deadline time.Time // the payment deadline replaces the hold's
		if err := tx.QueryRow(ctx, `SELECT buyer_id, state, coalesce(payment_deadline, expires_at) FROM reservations WHERE run_id = $1 AND reservation_id = $2`,
			runID, seat.holdID).Scan(&seat.buyerID, &seat.state, &deadline); err != nil {
			return nil, decided, err
		}
		if seat.state == confirmed {
			continue // a sale has no deadline
		}
		if overdue(decided, deadline) {
			if err := release(ctx, tx, runID, cause{command: commandID}, seat, "EXPIRED", decided); err != nil {
				return nil, decided, err
			}
			seat.expired = true
		}
	}
	return seats, decided, nil
}

// cause names what made a seat change: a buyer's command, a payment answer, or
// neither when only time passed.
type cause struct{ command, operation string }

// release ends the reservation on a locked seat and puts the seat back on sale.
// Both updates name the reservation, never just the seat.
func release(ctx context.Context, tx pgx.Tx, runID string, why cause, seat *lockedSeat, ending string, at time.Time) error {
	kind := map[string]string{"CANCELLED": "hold.cancelled", "EXPIRED": "hold.expired", "DECLINED": "payment.declined"}[ending]
	if ending == "EXPIRED" && seat.state == paymentPending {
		kind = "payment.expired"
	}
	tag, err := tx.Exec(ctx, `UPDATE reservations SET state = $3, closed_at = $4
		WHERE run_id = $1 AND reservation_id = $2 AND state = $5`, runID, seat.holdID, ending, at, seat.state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("hold %s ended while its seat was locked", seat.holdID)
	}
	tag, err = tx.Exec(ctx, `UPDATE seats SET state = 'AVAILABLE', version = version + 1, active_reservation_id = NULL
		WHERE run_id = $1 AND seat_id = $2 AND active_reservation_id = $3 AND version = $4`, runID, seat.id, seat.holdID, seat.version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("seat %s changed while locked", seat.id)
	}
	seat.version++
	if err := record(ctx, tx, runID, seat, kind, seat.state, "AVAILABLE", why, at); err != nil {
		return err
	}
	seat.state, seat.holdID, seat.buyerID = "", "", ""
	return nil
}

// advance moves a reservation and its locked seat to the next state together.
// deadline is set only when payment starts.
func advance(ctx context.Context, tx pgx.Tx, runID string, seat *lockedSeat, to, kind string, why cause, at time.Time, deadline *time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE reservations SET state = $3, payment_deadline = coalesce($4, payment_deadline),
		closed_at = CASE $3 WHEN 'CONFIRMED' THEN $5::timestamptz END
		WHERE run_id = $1 AND reservation_id = $2 AND state = $6`, runID, seat.holdID, to, deadline, at, seat.state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("hold %s changed while its seat was locked", seat.holdID)
	}
	tag, err = tx.Exec(ctx, `UPDATE seats SET state = $3, version = version + 1
		WHERE run_id = $1 AND seat_id = $2 AND active_reservation_id = $4 AND state = $5 AND version = $6`,
		runID, seat.id, to, seat.holdID, seat.state, seat.version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("seat %s changed while locked", seat.id)
	}
	from := seat.state
	seat.version++
	seat.state = to
	return record(ctx, tx, runID, seat, kind, from, to, why, at)
}

// record adds the event for a change this transaction just made to a seat.
func record(ctx context.Context, tx pgx.Tx, runID string, seat *lockedSeat, kind, from, to string, why cause, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO domain_events
		(run_id, event_id, seat_id, seat_version, kind, from_state, to_state, buyer_id, reservation_id, command_id, operation_key, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10, ''), nullif($11, ''), $12)`,
		runID, id.New("evt"), seat.id, seat.version, kind, from, to, seat.buyerID, seat.holdID, why.command, why.operation, at)
	return err
}

// claim turns an available, locked seat into a held one.
func claim(ctx context.Context, tx pgx.Tx, a Actor, ticket int64, out *Outcome) error {
	hold := id.New("hold")
	var expires time.Time
	// The buyer lock already rules out a second hold. If someone ever removes
	// it, the partial unique index still does, and nothing is inserted.
	err := tx.QueryRow(ctx, `INSERT INTO reservations (run_id, reservation_id, seat_id, buyer_id, state, created_at, expires_at, ticket)
		SELECT run_id, $2, $3, $4, 'HELD', $5::timestamptz, $5::timestamptz + hold_ttl_ms * interval '1 millisecond', nullif($6::bigint, 0) FROM runs WHERE run_id = $1
		ON CONFLICT (run_id, buyer_id) WHERE `+active+` DO NOTHING RETURNING expires_at`,
		a.RunID, hold, out.SeatID, a.BuyerID, out.DecidedAt, ticket).Scan(&expires)
	if errors.Is(err, pgx.ErrNoRows) {
		out.Code = CodeBuyerHasHold
		return nil
	}
	if err != nil {
		return err
	}
	// The guard repeats what the lock already ensures. If someone ever removes
	// the lock, this stops the transaction instead of overwriting a holder.
	tag, err := tx.Exec(ctx, `UPDATE seats SET state = 'HELD', version = version + 1, active_reservation_id = $3
		WHERE run_id = $1 AND seat_id = $2 AND state = 'AVAILABLE' AND version = $4`,
		a.RunID, out.SeatID, hold, out.SeatVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("seat %s changed while locked", out.SeatID)
	}
	expires = expires.UTC()
	out.Status, out.HoldID, out.ExpiresAt = 201, hold, &expires
	out.SeatVersion++
	seat := &lockedSeat{id: out.SeatID, version: out.SeatVersion, holdID: hold, buyerID: a.BuyerID}
	return record(ctx, tx, a.RunID, seat, "seat.held", "AVAILABLE", held, cause{command: out.CommandID}, out.DecidedAt)
}
