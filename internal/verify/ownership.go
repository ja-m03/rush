package verify

import (
	"context"
	"time"

	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

// Beginner is satisfied by a connection or a pool.
type Beginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// Run checks a protected run from its tables, as the read-only role. It
// recomputes everything from rows: it does not trust the seat state, the
// indexes or the application. payments is the provider's own database.
func Run(ctx context.Context, bookings, payments Beginner, runID string) (Report, error) {
	return inspect(ctx, bookings, payments, runID, nil)
}

func inspect(ctx context.Context, bookings, payments Beginner, runID string, crowd *trace.Audience) (Report, error) {
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	tx, err := bookings.BeginTx(ctx, snapshot)
	if err != nil {
		return Report{Verdict: Incomplete}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// The booking snapshot has to come first, see payments.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM runs LIMIT 1`); err != nil {
		return Report{Verdict: Incomplete}, err
	}
	ptx, err := payments.BeginTx(ctx, snapshot)
	if err != nil {
		return Report{Verdict: Incomplete}, err
	}
	defer ptx.Rollback(context.WithoutCancel(ctx))
	return runIn(ctx, tx, ptx, runID, crowd)
}

// A reservation counts from the moment it was granted until it ended or its
// deadline passed. A sale never ends. When a row was tidied up afterwards makes
// no difference.
const holds = `WITH holds AS (SELECT r.*, c.checkout_id, c.started_at, CASE
	WHEN r.state = 'CONFIRMED' THEN 'infinity'
	WHEN r.state IN ('CANCELLED', 'DECLINED') THEN r.closed_at
	ELSE coalesce(r.payment_deadline, r.expires_at) END AS ended_at
	FROM reservations r LEFT JOIN checkouts c USING (run_id, reservation_id) WHERE r.run_id = $1) `

const active = `('HELD', 'PAYMENT_PENDING', 'CONFIRMED')`

// clash is true for two reservations that were good at the same time, or that
// both still claim to be.
const clash = `a.reservation_id <> b.reservation_id AND
	((a.created_at < b.ended_at AND b.created_at < a.ended_at) OR (a.state IN ` + active + ` AND b.state IN ` + active + `))`

// goodGrant finds a grant of command c's buyer that was good when c was decided.
const goodGrant = `SELECT FROM admission_grants g JOIN queue_entries e USING (run_id, ticket) WHERE g.run_id = c.run_id AND g.buyer_id = c.buyer_id
	AND g.issued_at <= c.decided_at AND c.decided_at < least(g.expires_at, coalesce(e.closed_at, 'infinity'))`

// RunIn does the same inside transactions the caller controls. Without a
// provider transaction, a run that has checkouts cannot pass.
func RunIn(ctx context.Context, tx, provider pgx.Tx, runID string) (Report, error) {
	return runIn(ctx, tx, provider, runID, nil)
}

// runIn takes a crowd's journal when there is one. The journal then says who
// came at all, which the tables alone cannot know.
func runIn(ctx context.Context, tx, provider pgx.Tx, runID string, crowd *trace.Audience) (r Report, err error) {
	r = Report{Schema: 1, RunID: runID, Strategy: trace.StrategyProtected, Stage: trace.StageReceipt, Source: trace.Measured,
		Method: "SQL over the booking tables in one read-only snapshot, compared with the payment provider's own database", VerifiedAt: time.Now().UTC(), ConflictingRef: []string{}}
	count := func(sql string) (n int) {
		if err == nil {
			err = tx.QueryRow(ctx, sql, runID).Scan(&n)
		}
		return n
	}
	planned := count(`SELECT count(*) FROM buyers WHERE run_id = $1`)
	settled := count(`SELECT count(DISTINCT buyer_id) FROM commands WHERE run_id = $1`)

	if err != nil {
		return r, err
	}
	// Behind a waiting room a buyer is done when their ticket is, or when the
	// last seat went while they had none.
	queued, inOrder, err := line(ctx, tx, &r, runID)
	if err != nil {
		return r, err
	}
	if queued {
		settled = count(`SELECT count(*) FROM buyers b WHERE run_id = $1 AND CASE
			WHEN EXISTS (SELECT FROM queue_entries e WHERE e.run_id = b.run_id AND e.buyer_id = b.buyer_id)
			THEN NOT EXISTS (SELECT FROM queue_entries e WHERE e.run_id = b.run_id AND e.buyer_id = b.buyer_id AND e.closed_at IS NULL)
			ELSE (SELECT closed_at IS NOT NULL FROM queues q WHERE q.run_id = b.run_id) END`)
	}

	// I1: the current state must be exactly what the history adds up to. Each
	// step continues the one before, and a seat is given back by the same hold
	// that took it.
	drift := count(`
		WITH chain AS (
			SELECT seat_id, seat_version, from_state, to_state, reservation_id,
			       row_number() OVER w AS position,
			       lag(to_state, 1, 'AVAILABLE') OVER w AS previous,
			       lag(reservation_id) OVER w AS previous_hold,
			       lead(1) OVER w IS NULL AS latest
			FROM domain_events WHERE run_id = $1
			WINDOW w AS (PARTITION BY seat_id ORDER BY seat_version))
		SELECT (SELECT count(*) FROM chain WHERE seat_version <> position OR from_state <> previous
		          OR (from_state <> 'AVAILABLE' AND reservation_id IS DISTINCT FROM previous_hold))
		     + (SELECT count(*) FROM seats s LEFT JOIN chain c ON c.seat_id = s.seat_id AND c.latest
		        WHERE s.run_id = $1 AND (s.version <> coalesce(c.seat_version, 0)
		          OR s.state <> coalesce(c.to_state, 'AVAILABLE')
		          OR (s.state <> 'AVAILABLE' AND s.active_reservation_id IS DISTINCT FROM c.reservation_id)))`)
	// Every reservation tells its whole story in events, in order, with matching
	// owner and times.
	untold := count(holds + `
		SELECT count(*) FROM holds h WHERE
		  (SELECT array_agg(kind ORDER BY seat_version) FROM domain_events e
		    WHERE e.run_id = h.run_id AND e.reservation_id = h.reservation_id AND e.seat_id = h.seat_id AND e.buyer_id = h.buyer_id
		      AND e.occurred_at = CASE e.kind WHEN 'seat.held' THEN h.created_at WHEN 'checkout.started' THEN h.started_at ELSE h.closed_at END)
		  IS DISTINCT FROM ARRAY['seat.held'] || CASE WHEN h.payment_deadline IS NULL THEN ARRAY[]::text[] ELSE ARRAY['checkout.started'] END
		    || CASE h.state WHEN 'HELD' THEN ARRAY[]::text[] WHEN 'PAYMENT_PENDING' THEN ARRAY[]::text[]
		      WHEN 'CANCELLED' THEN ARRAY['hold.cancelled'] WHEN 'CONFIRMED' THEN ARRAY['seat.confirmed'] WHEN 'DECLINED' THEN ARRAY['payment.declined']
		      ELSE CASE WHEN h.payment_deadline IS NULL THEN ARRAY['hold.expired'] ELSE ARRAY['payment.expired'] END END`)

	// I2: ownership is counted from reservations, not from the seat row.
	sharedBuyers := count(holds + `SELECT count(DISTINCT a.buyer_id) FROM holds a JOIN holds b ON a.buyer_id = b.buyer_id AND ` + clash)
	// The ledger has no uniqueness rule for seats, so a second sale would show.
	soldTwice := count(`SELECT count(*) FROM (SELECT FROM receipt_ledger WHERE run_id = $1 GROUP BY seat_id HAVING count(DISTINCT order_id) > 1
		UNION ALL SELECT FROM receipt_ledger WHERE run_id = $1 GROUP BY buyer_id HAVING count(DISTINCT order_id) > 1) t`)
	strays := count(`SELECT count(*) FROM reservations r JOIN seats s USING (run_id, seat_id)
		WHERE r.run_id = $1 AND r.state IN ` + active + ` AND s.active_reservation_id IS DISTINCT FROM r.reservation_id`)

	// I3: every success names a real hold for the same buyer and seat, every
	// hold was reported to somebody exactly once. The same goes for cancellations
	// and checkouts.
	mismatched := count(`
		SELECT count(*) FROM (SELECT * FROM commands WHERE run_id = $1 AND status = 201) c
		FULL JOIN (SELECT * FROM reservations WHERE run_id = $1) r
		  ON r.reservation_id = c.response->>'holdId'
		WHERE c.command_id IS NULL OR r.reservation_id IS NULL
		   OR c.buyer_id <> r.buyer_id OR c.seat_id <> r.seat_id OR c.reservation_id <> r.reservation_id`) +
		count(`
		SELECT count(*) FROM (SELECT * FROM commands WHERE run_id = $1 AND status = 200) c
		FULL JOIN (SELECT * FROM reservations WHERE run_id = $1 AND state = 'CANCELLED') r
		  ON r.reservation_id = c.response->>'holdId'
		WHERE c.command_id IS NULL OR r.reservation_id IS NULL
		   OR c.buyer_id <> r.buyer_id OR c.seat_id <> r.seat_id OR c.decided_at <> r.closed_at`) +
		count(`
		SELECT count(*) FROM (SELECT * FROM commands WHERE run_id = $1 AND status = 202) c
		FULL JOIN (SELECT * FROM checkouts WHERE run_id = $1) k ON k.checkout_id = c.response->>'checkoutId'
		WHERE c.command_id IS NULL OR k.checkout_id IS NULL OR c.buyer_id <> k.buyer_id OR c.seat_id <> k.seat_id
		   OR c.reservation_id <> k.reservation_id OR c.decided_at <> k.started_at`)
	// An order, its receipt and its confirmed reservation are the same sale,
	// and none of the three exists alone.
	unbacked := count(holds + `
		SELECT count(*) FROM (SELECT * FROM orders WHERE run_id = $1) o
		FULL JOIN (SELECT * FROM receipt_ledger WHERE run_id = $1) l ON l.order_id = o.order_id
		FULL JOIN (SELECT * FROM holds WHERE state = 'CONFIRMED') h ON h.reservation_id = o.reservation_id
		WHERE o.order_id IS NULL OR l.order_id IS NULL OR h.reservation_id IS NULL
		   OR (o.seat_id, o.buyer_id, o.confirmed_at) IS DISTINCT FROM (l.seat_id, l.buyer_id, l.issued_at)
		   OR (o.seat_id, o.buyer_id, o.checkout_id, o.confirmed_at) IS DISTINCT FROM (h.seat_id, h.buyer_id, h.checkout_id, h.closed_at)`)

	// I5: no reservation ended on the wrong side of its deadline, and every refusal
	// was true at the moment it was decided.
	misjudged := count(holds + `SELECT count(*) FROM holds WHERE created_at >= expires_at
		OR started_at >= expires_at OR started_at >= payment_deadline OR (started_at IS NULL) <> (payment_deadline IS NULL)
		OR (state = 'CANCELLED' AND closed_at >= expires_at) OR (state IN ('CONFIRMED', 'DECLINED') AND closed_at >= payment_deadline)
		OR (state = 'EXPIRED' AND closed_at < ended_at)`)
	untrue := count(holds + `
		SELECT count(*) FROM commands c WHERE c.run_id = $1 AND NOT CASE c.response->>'code'
		  WHEN 'SEAT_UNAVAILABLE' THEN EXISTS (SELECT FROM holds h WHERE h.seat_id = c.seat_id AND h.buyer_id <> c.buyer_id
		    AND h.created_at <= c.decided_at AND c.decided_at < h.ended_at)
		  WHEN 'BUYER_HAS_ACTIVE_HOLD' THEN EXISTS (SELECT FROM holds h WHERE h.buyer_id = c.buyer_id
		    AND h.created_at <= c.decided_at AND c.decided_at < h.ended_at)
		  WHEN 'HOLD_EXPIRED' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.state = 'EXPIRED' AND h.ended_at <= c.decided_at)
		  WHEN 'HOLD_ALREADY_CANCELLED' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.state = 'CANCELLED' AND h.closed_at <= c.decided_at)
		  WHEN 'NOT_HOLD_OWNER' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.buyer_id <> c.buyer_id)
		  WHEN 'BUYER_ALREADY_BOOKED' THEN EXISTS (SELECT FROM holds h WHERE h.buyer_id = c.buyer_id
		    AND h.state = 'CONFIRMED' AND h.closed_at <= c.decided_at)
		  WHEN 'CHECKOUT_ALREADY_STARTED' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.checkout_id = c.response->>'checkoutId' AND h.started_at <= c.decided_at)
		  WHEN 'PAYMENT_IN_PROGRESS' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.started_at <= c.decided_at AND c.decided_at < h.payment_deadline)
		  WHEN 'PAYMENT_DECLINED' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.state = 'DECLINED' AND h.closed_at <= c.decided_at)
		  WHEN 'BOOKING_CONFIRMED' THEN EXISTS (SELECT FROM holds h WHERE h.reservation_id = c.response->>'holdId'
		    AND h.state = 'CONFIRMED' AND h.closed_at <= c.decided_at)
		  WHEN 'SOLD_OUT' THEN NOT EXISTS (SELECT FROM seats s WHERE s.run_id = c.run_id AND NOT EXISTS (
		    SELECT FROM holds h WHERE h.seat_id = s.seat_id AND h.state = 'CONFIRMED' AND h.closed_at <= c.decided_at))
		  WHEN 'ADMISSION_REQUIRED' THEN NOT EXISTS (` + goodGrant + `)
		  WHEN 'ADMISSION_EXPIRED' THEN NOT EXISTS (` + goodGrant + `) AND EXISTS (SELECT FROM admission_grants g
		    WHERE g.run_id = c.run_id AND g.buyer_id = c.buyer_id AND g.expires_at <= c.decided_at)
		  ELSE c.status < 300 OR c.status = 404 END`)

	var final trace.FinalRead
	final.Capacity = count(`SELECT count(*) FROM seats WHERE run_id = $1`)
	final.OccupiedSeats = count(`SELECT count(*) FROM seats WHERE run_id = $1 AND state <> 'AVAILABLE'`)
	r.Holds = count(`SELECT count(*) FROM reservations WHERE run_id = $1`)
	r.DistinctRefs = count(`SELECT count(DISTINCT order_id) FROM receipt_ledger WHERE run_id = $1`)
	if err != nil {
		return r, err
	}
	// The offending orders, or the holds where it did not get as far as an order.
	rows, err := tx.Query(ctx, holds+`SELECT DISTINCT coalesce(o.order_id, a.reservation_id) FROM holds a
		JOIN holds b ON a.seat_id = b.seat_id AND `+clash+` LEFT JOIN orders o ON o.run_id = a.run_id AND o.reservation_id = a.reservation_id
		UNION SELECT order_id FROM (SELECT order_id, count(*) OVER (PARTITION BY seat_id) AS sold FROM receipt_ledger WHERE run_id = $1) l WHERE sold > 1
		ORDER BY 1`, runID)
	if err != nil {
		return r, err
	}
	if r.ConflictingRef, err = pgx.AppendRows([]string{}, rows, pgx.RowTo[string]); err != nil {
		return r, err
	}
	r.SeatCountAlone = seatCount(final)

	complete := inOrder
	if crowd != nil {
		told, err := compareCrowd(ctx, tx, &r, *crowd)
		if err != nil {
			return r, err
		}
		complete = told && complete
	} else {
		complete = r.check("I8", "Every buyer is accounted for", planned > 0 && planned == settled, "%d planned, %d settled", planned, settled) && complete
	}
	complete = r.check("I1", "State matches history", final.Capacity > 0 && drift+untold == 0, "seats: %d, disagreements with the event history: %d", final.Capacity, drift+untold) && complete
	complete = r.check("I3", "Replies match the ledger", mismatched+unbacked == 0,
		"successful replies without a matching change: %d, orders, receipts and sold seats that do not match: %d", mismatched, unbacked) && complete
	complete = r.check("I5", "Every decision fits the clock", misjudged+untrue == 0, "reservations ended on the wrong side of their deadline: %d, refusals that were not true when decided: %d", misjudged, untrue) && complete
	if err := payments(ctx, tx, provider, &r, runID); err != nil {
		return r, err
	}
	complete = r.Checks[len(r.Checks)-1].OK && complete
	recovered, err := recovery(ctx, tx, &r, runID)
	if err != nil {
		return r, err
	}
	complete = recovered && complete
	single := r.check("I2", "One owner per seat", len(r.ConflictingRef) == 0 && sharedBuyers == 0 && strays == 0 && soldTwice == 0,
		"orders: %d, holds granted: %d, seats: %d, buyers with two at once: %d, reservations not on their seat: %d, sold twice: %d",
		r.DistinctRefs, r.Holds, final.Capacity, sharedBuyers, strays, soldTwice)
	switch {
	case !single:
		r.Verdict = Oversold
	case !complete || r.Holds == 0:
		r.Verdict = Incomplete
	default:
		r.Verdict = OneWinner
	}
	return r, nil
}

// Protected combines the database check with what the clients recorded. The
// two must agree on which order exists.
func Protected(ctx context.Context, db, provider Beginner, t trace.Trace) (Report, error) {
	r, err := Run(ctx, db, provider, t.RunID)
	if err != nil {
		return r, err
	}
	seen := Trace(t)
	for _, c := range seen.Checks {
		c.ID, c.Label = "CLIENT-"+c.ID, c.Label+", from the clients' side"
		r.Checks = append(r.Checks, c)
	}
	var sold string
	err = scalar(ctx, db, `SELECT coalesce(string_agg(order_id, ','), '') FROM receipt_ledger WHERE run_id = $1`, t.RunID, &sold)
	if err != nil {
		return r, err
	}
	agree := r.check("AGREE", "Clients and database name the same order", sold != "" && sold == t.Final.Ref, "database %s, clients %s", sold, t.Final.Ref)
	if r.Verdict == OneWinner && (seen.Verdict != OneWinner || !agree) {
		r.Verdict = Incomplete
		if seen.Verdict == Oversold {
			r.Verdict = Oversold
		}
	}
	return r, nil
}

func scalar(ctx context.Context, db Beginner, sql, arg string, into any) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	return tx.QueryRow(ctx, sql, arg).Scan(into)
}
