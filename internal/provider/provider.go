// Package provider is a synthetic payment provider. It runs as its own program
// on its own database, so the booking service can lose contact with it exactly
// as it could with a real one. It holds no money, cards or bank details.
package provider

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"rush/internal/id"
	"rush/internal/payment"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var Migrations embed.FS

const Database = "rush_provider"

// The scenarios. A fault applies to the first attempt of each operation key,
// counted in the database, so a restart does not bring it back.
const (
	Approve        = "approve"
	Decline        = "decline"
	TimeoutFirst   = "timeout_first"    // the request is ignored, nothing is recorded
	LoseFirstReply = "lose_first_reply" // the effect is stored, then the connection drops
	AnswerLate     = "answer_late"      // an authorization stays pending for a while

	ShuffledCallbacks = "shuffled_callbacks" // answers are announced repeatedly and out of order
	CaptureOutage     = "capture_outage"     // captures fail until the caller has spent all its tries
)

var Scenarios = []string{Approve, Decline, TimeoutFirst, LoseFirstReply, AnswerLate, ShuffledCallbacks, CaptureOutage}

const (
	answered  = "answered"
	dropped   = "dropped_before_processing"
	replyLost = "reply_lost"
	noService = "unavailable"

	// outageTries is as many tries as a booking worker has.
	outageTries = 12
)

var (
	ErrKeyReused            = errors.New("operation key was used for a different request")
	ErrPaymentTaken         = errors.New("payment already has an authorize operation under another key")
	ErrUnknownAuthorization = errors.New("unknown authorization")
	ErrNotRecorded          = errors.New("operation not recorded")
	ErrScenarioFixed        = errors.New("scenario can no longer change")
)

type Service struct {
	Pool *pgxpool.Pool
	// Delay is how long AnswerLate keeps an authorization pending.
	Delay time.Duration
}

// Performed is a settled answer and what to do with the reply that carries it.
type Performed struct {
	payment.Result
	Replayed bool
	handling string
}

func fingerprint(req payment.Request) string {
	raw, err := json.Marshal(req) // typed and validated, so field order is fixed
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// lock makes transactions that name the same thing take turns. The provider's
// role cannot update rows, so it cannot lock them either.
func lock(ctx context.Context, tx pgx.Tx, what, runID, name string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, what+"|"+runID+"|"+name)
	return err
}

// Perform settles an operation once. Every later call with the same key gets
// the same answer. Locks are taken in the order operation key, authorization.
func (s *Service) Perform(ctx context.Context, runID, key string, req payment.Request) (out Performed, err error) {
	print := fingerprint(req)
	err = pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, "operation", runID, key); err != nil {
			return err
		}
		var stored string
		err := tx.QueryRow(ctx, `SELECT fingerprint FROM operations WHERE run_id = $1 AND operation_key = $2`, runID, key).Scan(&stored)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if known && stored != print {
			return ErrKeyReused
		}
		about := req
		if req.Kind != payment.Authorize {
			if err := lock(ctx, tx, "authorization", runID, req.AuthorizationID); err != nil {
				return err
			}
			if about, err = authorized(ctx, tx, runID, req); err != nil {
				return err
			}
		}
		scenario := Approve
		err = tx.QueryRow(ctx, `SELECT name FROM scenarios WHERE run_id = $1 AND buyer_id = $2`, runID, about.BuyerID).Scan(&scenario)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if out.handling, err = attempt(ctx, tx, runID, key, req.Kind, scenario); err != nil || out.handling == dropped || out.handling == noService {
			return err
		}
		if !known {
			if err := s.settle(ctx, tx, runID, key, print, scenario, about); err != nil {
				return err
			}
		}
		out.Replayed = known
		out.Result, err = read(ctx, tx, runID, key)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "one_authorize_per_payment" {
		err = ErrPaymentTaken
	}
	return out, err
}

// authorized fills in payment, buyer and price from the authorization that a
// capture or void refers to. One that is still pending does not count yet.
func authorized(ctx context.Context, tx pgx.Tx, runID string, req payment.Request) (payment.Request, error) {
	err := tx.QueryRow(ctx, `SELECT o.payment_id, o.buyer_id, o.amount_minor, o.currency
		FROM authorizations a JOIN operations o USING (run_id, operation_key)
		WHERE a.run_id = $1 AND a.authorization_id = $2 AND o.available_at <= clock_timestamp()`, runID, req.AuthorizationID).
		Scan(&req.PaymentID, &req.BuyerID, &req.AmountMinor, &req.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrUnknownAuthorization
	}
	return req, err
}

// attempt records that a request arrived and decides whether a fault hits it.
func attempt(ctx context.Context, tx pgx.Tx, runID, key string, kind payment.Kind, scenario string) (handling string, err error) {
	var number int
	if err := tx.QueryRow(ctx, `SELECT count(*) + 1 FROM attempts WHERE run_id = $1 AND operation_key = $2`, runID, key).Scan(&number); err != nil {
		return "", err
	}
	handling = answered
	if number == 1 {
		switch scenario {
		case TimeoutFirst:
			handling = dropped
		case LoseFirstReply:
			handling = replyLost
		}
	}
	if scenario == CaptureOutage && kind == payment.Capture && number <= outageTries {
		handling = noService
	}
	_, err = tx.Exec(ctx, `INSERT INTO attempts (run_id, operation_key, attempt, kind, handling, received_at)
		VALUES ($1, $2, $3, $4, $5, clock_timestamp())`, runID, key, number, kind, handling)
	return handling, err
}

// settle decides a new operation and writes the answer together with its effect.
func (s *Service) settle(ctx context.Context, tx pgx.Tx, runID, key, print, scenario string, req payment.Request) error {
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	outcome, reason, authorization, available := payment.Approved, "", req.AuthorizationID, now
	if req.Kind == payment.Authorize {
		authorization = id.New("auth")
		if scenario == Decline {
			outcome, reason, authorization = payment.Declined, payment.ReasonDeclined, ""
		}
		if scenario == AnswerLate {
			available = now.Add(s.Delay)
		}
	} else {
		outcome = map[payment.Kind]payment.Status{payment.Capture: payment.Captured, payment.Void: payment.Voided}[req.Kind]
		var ending payment.Kind
		err := tx.QueryRow(ctx, `SELECT kind FROM settlements WHERE run_id = $1 AND authorization_id = $2`, runID, authorization).Scan(&ending)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			outcome = payment.Refused
			reason = map[payment.Kind]string{payment.Capture: payment.ReasonAlreadyCaptured, payment.Void: payment.ReasonAlreadyVoided}[ending]
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO operations
		(run_id, operation_key, kind, fingerprint, payment_id, buyer_id, amount_minor, currency, outcome, reason, authorization_id, accepted_at, available_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10, ''), nullif($11, ''), $12, $13)`,
		runID, key, req.Kind, print, req.PaymentID, req.BuyerID, req.AmountMinor, req.Currency, outcome, reason, authorization, now, available); err != nil {
		return err
	}
	var err error
	switch outcome {
	case payment.Approved:
		_, err = tx.Exec(ctx, `INSERT INTO authorizations (run_id, authorization_id, operation_key, created_at) VALUES ($1, $2, $3, $4)`,
			runID, authorization, key, now)
	case payment.Captured, payment.Voided:
		_, err = tx.Exec(ctx, `INSERT INTO settlements (run_id, effect_id, authorization_id, kind, operation_key, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			runID, id.New("eff"), authorization, req.Kind, key, now)
	}
	if err != nil {
		return err
	}
	return schedule(ctx, tx, runID, key, scenario, now, available)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// read is the only way an answer leaves the provider, for a first reply, a
// repeat and a lookup alike. Before its time an answer is just "pending".
func read(ctx context.Context, db querier, runID, key string) (r payment.Result, err error) {
	var available time.Time
	var ready bool
	err = db.QueryRow(ctx, `SELECT o.run_id, o.operation_key, o.kind, o.outcome, coalesce(o.reason, ''), o.payment_id,
		coalesce(o.authorization_id, ''), coalesce(s.effect_id, ''), o.amount_minor, o.currency, o.accepted_at,
		o.available_at, o.available_at <= clock_timestamp()
		FROM operations o LEFT JOIN settlements s USING (run_id, operation_key)
		WHERE o.run_id = $1 AND o.operation_key = $2`, runID, key).
		Scan(&r.RunID, &r.OperationKey, &r.Kind, &r.Status, &r.Reason, &r.PaymentID,
			&r.AuthorizationID, &r.EffectID, &r.AmountMinor, &r.Currency, &r.AcceptedAt, &available, &ready)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotRecorded
	}
	r.AcceptedAt = r.AcceptedAt.UTC()
	if !ready {
		available = available.UTC()
		r.Status, r.Reason, r.AuthorizationID, r.EffectID, r.AvailableAt = payment.Pending, "", "", "", &available
	}
	return r, err
}

// Lookup reports a settled operation and changes nothing.
func (s *Service) Lookup(ctx context.Context, runID, key string) (payment.Result, error) {
	return read(ctx, s.Pool, runID, key)
}

// SetScenario fixes how one buyer will be treated. Repeating the same choice
// is fine. It cannot change afterwards, or once the buyer has an operation.
func (s *Service) SetScenario(ctx context.Context, runID, buyerID, name string) error {
	if !slices.Contains(Scenarios, name) {
		return errors.New("unknown scenario")
	}
	var chosen string
	_, err := s.Pool.Exec(ctx, `INSERT INTO scenarios (run_id, buyer_id, name) SELECT $1, $2, $3
		WHERE NOT EXISTS (SELECT FROM operations WHERE run_id = $1 AND buyer_id = $2) ON CONFLICT DO NOTHING`, runID, buyerID, name)
	if err != nil {
		return err
	}
	err = s.Pool.QueryRow(ctx, `SELECT name FROM scenarios WHERE run_id = $1 AND buyer_id = $2`, runID, buyerID).Scan(&chosen)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && chosen != name) {
		return ErrScenarioFixed
	}
	return err
}
