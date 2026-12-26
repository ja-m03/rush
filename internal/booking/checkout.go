package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"rush/internal/id"
	"rush/internal/payment"

	"github.com/jackc/pgx/v5"
)

// Checkout turns a live hold into a pending payment and returns at once. The
// price is frozen, the payment gets its own deadline, and the call to the
// provider is stored as a job, all in one transaction. A worker makes the call.
func (s *Service) Checkout(ctx context.Context, a Actor, holdID, key string) (Outcome, error) {
	return s.command(ctx, a, "checkout", key, holdID, func(tx pgx.Tx, out *Outcome) error {
		seat, err := s.ownHold(ctx, tx, a, holdID, out)
		if err != nil || seat == nil {
			return err
		}
		if seat.holdID == holdID && seat.state == held {
			return start(ctx, tx, a, seat, out)
		}
		// Whatever became of it, a hold is paid for at most once. The answer
		// names the original checkout, so a buyer who lost it can find it again.
		err = tx.QueryRow(ctx, `SELECT checkout_id FROM checkouts WHERE run_id = $1 AND reservation_id = $2`,
			a.RunID, holdID).Scan(&out.CheckoutID)
		if err == nil {
			out.Status, out.Code = 409, CodeCheckoutStarted
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return refuseEnded(ctx, tx, a.RunID, holdID, out)
	})
}

// start begins payment for a live hold on a locked seat.
func start(ctx context.Context, tx pgx.Tx, a Actor, seat *lockedSeat, out *Outcome) error {
	checkout := id.New("chk")
	var amount int64
	var currency string
	var deadline time.Time
	if err := tx.QueryRow(ctx, `SELECT price_minor, currency, $2::timestamptz + payment_ttl_ms * interval '1 millisecond' FROM runs WHERE run_id = $1`,
		a.RunID, out.DecidedAt).Scan(&amount, &currency, &deadline); err != nil {
		return err
	}
	deadline = deadline.UTC()
	if err := advance(ctx, tx, a.RunID, seat, paymentPending, "checkout.started", cause{command: out.CommandID}, out.DecidedAt, &deadline); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO checkouts (run_id, checkout_id, reservation_id, seat_id, buyer_id, amount_minor, currency, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, a.RunID, checkout, out.HoldID, seat.id, a.BuyerID, amount, currency, out.DecidedAt); err != nil {
		return err
	}
	out.Status, out.CheckoutID, out.SeatVersion = 202, checkout, seat.version
	out.PaymentDeadline, out.AmountMinor, out.Currency = &deadline, amount, currency
	return enqueue(ctx, tx, a.RunID, checkout, payment.Authorize, "", out.DecidedAt)
}

// Settle takes in one answer from the payment provider and applies what
// follows from it, once. Replies, lookups and callbacks all end up here, in any
// order and any number of times.
//
// token is the lease a worker holds on the job. A callback has none: what the
// provider says is true no matter who was told.
//
// Locks are taken in the order job, seat. Nobody waits for an existing job
// while holding a seat, so this cannot form a circle with a buyer's command.
func (s *Service) Settle(ctx context.Context, r payment.Result, source string, token int64) (effect string, err error) {
	var trace string
	var began, now time.Time
	err = pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var kind payment.Kind
		var lease int64
		var c struct {
			id, seat, reservation, currency, authorization string
			amount                                         int64
		}
		err := tx.QueryRow(ctx, `SELECT j.kind, j.lease_token, coalesce(j.authorization_id, ''), c.checkout_id, c.seat_id, c.reservation_id, c.amount_minor, c.currency, j.created_at, `+traceSQL+`
			FROM jobs j JOIN checkouts c USING (run_id, checkout_id) WHERE j.run_id = $1 AND j.operation_key = $2 FOR UPDATE OF j`,
			r.RunID, r.OperationKey).Scan(&kind, &lease, &c.authorization, &c.id, &c.seat, &c.reservation, &c.amount, &c.currency, &began, &trace)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownOperation
		}
		if err != nil {
			return err
		}
		if token != 0 && token != lease {
			return ErrStaleLease
		}
		if r.Kind != kind || r.PaymentID != c.id || r.AmountMinor != c.amount || r.Currency != c.currency ||
			(r.Final() && kind != payment.Authorize && r.AuthorizationID != c.authorization) {
			return fmt.Errorf("%w: %s does not describe this payment", ErrContradiction, r.OperationKey)
		}

		var before payment.Result
		err = tx.QueryRow(ctx, `SELECT status, coalesce(authorization_id, ''), coalesce(effect_id, '') FROM payment_answers
			WHERE run_id = $1 AND operation_key = $2 AND status <> 'pending'`, r.RunID, r.OperationKey).
			Scan(&before.Status, &before.AuthorizationID, &before.EffectID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case !r.Final(): // an old "pending" that arrives after the answer
			effect = EffectRepeated
			return nil
		case before.Status != r.Status || before.AuthorizationID != r.AuthorizationID || before.EffectID != r.EffectID:
			return fmt.Errorf("%w: %s was %s, now %s", ErrContradiction, r.OperationKey, before.Status, r.Status)
		default:
			effect = EffectRepeated
			return endAttempt(ctx, tx, r, token)
		}

		if now, err = s.now(ctx, tx); err != nil {
			return err
		}
		effect = EffectNone
		if r.Final() {
			if effect, now, err = s.apply(ctx, tx, r, c.id, c.seat, c.reservation); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO payment_answers (run_id, operation_key, status, reason, authorization_id, effect_id, source, effect, received_at, lease_token)
			VALUES ($1, $2, $3, nullif($4, ''), nullif($5, ''), nullif($6, ''), $7, $8, $9, nullif($10::bigint, 0)) ON CONFLICT (run_id, operation_key, status) DO NOTHING`,
			r.RunID, r.OperationKey, r.Status, r.Reason, r.AuthorizationID, r.EffectID, source, effect, now, token)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			effect = EffectRepeated
		}
		if !r.Final() {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET state = 'DONE', finished_at = $3, lease_expires_at = NULL, last_error = NULL
			WHERE run_id = $1 AND operation_key = $2`, r.RunID, r.OperationKey, now)
		if err == nil {
			err = endAttempt(ctx, tx, r, token)
		}
		if err == nil {
			s.At(Uncommitted, r.OperationKey)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if r.Final() {
		s.At(Committed, r.OperationKey)
		if s.Meter != nil {
			s.Meter.Settled(string(r.Kind), effect, now.Sub(began), trace)
		}
	}
	return effect, nil
}

// traceSQL is the request that started checkout c. Every log line about its
// payment has it.
const traceSQL = `coalesce((SELECT m.request_id FROM commands m WHERE m.run_id = c.run_id AND m.buyer_id = c.buyer_id AND m.operation = 'checkout' AND m.reservation_id = c.reservation_id), '')`

// endAttempt writes down that a worker's attempt got a final answer. A callback
// is nobody's attempt.
func endAttempt(ctx context.Context, tx pgx.Tx, r payment.Result, token int64) error {
	_, err := tx.Exec(ctx, `UPDATE job_attempts SET ended_at = clock_timestamp(), result = 'settled'
		WHERE run_id = $1 AND operation_key = $2 AND lease_token = $3 AND ended_at IS NULL`, r.RunID, r.OperationKey, token)
	return err
}

// apply does what a first, final answer calls for.
func (s *Service) apply(ctx context.Context, tx pgx.Tx, r payment.Result, checkoutID, seatID, reservationID string) (effect string, decided time.Time, err error) {
	if r.Kind != payment.Authorize {
		decided, err = s.now(ctx, tx)
		if r.Status == payment.Refused {
			return EffectUnresolved, decided, err
		}
		return EffectSettled, decided, err
	}
	// This closes the reservation if its payment deadline has passed by now,
	// however long the answer waited for the seat.
	seats, decided, err := s.lockSeats(ctx, tx, r.RunID, "", []string{seatID})
	if err != nil {
		return "", decided, err
	}
	seat := seats[0]
	stillOurs := seat.holdID == reservationID && seat.state == paymentPending
	switch {
	case r.Status == payment.Approved && stillOurs:
		return EffectConfirmed, decided, confirm(ctx, tx, r, checkoutID, seat, decided)
	case r.Status == payment.Approved:
		// Too late. The seat may already belong to somebody else and is left
		// alone. Only the money has to go back.
		return EffectVoidQueued, decided, enqueue(ctx, tx, r.RunID, checkoutID, payment.Void, r.AuthorizationID, decided)
	case stillOurs:
		return EffectReleased, decided, release(ctx, tx, r.RunID, cause{operation: r.OperationKey}, seat, "DECLINED", decided)
	}
	return EffectNone, decided, nil
}

// confirm makes the sale. Order, receipt, seat, event and the capture job
// become visible together or not at all.
func confirm(ctx context.Context, tx pgx.Tx, r payment.Result, checkoutID string, seat *lockedSeat, at time.Time) error {
	order, reservation, buyer := id.New("ord"), seat.holdID, seat.buyerID
	if err := advance(ctx, tx, r.RunID, seat, confirmed, "seat.confirmed", cause{operation: r.OperationKey}, at, nil); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO orders (run_id, order_id, seat_id, buyer_id, reservation_id, checkout_id, authorization_id, confirmed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, r.RunID, order, seat.id, buyer, reservation, checkoutID, r.AuthorizationID, at); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO receipt_ledger (run_id, order_id, seat_id, buyer_id, issued_at) VALUES ($1, $2, $3, $4, $5)`,
		r.RunID, order, seat.id, buyer, at); err != nil {
		return err
	}
	return enqueue(ctx, tx, r.RunID, checkoutID, payment.Capture, r.AuthorizationID, at)
}

// Checkout as a reader sees it. Status is about the seat, Settlement about the
// money. They finish at different times.
type CheckoutView struct {
	CheckoutID      string    `json:"checkoutId"`
	RunID           string    `json:"runId"`
	HoldID          string    `json:"holdId"`
	SeatID          string    `json:"seatId"`
	BuyerID         string    `json:"buyerId"`
	Status          string    `json:"status"`     // pending, confirmed, declined, expired or unresolved
	Settlement      string    `json:"settlement"` // open, captured, voided, nothing_owed or unresolved
	OrderID         string    `json:"orderId,omitempty"`
	AmountMinor     int64     `json:"amountMinor"`
	Currency        string    `json:"currency"`
	EffectID        string    `json:"effectId,omitempty"`
	StartedAt       time.Time `json:"startedAt"`
	PaymentDeadline time.Time `json:"paymentDeadline"`
	// PaymentCalls counts how often a worker took up this payment. Repeats are
	// normal. Effects are what must stay single.
	PaymentCalls int `json:"paymentCalls"`
}

const checkoutSQL = `SELECT c.checkout_id, c.run_id, c.reservation_id, c.seat_id, c.buyer_id,
	CASE r.state WHEN 'CONFIRMED' THEN 'confirmed' WHEN 'DECLINED' THEN 'declined' WHEN 'EXPIRED' THEN 'expired'
		ELSE CASE WHEN j.stuck THEN 'unresolved' ELSE 'pending' END END,
	CASE WHEN j.stuck THEN 'unresolved' WHEN j.open THEN 'open' WHEN a.ended IS NOT NULL THEN a.ended ELSE 'nothing_owed' END,
	coalesce(o.order_id, ''), c.amount_minor, c.currency, coalesce(a.effect_id, ''), c.started_at, r.payment_deadline, j.calls
	FROM checkouts c JOIN reservations r USING (run_id, reservation_id)
	LEFT JOIN orders o ON o.run_id = c.run_id AND o.checkout_id = c.checkout_id
	CROSS JOIN LATERAL (SELECT bool_or(state = 'OPEN') AS open, sum(attempts)::int AS calls,
		bool_or(state = 'EXHAUSTED') OR EXISTS (SELECT FROM payment_answers p JOIN jobs k USING (run_id, operation_key)
			WHERE k.run_id = c.run_id AND k.checkout_id = c.checkout_id AND p.status = 'refused') AS stuck
		FROM jobs WHERE run_id = c.run_id AND checkout_id = c.checkout_id) j
	LEFT JOIN LATERAL (SELECT p.status AS ended, p.effect_id FROM payment_answers p JOIN jobs k USING (run_id, operation_key)
		WHERE k.run_id = c.run_id AND k.checkout_id = c.checkout_id AND p.status IN ('captured', 'voided')) a ON true `

func scanCheckout(row pgx.Row) (v CheckoutView, err error) {
	err = row.Scan(&v.CheckoutID, &v.RunID, &v.HoldID, &v.SeatID, &v.BuyerID, &v.Status, &v.Settlement, &v.OrderID,
		&v.AmountMinor, &v.Currency, &v.EffectID, &v.StartedAt, &v.PaymentDeadline, &v.PaymentCalls)
	return v, missing(err)
}

func (s *Service) CheckoutByID(ctx context.Context, runID, checkoutID string) (CheckoutView, error) {
	return scanCheckout(s.Pool.QueryRow(ctx, checkoutSQL+`WHERE c.run_id = $1 AND c.checkout_id = $2`, runID, checkoutID))
}

type Order struct {
	OrderID     string    `json:"orderId"`
	RunID       string    `json:"runId"`
	SeatID      string    `json:"seatId"`
	BuyerID     string    `json:"buyerId"`
	HoldID      string    `json:"holdId"`
	CheckoutID  string    `json:"checkoutId"`
	AmountMinor int64     `json:"amountMinor"`
	Currency    string    `json:"currency"`
	ConfirmedAt time.Time `json:"confirmedAt"`
}

// MyOrder finds a buyer's order from the session alone. Someone who never
// received a single reply can still learn what they own.
func (s *Service) MyOrder(ctx context.Context, a Actor) (o Order, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT o.order_id, o.run_id, o.seat_id, o.buyer_id, o.reservation_id, o.checkout_id, c.amount_minor, c.currency, o.confirmed_at
		FROM orders o JOIN checkouts c USING (run_id, checkout_id) WHERE o.run_id = $1 AND o.buyer_id = $2`, a.RunID, a.BuyerID).
		Scan(&o.OrderID, &o.RunID, &o.SeatID, &o.BuyerID, &o.HoldID, &o.CheckoutID, &o.AmountMinor, &o.Currency, &o.ConfirmedAt)
	return o, missing(err)
}
