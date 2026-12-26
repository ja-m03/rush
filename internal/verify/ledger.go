package verify

import (
	"context"
	"time"

	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

// BaselineLedger asks the experiment's database directly, as the read-only
// role. It counts receipts, because the seat row remembers only the last one.
func BaselineLedger(ctx context.Context, url, runID string) (Report, error) {
	r := Report{Schema: 1, RunID: runID, Strategy: trace.StrategyBaseline, Stage: trace.StageReceipt, Source: trace.Measured,
		Method: "SQL over the append-only receipt ledger", VerifiedAt: time.Now().UTC(), ConflictingRef: []string{}}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return r, err
	}
	defer conn.Close(ctx)

	var final trace.FinalRead
	var seat string
	var replies, mismatched int
	err = conn.QueryRow(ctx, `
		SELECT s.seat_id,
		       (SELECT count(*) FROM seats WHERE run_id = $1 AND state = 'CONFIRMED'),
		       (SELECT count(*) FROM seats WHERE run_id = $1),
		       (SELECT count(*) FROM buyer_replies WHERE run_id = $1),
		       (SELECT count(*) FROM buyer_replies b FULL JOIN receipt_ledger l USING (run_id, order_id)
		         WHERE run_id = $1 AND (order_id IS NOT NULL OR b.status = 'confirmed')
		           AND l.buyer_id IS DISTINCT FROM b.buyer_id)
		FROM seats s WHERE s.run_id = $1`, runID).
		Scan(&seat, &final.OccupiedSeats, &final.Capacity, &replies, &mismatched)
	if err == pgx.ErrNoRows {
		r.check("SHAPE", "Run exists", false, "no such run")
		r.Verdict = Incomplete
		return r, nil
	}
	if err != nil {
		return r, err
	}
	r.SeatCountAlone = seatCount(final)

	rows, err := conn.Query(ctx, `
		SELECT order_id FROM receipt_ledger
		WHERE run_id = $1 AND seat_id IN (
			SELECT seat_id FROM receipt_ledger WHERE run_id = $1
			GROUP BY run_id, seat_id HAVING count(DISTINCT order_id) > 1)
		ORDER BY order_id`, runID)
	if err != nil {
		return r, err
	}
	if r.ConflictingRef, err = pgx.AppendRows([]string{}, rows, pgx.RowTo[string]); err != nil {
		return r, err
	}
	if err := conn.QueryRow(ctx, `SELECT count(DISTINCT order_id) FROM receipt_ledger WHERE run_id = $1`, runID).Scan(&r.DistinctRefs); err != nil {
		return r, err
	}
	complete := r.check("I8", "Every buyer is accounted for", replies == 2, "%d of 2 replies stored", replies)
	complete = r.check("I3", "Replies match the ledger", mismatched == 0, "replies that disagree with a receipt: %d", mismatched) && complete
	single := r.check("I2", "One owner per seat", r.DistinctRefs == 1, "distinct confirmed orders issued for %s: %d", seat, r.DistinctRefs)
	switch {
	case !complete || r.DistinctRefs == 0:
		r.Verdict = Incomplete
	case !single:
		r.Verdict = Oversold
	default:
		r.Verdict = OneWinner
	}
	return r, nil
}
