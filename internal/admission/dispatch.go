package admission

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// Moved counts what one pass over a line changed.
type Moved struct{ Admitted, Closed int }

// Dispatch lets the next people in, strictly in ticket order. Any number of
// dispatchers may run: the queue row makes them take turns. Everything it needs
// is in the database, so a new process simply carries on.
func (s *Service) Dispatch(ctx context.Context, runID string) (moved Moved, err error) {
	err = inTx(ctx, s.Pool, func(tx pgx.Tx) error {
		moved = Moved{}
		var slots, perSecond, ttl int
		var lastGrant int64
		var ended bool
		err := tx.QueryRow(ctx, `SELECT slots, admit_per_second, grant_ttl_ms, last_grant, closed_at IS NOT NULL
			FROM queues WHERE run_id = $1 FOR UPDATE`, runID).Scan(&slots, &perSecond, &ttl, &lastGrant, &ended)
		if err != nil {
			return err
		}
		if !ended { // a confirmed seat never comes back, so sold out is for good
			if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM seats WHERE run_id = $1 AND state <> 'CONFIRMED')`, runID).Scan(&ended); err != nil {
				return err
			}
			if ended {
				if _, err := tx.Exec(ctx, `UPDATE queues SET closed_at = clock_timestamp(), revision = revision + 1 WHERE run_id = $1`, runID); err != nil {
					return err
				}
			}
		}
		// Places are given up by an order, by time or by the last seat. A ticket
		// whose buyer is claiming at this moment is locked. It is left for the
		// next pass, so a slow claim holds up only its own place.
		rows, err := tx.Query(ctx, `SELECT e.ticket, e.state, CASE WHEN o.order_id IS NOT NULL THEN 'SERVED' WHEN $2 THEN 'SOLD_OUT' ELSE 'LAPSED' END
			FROM queue_entries e LEFT JOIN admission_grants g USING (run_id, ticket)
			LEFT JOIN orders o ON o.run_id = e.run_id AND o.buyer_id = e.buyer_id
			WHERE e.run_id = $1 AND ((e.state = 'ADMITTED' AND (o.order_id IS NOT NULL OR $2 OR g.expires_at <= clock_timestamp()))
				OR (e.state = 'WAITING' AND $2))
			ORDER BY e.ticket FOR UPDATE OF e SKIP LOCKED`, runID, ended)
		if err != nil {
			return err
		}
		endings, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ending])
		if err != nil {
			return err
		}
		if err := end(ctx, tx, runID, endings); err != nil {
			return err
		}
		if moved.Closed = len(endings); ended {
			return nil
		}
		// The next in line are locked in ticket order and never skipped. The
		// clock is read after that, so nobody can be told "not yet" at a time
		// when they already had a grant.
		rows, err = tx.Query(ctx, `SELECT ticket FROM queue_entries WHERE run_id = $1 AND state = 'WAITING'
			ORDER BY ticket LIMIT greatest(0, least($2 - (SELECT admitted FROM queues WHERE run_id = $1),
				$3 - (SELECT count(*) FROM admission_grants WHERE run_id = $1 AND issued_at > clock_timestamp() - interval '1 second')))
			FOR UPDATE`, runID, slots, perSecond)
		if err != nil {
			return err
		}
		next, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(next) == 0 {
			return err
		}
		now, err := clock(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `WITH q AS (UPDATE queues SET waiting = waiting - cardinality($2::bigint[]), admitted = admitted + cardinality($2::bigint[]),
				last_grant = last_grant + cardinality($2::bigint[]), revision = revision + 1 WHERE run_id = $1 RETURNING revision),
			called AS (UPDATE queue_entries e SET state = 'ADMITTED', revision = q.revision FROM q WHERE e.run_id = $1 AND e.ticket = ANY($2)
				RETURNING e.ticket, e.buyer_id)
			INSERT INTO admission_grants (run_id, grant_no, ticket, buyer_id, issued_at, expires_at)
			SELECT $1, $3 + row_number() OVER (ORDER BY ticket), ticket, buyer_id, $4::timestamptz, $4::timestamptz + $5 * interval '1 millisecond' FROM called`,
			runID, next, lastGrant, now, ttl); err != nil {
			return err
		}
		moved.Admitted = len(next)
		return nil
	})
	return moved, err
}

// KeepDispatching serves every line in use until the context ends.
func (s *Service) KeepDispatching(ctx context.Context, every time.Duration, log *slog.Logger) {
	repeat(ctx, every, func() {
		runs, err := s.inUse(ctx)
		for _, runID := range runs {
			moved, failed := s.Dispatch(ctx, runID)
			if moved != (Moved{}) {
				if s.OnMove != nil {
					s.OnMove(moved)
				}
				log.Info("line moved", "run", runID, "admitted", moved.Admitted, "closed", moved.Closed)
			}
			err = errors.Join(err, failed) // one stuck line must not stop the others
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("dispatch failed", "error", err.Error())
		}
	})
}

func repeat(ctx context.Context, every time.Duration, do func()) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		do()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) inUse(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT run_id FROM queues WHERE waiting > 0 OR admitted > 0`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
