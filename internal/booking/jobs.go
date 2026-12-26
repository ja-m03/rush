package booking

import (
	"context"
	"errors"
	"time"

	"rush/internal/payment"

	"github.com/jackc/pgx/v5"
)

// How an answer from the provider was used. Only the first one of its kind has
// any effect. The names are stored in payment_answers.
const (
	EffectNone       = "none"
	EffectConfirmed  = "order_confirmed"
	EffectReleased   = "seat_released"
	EffectVoidQueued = "void_queued"
	EffectSettled    = "settled"
	EffectUnresolved = "unresolved"
	EffectRepeated   = "repeated" // never stored: we already knew
)

var (
	ErrStaleLease       = errors.New("another worker has taken this job over")
	ErrUnknownOperation = errors.New("no such payment operation")
	ErrContradiction    = errors.New("the provider contradicts itself")
)

// Job is one payment operation a worker has leased.
type Job struct {
	RunID, OperationKey string
	Kind                payment.Kind
	Attempt, Allowed    int
	Token               int64
	CheckoutID          string
	BuyerID, Currency   string
	AuthorizationID     string
	AmountMinor         int64
	Trace               string // the request that started the checkout, for the logs
}

// How an attempt ended that did not settle its operation, as job_attempts has it.
const (
	ResultPending       = "pending"
	ResultNoAnswer      = "no_answer"
	ResultRejected      = "rejected"
	ResultContradiction = "contradiction"
	ResultFailed        = "failed"
)

// Request is what the provider must be asked. It is the same on every attempt.
func (j Job) Request() payment.Request {
	if j.Kind != payment.Authorize {
		return payment.Request{Kind: j.Kind, AuthorizationID: j.AuthorizationID}
	}
	return payment.Request{Kind: j.Kind, PaymentID: j.CheckoutID, BuyerID: j.BuyerID, AmountMinor: j.AmountMinor, Currency: j.Currency}
}

// Register records which process a worker is, so that its attempts can be traced
// back to it after it is gone.
func (s *Service) Register(ctx context.Context, worker string, pid int) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO workers (worker_id, pid, crew) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, worker, pid, crewOr(s.Crew))
	return err
}

func crewOr(named string) string {
	if named == "" {
		return "house"
	}
	return named
}

// enqueue stores a payment operation in the caller's transaction, under a key
// that follows from the checkout. A second one of its kind cannot exist.
func enqueue(ctx context.Context, tx pgx.Tx, runID, checkoutID string, kind payment.Kind, authorizationID string, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO jobs (run_id, operation_key, kind, checkout_id, authorization_id, created_at, available_at)
		VALUES ($1, $2, $3, $4, nullif($5, ''), $6, $6)`, runID, checkoutID+":"+string(kind), kind, checkoutID, authorizationID, at)
	return err
}

// Lease takes up to limit due jobs of its crew for this worker. The leases are committed
// before anybody calls the provider. SKIP LOCKED is fine here because any
// worker of a crew may do any of its jobs. It would be wrong for deciding who gets a seat.
func (s *Service) Lease(ctx context.Context, worker string, limit int, lease time.Duration) ([]Job, error) {
	// A worker that died on its last allowed attempt left nobody to say so.
	if _, err := s.Pool.Exec(ctx, `UPDATE jobs SET state = 'EXHAUSTED', finished_at = clock_timestamp(),
		last_error = coalesce(last_error, 'the last worker never reported back')
		WHERE state = 'OPEN' AND attempts >= attempts_allowed AND lease_expires_at <= coalesce($1::timestamptz, clock_timestamp())`, s.pinned()); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `WITH due AS MATERIALIZED (
			SELECT run_id, operation_key FROM jobs
			WHERE state = 'OPEN' AND attempts < attempts_allowed AND available_at <= coalesce($5::timestamptz, clock_timestamp())
			  AND (lease_expires_at IS NULL OR lease_expires_at <= coalesce($5::timestamptz, clock_timestamp()))
			  AND (SELECT crew FROM runs r WHERE r.run_id = jobs.run_id) = $4
			ORDER BY available_at LIMIT $2 FOR UPDATE SKIP LOCKED),
		taken AS (
			UPDATE jobs j SET attempts = attempts + 1, lease_token = lease_token + 1, lease_owner = $1,
				lease_expires_at = coalesce($5::timestamptz, clock_timestamp()) + $3 * interval '1 millisecond'
			FROM due WHERE (j.run_id, j.operation_key) = (due.run_id, due.operation_key) RETURNING j.*),
		logged AS (
			INSERT INTO job_attempts (run_id, operation_key, attempt, lease_token, worker_id, leased_at, lease_expires_at)
			SELECT run_id, operation_key, attempts, lease_token, $1, lease_expires_at - $3 * interval '1 millisecond', lease_expires_at FROM taken)
		SELECT t.run_id, t.operation_key, t.kind, t.attempts, t.attempts_allowed, t.lease_token, t.checkout_id,
			c.buyer_id, c.currency, coalesce(t.authorization_id, ''), c.amount_minor, `+traceSQL+`
		FROM taken t JOIN checkouts c USING (run_id, checkout_id)`, worker, limit, lease.Milliseconds(), crewOr(s.Crew), s.pinned())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Job])
}

// Postpone gives a leased job back after an attempt that settled nothing. With
// the budget spent, or when trying again cannot help, the job stops and stays
// visible as unresolved.
func (s *Service) Postpone(ctx context.Context, j Job, after time.Duration, result, why string, giveUp bool) error {
	state := "OPEN"
	if giveUp || j.Attempt >= j.Allowed {
		state = "EXHAUSTED"
	}
	tag, err := s.Pool.Exec(ctx, `WITH ended AS (UPDATE job_attempts SET ended_at = clock_timestamp(), result = $7
			WHERE run_id = $1 AND operation_key = $2 AND lease_token = $3 AND ended_at IS NULL)
		UPDATE jobs SET state = $4, lease_expires_at = NULL, last_error = $5,
		available_at = coalesce($8::timestamptz, clock_timestamp()) + $6 * interval '1 millisecond',
		finished_at = CASE $4 WHEN 'EXHAUSTED' THEN clock_timestamp() END
		WHERE run_id = $1 AND operation_key = $2 AND lease_token = $3 AND state = 'OPEN'`,
		j.RunID, j.OperationKey, j.Token, state, why, after.Milliseconds(), result, s.pinned())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrStaleLease
	}
	return err
}

// Reconcile gives a run's stuck payments a fresh budget. The operation keys
// stay the same, so whatever already happened is found, not repeated.
func (s *Service) Reconcile(ctx context.Context, runID string) (reopened int64, err error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE jobs SET state = 'OPEN', finished_at = NULL, available_at = coalesce($2::timestamptz, clock_timestamp()),
		attempts_allowed = attempts + 12 WHERE run_id = $1 AND state = 'EXHAUSTED'`, runID, s.pinned())
	return tag.RowsAffected(), err
}
