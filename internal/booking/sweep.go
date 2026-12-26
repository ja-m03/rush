package booking

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// sweepBatch bounds one pass. A full batch is followed by another at once.
const sweepBatch = 100

// Sweep returns seats with overdue holds or payments to sale and reports how
// many it closed. Nothing depends on it running: a claim closes an overdue hold itself.
// It exists so that a seat nobody asks for still becomes visibly available.
//
// Any number of sweepers may run at once. The first query only suggests where
// to look. What happens is decided again under each seat's lock, so a late
// sweeper finds either nothing to do or somebody else's live hold, and leaves.
func (s *Service) Sweep(ctx context.Context) (closed int, err error) {
	rows, err := s.Pool.Query(ctx, `SELECT run_id, seat_id FROM reservations
		WHERE state = 'HELD' AND expires_at <= clock_timestamp()
		UNION ALL SELECT run_id, seat_id FROM reservations
		WHERE state = 'PAYMENT_PENDING' AND payment_deadline <= clock_timestamp() LIMIT $1`, sweepBatch)
	if err != nil {
		return 0, err
	}
	type place struct{ RunID, SeatID string }
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[place])
	if err != nil {
		return 0, err
	}
	var failures []error
	for _, d := range due {
		var seats []*lockedSeat
		err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) (err error) {
			seats, _, err = s.lockSeats(ctx, tx, d.RunID, "", []string{d.SeatID})
			return err
		})
		switch {
		case err != nil: // one stuck seat must not keep the others off sale
			failures = append(failures, err)
		case seats[0].expired:
			closed++
		}
	}
	return closed, errors.Join(failures...)
}

// KeepSweeping sweeps until the context ends.
func (s *Service) KeepSweeping(ctx context.Context, every time.Duration, log *slog.Logger) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		closed, err := s.Sweep(ctx)
		if closed > 0 {
			log.Info("overdue holds closed", "count", closed)
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("sweep failed", "error", err.Error())
		}
		if closed == sweepBatch {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
