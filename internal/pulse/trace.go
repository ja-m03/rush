package pulse

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Window is how far back the payments chart looks.
const Window = 10 * time.Minute

// Shown bounds the chart. The slowest come first, so what is left out is never
// what somebody is looking for.
const Shown = 250

// Payment is one operation, as one dot on a chart.
type Payment struct {
	Trace     string    `json:"trace"` // empty if it was not started by a request
	RunID     string    `json:"runId"`
	SeatID    string    `json:"seatId"`
	Operation string    `json:"operation"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"` // open, done or unresolved
	Attempts  int       `json:"attempts"`
	StartedAt time.Time `json:"startedAt"`
	TookMs    int64     `json:"tookMs"` // so far, while it is open
}

// Payments lists the operations of the last minutes, unfinished and slow ones
// first, and all that are unresolved however old they are. total counts all
// that qualify.
func Payments(ctx context.Context, pool *pgxpool.Pool, limit int) (list []Payment, total int, err error) {
	rows, err := pool.Query(ctx, `WITH stuck AS (
			SELECT run_id, operation_key FROM jobs WHERE state = 'EXHAUSTED'
			UNION SELECT run_id, operation_key FROM payment_answers WHERE status = 'refused'),
		found AS (SELECT run_id, operation_key FROM jobs WHERE created_at > clock_timestamp() - $1 * interval '1 millisecond'
			UNION SELECT run_id, operation_key FROM jobs WHERE state = 'OPEN' UNION SELECT * FROM stuck),
		told AS (SELECT j.*, s.run_id IS NOT NULL AS unresolved, extract(epoch FROM coalesce(j.finished_at, clock_timestamp()) - j.created_at) * 1000 AS took
			FROM found JOIN jobs j USING (run_id, operation_key) LEFT JOIN stuck s USING (run_id, operation_key))
		SELECT coalesce((SELECT request_id FROM commands m WHERE m.run_id = c.run_id AND m.buyer_id = c.buyer_id AND m.operation = 'checkout' AND m.reservation_id = c.reservation_id), ''),
			c.run_id, c.seat_id, t.operation_key, t.kind, CASE WHEN t.unresolved THEN 'unresolved' WHEN t.state = 'OPEN' THEN 'open' ELSE 'done' END,
			t.attempts, t.created_at, t.took::bigint, t.total
		FROM (SELECT *, count(*) OVER () AS total FROM told ORDER BY unresolved DESC, state = 'OPEN' DESC, took DESC, operation_key LIMIT $2) t
		JOIN checkouts c USING (run_id, checkout_id) ORDER BY t.unresolved DESC, t.state = 'OPEN' DESC, t.took DESC, t.operation_key`, Window.Milliseconds(), limit)
	if err != nil {
		return nil, 0, err
	}
	list, err = pgx.AppendRows([]Payment{}, rows, func(row pgx.CollectableRow) (p Payment, err error) {
		return p, row.Scan(&p.Trace, &p.RunID, &p.SeatID, &p.Operation, &p.Kind, &p.State, &p.Attempts, &p.StartedAt, &p.TookMs, &total)
	})
	return list, total, err
}

var ErrNoTrace = errors.New("no checkout was started by this request")

// Trace is everything that followed from one request to pay, put together from
// what each program wrote down. Its name is the number of that request, which
// is also in the logs of all of them.
type Trace struct {
	Trace      string    `json:"trace"`
	RunID      string    `json:"runId"`
	SeatID     string    `json:"seatId"`
	BuyerID    string    `json:"buyerId"`
	HoldID     string    `json:"holdId"`
	CheckoutID string    `json:"checkoutId"`
	State      string    `json:"state"` // of the hold: PAYMENT_PENDING, CONFIRMED, DECLINED or EXPIRED
	StartedAt  time.Time `json:"startedAt"`
	ReadAt     time.Time `json:"readAt"`
	Steps      []Step    `json:"steps"`
	Truncated  bool      `json:"truncated"`
}

// Step is one part of it. What tells which fields it has.
type Step struct {
	What      string     `json:"what"` // request, operation, attempt, answer or seat
	By        string     `json:"by"`   // api, database, worker or provider
	At        time.Time  `json:"at"`
	EndedAt   *time.Time `json:"endedAt,omitempty"` // null while under way
	Operation string     `json:"operation,omitempty"`
	Kind      string     `json:"kind,omitempty"` // of the operation, or of the seat's change
	Attempt   int        `json:"attempt,omitempty"`
	Worker    string     `json:"worker,omitempty"`
	Result    string     `json:"result,omitempty"`
	Source    string     `json:"source,omitempty"` // how an answer came: reply, lookup or callback
	LeaseEnds *time.Time `json:"leaseEndsAt,omitempty"`
}

const steps = 200

// Find puts a trace together.
func Find(ctx context.Context, pool *pgxpool.Pool, trace string) (t Trace, err error) {
	t.Trace = trace
	var step Step
	step.What, step.By, step.Kind = "request", "api", "checkout"
	err = pool.QueryRow(ctx, `SELECT c.run_id, c.seat_id, c.buyer_id, c.reservation_id, c.checkout_id, r.state, m.arrived_at, m.decided_at, clock_timestamp()
		FROM commands m JOIN checkouts c USING (run_id, reservation_id) JOIN reservations r USING (run_id, reservation_id)
		WHERE m.request_id = $1 AND m.operation = 'checkout' AND m.reservation_id IS NOT NULL LIMIT 1`, trace).
		Scan(&t.RunID, &t.SeatID, &t.BuyerID, &t.HoldID, &t.CheckoutID, &t.State, &t.StartedAt, &step.EndedAt, &t.ReadAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNoTrace
	}
	if err != nil {
		return t, err
	}
	step.At = t.StartedAt
	rows, err := pool.Query(ctx, `WITH mine AS (SELECT * FROM jobs WHERE run_id = $1 AND checkout_id = $2)
		SELECT * FROM (
			SELECT 'operation' AS what, 'database' AS by, created_at AS at, finished_at AS ended, operation_key, kind, attempts AS attempt, '' AS worker, lower(state) AS result, '' AS source, NULL::timestamptz AS lease FROM mine
			UNION ALL SELECT 'attempt', 'worker', a.leased_at, a.ended_at, a.operation_key, j.kind, a.attempt, a.worker_id, coalesce(a.result, ''), '', a.lease_expires_at
				FROM job_attempts a JOIN mine j USING (run_id, operation_key)
			UNION ALL SELECT 'answer', 'provider', p.received_at, p.received_at, p.operation_key, j.kind, 0, '', p.status, p.source, NULL
				FROM payment_answers p JOIN mine j USING (run_id, operation_key)
			UNION ALL SELECT 'seat', 'database', occurred_at, occurred_at, coalesce(operation_key, ''), kind, 0, '', to_state, '', NULL
				FROM domain_events WHERE run_id = $1 AND reservation_id = $3) x
		ORDER BY at, array_position(ARRAY['seat', 'operation', 'attempt', 'answer'], what), operation_key, attempt LIMIT $4`, t.RunID, t.CheckoutID, t.HoldID, steps+1)
	if err != nil {
		return t, err
	}
	if t.Steps, err = pgx.AppendRows([]Step{step}, rows, pgx.RowToStructByPos[Step]); err != nil {
		return t, err
	}
	if len(t.Steps) > steps {
		t.Steps, t.Truncated = t.Steps[:steps], true
	}
	return t, nil
}
