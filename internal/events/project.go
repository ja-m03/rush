// Package events shows spectators what happened to the seats of a run. It reads
// the events that bookings leave behind and writes a numbered log and a view of
// the seats. Bookings never read either and never wait for this package.
package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	available = "AVAILABLE"
	held      = "HELD"
	paying    = "PAYMENT_PENDING"
	sold      = "CONFIRMED"
)

// Projector copies committed events into the log. Any number may run: the
// run's projections row lets only one of them work on a run at a time. All it
// knows is in the database, so a new process simply carries on.
type Projector struct {
	Pool *pgxpool.Pool
	// Shown is told of every change that was added to the log, once it is
	// committed: what it was, and how long after it was written. It may be nil.
	Shown func(kind string, after time.Duration)
}

// batch bounds one transaction, and with it how long its locks are held.
const batch = 500

// Moved says what one pass did with a run's waiting events.
type Moved struct {
	Shown    int // added to the log
	Repeated int // were in the log already, thrown away
	Waiting  int // left where they are, an earlier change of the same seat is missing
}

type pending struct {
	position, version, elapsed, seatVersion int64
	eventID, seatID, from, to, holdID, kind string
	queuedAt                                time.Time
	alias, seatState                        string
	known                                   bool
}

type seatView struct {
	state, holdID, alias string
	version              int64
}

// Project applies what is waiting for one run. The log entries, the seats, the
// counts and the removal from the outbox commit together, so stopping at any
// moment neither loses an event nor applies one twice.
func (p *Projector) Project(ctx context.Context, runID string) (moved Moved, err error) {
	var shown []pending
	var visible time.Time
	err = pgx.BeginTxFunc(ctx, p.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		moved, shown = Moved{}, nil
		if _, err := tx.Exec(ctx, `INSERT INTO projections (run_id) VALUES ($1) ON CONFLICT DO NOTHING`, runID); err != nil {
			return err
		}
		var cursor, elapsed, claims int64
		counts := map[string]int{}
		var h, y, s int
		err := tx.QueryRow(ctx, `SELECT cursor, elapsed_ms, held, paying, sold, claims FROM projections WHERE run_id = $1 FOR UPDATE SKIP LOCKED`, runID).
			Scan(&cursor, &elapsed, &h, &y, &s, &claims)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another projector is at it
		}
		if err != nil {
			return err
		}
		counts[held], counts[paying], counts[sold] = h, y, s
		// Everything that is there, whatever its position. An event that became
		// visible late has a lower position than some that are in the log.
		// OFFSET 0 makes the database look up each event by its key. Left to
		// itself it reads every event of the run for each batch, because a sale
		// is over before the tables have statistics.
		rows, err := tx.Query(ctx, `SELECT o.position, e.seat_version, (extract(epoch FROM e.occurred_at - r.created_at) * 1000)::bigint, coalesce(v.version, 0),
				e.event_id, e.seat_id, e.from_state, e.to_state, e.reservation_id, b.alias, coalesce(v.state, 'AVAILABLE'), l.event_id IS NOT NULL, e.kind, o.queued_at
			FROM (SELECT * FROM event_outbox WHERE run_id = $1 ORDER BY position LIMIT $2) o
			JOIN LATERAL (SELECT * FROM domain_events WHERE run_id = o.run_id AND event_id = o.event_id OFFSET 0) e ON true
			JOIN LATERAL (SELECT created_at FROM runs WHERE run_id = o.run_id OFFSET 0) r ON true
			JOIN LATERAL (SELECT alias FROM buyers WHERE run_id = o.run_id AND buyer_id = e.buyer_id OFFSET 0) b ON true
			LEFT JOIN LATERAL (SELECT state, version FROM seat_views WHERE run_id = o.run_id AND seat_id = e.seat_id OFFSET 0) v ON true
			LEFT JOIN LATERAL (SELECT event_id FROM stream_events WHERE run_id = o.run_id AND event_id = o.event_id OFFSET 0) l ON true
			ORDER BY o.position`, runID, batch)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (e pending, err error) {
			return e, row.Scan(&e.position, &e.version, &e.elapsed, &e.seatVersion, &e.eventID, &e.seatID, &e.from, &e.to, &e.holdID, &e.alias, &e.seatState, &e.known, &e.kind, &e.queuedAt)
		})
		if err != nil || len(found) == 0 {
			return err
		}
		inSeatOrder(found)

		seats := map[string]*seatView{}
		var done, cursors, versions, times []int64
		var eventIDs, seatIDs []string
		for _, e := range found {
			seat := seats[e.seatID]
			if seat == nil {
				seat = &seatView{state: e.seatState, version: e.seatVersion}
			}
			switch {
			case e.known || slices.Contains(eventIDs, e.eventID):
				moved.Repeated++
				done = append(done, e.position)
				continue
			case e.version > seat.version+1:
				moved.Waiting++
				continue
			case e.version <= seat.version || e.from != seat.state:
				return fmt.Errorf("event %s takes seat %s from %s to version %d, but it is %s at version %d", e.eventID, e.seatID, e.from, e.version, seat.state, seat.version)
			}
			counts[e.from]--
			counts[e.to]++
			if e.from == available {
				claims++
			}
			*seat = seatView{state: e.to, version: e.version}
			if e.to != available {
				seat.holdID, seat.alias = e.holdID, e.alias
			}
			seats[e.seatID] = seat
			cursor++
			elapsed = max(elapsed, e.elapsed) // two transactions can commit in the other order than they decided
			moved.Shown++
			shown = append(shown, e)
			done, cursors, versions, times = append(done, e.position), append(cursors, cursor), append(versions, e.version), append(times, elapsed)
			eventIDs, seatIDs = append(eventIDs, e.eventID), append(seatIDs, e.seatID)
		}
		if moved.Shown > 0 {
			if visible, err = show(ctx, tx, runID, cursors, versions, times, eventIDs, seatIDs, seats); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE projections SET cursor = $2, elapsed_ms = $3, held = $4, paying = $5, sold = $6, claims = $7, updated_at = clock_timestamp()
				WHERE run_id = $1`, runID, cursor, elapsed, counts[held], counts[paying], counts[sold], claims); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM event_outbox WHERE position = ANY($1)`, done)
		return err
	})
	if err == nil && p.Shown != nil {
		for _, e := range shown {
			p.Shown(e.kind, visible.Sub(e.queuedAt))
		}
	}
	return moved, err
}

// inSeatOrder puts the events of each seat in the order of their versions. The
// seats keep the places they had among each other.
func inSeatOrder(found []pending) {
	places := map[string][]int{}
	for i, e := range found {
		places[e.seatID] = append(places[e.seatID], i)
	}
	for _, at := range places {
		own := make([]pending, len(at))
		for i, place := range at {
			own[i] = found[place]
		}
		slices.SortStableFunc(own, func(a, b pending) int { return int(a.version - b.version) })
		for i, place := range at {
			found[place] = own[i]
		}
	}
}

func show(ctx context.Context, tx pgx.Tx, runID string, cursors, versions, times []int64, eventIDs, seatIDs []string, seats map[string]*seatView) (visible time.Time, err error) {
	if err := tx.QueryRow(ctx, `WITH now AS MATERIALIZED (SELECT clock_timestamp() AS at),
		added AS (INSERT INTO stream_events (run_id, cursor, event_id, seat_id, seat_version, elapsed_ms, visible_at)
			SELECT $1, u.*, now.at FROM unnest($2::bigint[], $3::text[], $4::text[], $5::bigint[], $6::bigint[]) u, now)
		SELECT at FROM now`, runID, cursors, eventIDs, seatIDs, versions, times).Scan(&visible); err != nil {
		return visible, err
	}
	var id, state, hold, alias []string
	var version []int64
	for seatID, v := range seats {
		id, state, hold, alias, version = append(id, seatID), append(state, v.state), append(hold, v.holdID), append(alias, v.alias), append(version, v.version)
	}
	_, err = tx.Exec(ctx, `INSERT INTO seat_views (run_id, seat_id, state, version, reservation_id, buyer_alias)
		SELECT $1, u.seat, u.state, u.version, nullif(u.hold, ''), nullif(u.alias, '') FROM unnest($2::text[], $3::text[], $4::bigint[], $5::text[], $6::text[]) u(seat, state, version, hold, alias)
		ON CONFLICT (run_id, seat_id) DO UPDATE SET state = excluded.state, version = excluded.version, reservation_id = excluded.reservation_id, buyer_alias = excluded.buyer_alias`,
		runID, id, state, version, hold, alias)
	return visible, err
}

// Keep projects every run that has something waiting, until the context ends.
// It polls. A NOTIFY from the booking transaction would be faster, but makes
// all committing bookings queue for one lock.
func (p *Projector) Keep(ctx context.Context, every time.Duration, log *slog.Logger) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var said time.Time
	for {
		if err := p.pass(ctx); err != nil && ctx.Err() == nil && time.Since(said) > 5*time.Second {
			said = time.Now()
			log.Warn("spectators are not up to date", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *Projector) pass(ctx context.Context) error {
	rows, err := p.Pool.Query(ctx, `SELECT DISTINCT run_id FROM event_outbox`)
	if err != nil {
		return err
	}
	runs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, runID := range runs {
		for {
			moved, failed := p.Project(ctx, runID)
			err = errors.Join(err, failed) // one run that is stuck must not stop the others
			if failed != nil || moved.Shown < batch {
				break
			}
		}
	}
	return err
}
