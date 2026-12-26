// Package booking holds the rules for claiming a seat. PostgreSQL decides
// every contested outcome. This code only asks and records the answer.
package booking

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"rush/internal/admission"
	"rush/internal/id"
	"rush/internal/manifest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	CodeSeatUnavailable = "SEAT_UNAVAILABLE"
	CodeSeatNotFound    = "SEAT_NOT_FOUND"
	CodeBuyerHasHold    = "BUYER_HAS_ACTIVE_HOLD"
	CodeHoldNotFound    = "HOLD_NOT_FOUND"
	CodeNotHoldOwner    = "NOT_HOLD_OWNER"
	CodeHoldCancelled   = "HOLD_ALREADY_CANCELLED"
	CodeHoldExpired     = "HOLD_EXPIRED"
	CodeBuyerHasOrder   = "BUYER_ALREADY_BOOKED"
	CodeCheckoutStarted = "CHECKOUT_ALREADY_STARTED"
	CodePaymentStarted  = "PAYMENT_IN_PROGRESS"
	CodePaymentDeclined = "PAYMENT_DECLINED"
	CodeBookingFinal    = "BOOKING_CONFIRMED"
	CodeNotAdmitted     = "ADMISSION_REQUIRED"
	CodeGrantExpired    = "ADMISSION_EXPIRED"
	CodeSoldOut         = "SOLD_OUT"
)

var (
	ErrKeyReused      = errors.New("idempotency key was used with a different request")
	ErrUnknownSession = errors.New("unknown buyer session")
	ErrNotFound       = errors.New("not found")
)

type Service struct {
	Pool *pgxpool.Pool
	// Crew limits which runs' payments this process works on. Empty is the house
	// crew, which does everything except runs that ask for another one.
	Crew string
	// clock replaces the database clock in this package's tests, to stand
	// exactly on a deadline. Nothing outside the package can set it.
	clock func() time.Time
	// Reached is told when a payment job arrives at a Boundary. Only tests and
	// the crashtest build of the worker set it.
	Reached func(b Boundary, operationKey string)
	// Meter counts and times. It may be nil and never changes an outcome.
	Meter Meter
}

// Meter is what this package can tell about its own speed.
type Meter interface {
	// SeatLocked is told how long a transaction waited for its seat rows.
	SeatLocked(took time.Duration)
	// Settled is told of a final payment answer after it was committed. took is
	// the age of the operation, trace the request that started its checkout.
	Settled(kind, effect string, took time.Duration, trace string)
}

// Actor is a synthetic buyer the server resolved from a session token.
type Actor struct {
	RunID, BuyerID string
	RequestID      string // the HTTP request this comes from, only written down
}

// Outcome is the settled answer to a command. It is stored with the change it
// describes, so a retry returns the same answer.
type Outcome struct {
	Status      int        `json:"-"`
	Replayed    bool       `json:"-"`
	CommandID   string     `json:"commandId"`
	Code        string     `json:"code,omitempty"`
	SeatID      string     `json:"seatId,omitempty"`
	SeatVersion int64      `json:"seatVersion"`
	HoldID      string     `json:"holdId,omitempty"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	DecidedAt   time.Time  `json:"decidedAt"`

	CheckoutID      string     `json:"checkoutId,omitempty"`
	PaymentDeadline *time.Time `json:"paymentDeadline,omitempty"`
	AmountMinor     int64      `json:"amountMinor,omitempty"`
	Currency        string     `json:"currency,omitempty"`
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p) // length prefix keeps ("a","bc") and ("ab","c") apart
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Authenticate maps a session token to its buyer in this run.
func (s *Service) Authenticate(ctx context.Context, runID, token string) (Actor, error) {
	a := Actor{RunID: runID}
	err := s.Pool.QueryRow(ctx, `SELECT buyer_id FROM buyers WHERE run_id = $1 AND session_sha256 = $2`,
		runID, digest(token)).Scan(&a.BuyerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrUnknownSession
	}
	return a, err
}

// Session is a synthetic buyer's credential. It is shown once.
type Session struct {
	BuyerID string `json:"buyerId"`
	Alias   string `json:"alias"`
	Name    string `json:"name"`
	Token   string `json:"sessionToken"`
}

// CreateRun makes a fresh, isolated inventory from a frozen manifest.
func (s *Service) CreateRun(ctx context.Context, m manifest.Manifest, revision string) (runID string, sessions []Session, err error) {
	runID = id.New("run")
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO runs (run_id, profile, venue, seed, manifest_sha256, revision, hold_ttl_ms, payment_ttl_ms, price_minor, currency, crew)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, runID, m.ID, m.Venue, m.Seed, m.SHA256, revision,
			m.HoldTTLMs, m.PaymentTTLMs, m.PriceMinor, m.Currency, crewOr(m.Crew)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO seats (run_id, seat_id) SELECT $1, unnest($2::text[])`, runID, m.Seats); err != nil {
			return err
		}
		if err := admission.Create(ctx, tx, runID, m.Queue); err != nil {
			return err
		}
		var rows [][]any
		for _, b := range m.Buyers {
			token := id.Secret()
			sessions = append(sessions, Session{b.BuyerID, b.Alias, b.Name, token})
			rows = append(rows, []any{runID, b.BuyerID, b.Alias, b.Name, digest(token)})
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"buyers"}, []string{"run_id", "buyer_id", "alias", "name", "session_sha256"}, pgx.CopyFromRows(rows))
		return err
	})
	return runID, sessions, err
}

type Seat struct {
	SeatID        string `json:"seatId"`
	State         string `json:"state"`
	Version       int64  `json:"version"`
	HoldID        string `json:"holdId,omitempty"`
	HolderBuyerID string `json:"holderBuyerId,omitempty"`
	// ExpiresAt is the deadline that applies now: the hold's, or the payment's
	// once checkout has started. It can lie briefly in the past: the seat is then as good as free,
	// and the next claim or sweep records that.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	OrderID   string     `json:"orderId,omitempty"`
}

type Run struct {
	RunID          string    `json:"runId"`
	Profile        string    `json:"profile"`
	Venue          string    `json:"venue"`
	Seed           string    `json:"seed"` // 64-bit, so a string on the wire
	ManifestSHA256 string    `json:"manifestSha256"`
	Revision       string    `json:"revision"`
	CreatedAt      time.Time `json:"createdAt"`
	Capacity       int       `json:"capacity"`
	Held           int       `json:"held"`
	PaymentPending int       `json:"paymentPending"`
	Confirmed      int       `json:"confirmed"`
	Buyers         int       `json:"buyers"`
}

func (s *Service) Run(ctx context.Context, runID string) (r Run, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT run_id, profile, venue, seed::text, manifest_sha256, revision, created_at,
		(SELECT count(*) FROM seats WHERE run_id = r.run_id),
		(SELECT count(*) FROM seats WHERE run_id = r.run_id AND state = 'HELD'),
		(SELECT count(*) FROM seats WHERE run_id = r.run_id AND state = 'PAYMENT_PENDING'),
		(SELECT count(*) FROM seats WHERE run_id = r.run_id AND state = 'CONFIRMED'),
		(SELECT count(*) FROM buyers WHERE run_id = r.run_id)
		FROM runs r WHERE run_id = $1`, runID).
		Scan(&r.RunID, &r.Profile, &r.Venue, &r.Seed, &r.ManifestSHA256, &r.Revision, &r.CreatedAt, &r.Capacity, &r.Held, &r.PaymentPending, &r.Confirmed, &r.Buyers)
	return r, missing(err)
}

func (s *Service) Seat(ctx context.Context, runID, seatID string) (v Seat, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT s.seat_id, s.state, s.version, coalesce(r.reservation_id, ''), coalesce(r.buyer_id, ''),
		CASE WHEN s.state <> 'CONFIRMED' THEN coalesce(r.payment_deadline, r.expires_at) END, coalesce(o.order_id, '')
		FROM seats s LEFT JOIN reservations r ON r.run_id = s.run_id AND r.reservation_id = s.active_reservation_id
		LEFT JOIN orders o ON o.run_id = r.run_id AND o.reservation_id = r.reservation_id
		WHERE s.run_id = $1 AND s.seat_id = $2`, runID, seatID).
		Scan(&v.SeatID, &v.State, &v.Version, &v.HoldID, &v.HolderBuyerID, &v.ExpiresAt, &v.OrderID)
	return v, missing(err)
}

type Event struct {
	EventID     string `json:"eventId"`
	Kind        string `json:"kind"`
	SeatVersion int64  `json:"seatVersion"`
	From        string `json:"from"`
	To          string `json:"to"`
	BuyerID     string `json:"buyerId"`
	HoldID      string `json:"holdId"`
	// An event names the command or the payment operation that caused it, or
	// neither when only time passed.
	CommandID    string    `json:"commandId,omitempty"`
	OperationKey string    `json:"operationKey,omitempty"`
	OccurredAt   time.Time `json:"occurredAt"`
}

type Attempt struct {
	CommandID   string     `json:"commandId"`
	Operation   string     `json:"operation"`
	BuyerID     string     `json:"buyerId"`
	Status      int        `json:"status"`
	Code        string     `json:"code,omitempty"`
	HoldID      string     `json:"holdId,omitempty"`
	SeatVersion int64      `json:"seatVersion"`
	ArrivedAt   time.Time  `json:"arrivedAt"`
	DecidedAt   time.Time  `json:"decidedAt"`
	RowWaitUs   int64      `json:"rowWaitUs"`
	BackendPID  int32      `json:"backendPid"`
	RequestID   string     `json:"requestId,omitempty"`  // the request that was decided, not one that repeated it
	Replays     int        `json:"replays"`              // how often the stored answer was given out again
	RepeatedAt  *time.Time `json:"repeatedAt,omitempty"` // the last time that happened
}

// Hold is one buyer's time with the seat, from the claim to how it ended.
type Hold struct {
	HoldID          string     `json:"holdId"`
	BuyerID         string     `json:"buyerId"`
	State           string     `json:"state"`
	CreatedAt       time.Time  `json:"createdAt"`
	ExpiresAt       time.Time  `json:"expiresAt"`                 // checkout has to start before this
	PaymentDeadline *time.Time `json:"paymentDeadline,omitempty"` // and be approved before this
	ClosedAt        *time.Time `json:"closedAt,omitempty"`
	OrderID         string     `json:"orderId,omitempty"`
}

// Payment is one thing asked of the provider for a hold on this seat.
type Payment struct {
	OperationKey    string     `json:"operationKey"` // the same on every delivery
	Kind            string     `json:"kind"`         // authorize, capture or void
	HoldID          string     `json:"holdId"`
	Deliveries      int        `json:"deliveries"` // how often a worker took it up
	Status          string     `json:"status"`     // the provider's last word, empty before there is one
	AuthorizationID string     `json:"authorizationId,omitempty"`
	EffectID        string     `json:"effectId,omitempty"` // the provider's record of a capture or void
	AnsweredAt      *time.Time `json:"answeredAt,omitempty"`
}

// Receipt is an order number that was issued for a seat. The ledger would show
// two if a seat were ever sold twice.
type Receipt struct {
	OrderID  string    `json:"orderId"`
	BuyerID  string    `json:"buyerId"`
	IssuedAt time.Time `json:"issuedAt"`
}

type History struct {
	SeatID    string    `json:"seatId"`
	Receipts  []Receipt `json:"receipts"`
	Events    []Event   `json:"events"`
	Attempts  []Attempt `json:"attempts"`
	Holds     []Hold    `json:"holds"`
	Payments  []Payment `json:"payments"`
	Truncated bool      `json:"truncated"`
}

// HistoryLimit bounds one history page.
const HistoryLimit = 200

// History lists what happened to a seat and every settled request for it.
func (s *Service) History(ctx context.Context, runID, seatID string) (h History, err error) {
	if _, err = s.Seat(ctx, runID, seatID); err != nil {
		return h, err
	}
	h.SeatID = seatID
	rows, err := s.Pool.Query(ctx, `SELECT event_id, kind, seat_version, from_state, to_state, buyer_id, reservation_id, coalesce(command_id, ''), coalesce(operation_key, ''), occurred_at
		FROM domain_events WHERE run_id = $1 AND seat_id = $2 ORDER BY seat_version LIMIT $3`, runID, seatID, HistoryLimit+1)
	if err != nil {
		return h, err
	}
	if h.Events, err = pgx.AppendRows([]Event{}, rows, pgx.RowToStructByPos[Event]); err != nil {
		return h, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT command_id, operation, buyer_id, status, coalesce(response->>'code', ''), coalesce(response->>'holdId', ''),
		(response->>'seatVersion')::bigint, arrived_at, decided_at,
		(extract(epoch FROM decided_at - arrived_at) * 1000000)::bigint, backend_pid, coalesce(request_id, ''),
		(SELECT count(*) FROM command_replays r WHERE r.run_id = c.run_id AND r.command_id = c.command_id),
		(SELECT max(replayed_at) FROM command_replays r WHERE r.run_id = c.run_id AND r.command_id = c.command_id)
		FROM commands c WHERE run_id = $1 AND seat_id = $2 ORDER BY decided_at, command_id LIMIT $3`, runID, seatID, HistoryLimit+1)
	if err != nil {
		return h, err
	}
	if h.Attempts, err = pgx.AppendRows([]Attempt{}, rows, pgx.RowToStructByPos[Attempt]); err != nil {
		return h, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT order_id, buyer_id, issued_at FROM receipt_ledger
		WHERE run_id = $1 AND seat_id = $2 ORDER BY issued_at, order_id LIMIT $3`, runID, seatID, HistoryLimit)
	if err != nil {
		return h, err
	}
	if h.Receipts, err = pgx.AppendRows([]Receipt{}, rows, pgx.RowToStructByPos[Receipt]); err != nil {
		return h, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT h.reservation_id, h.buyer_id, h.state, h.created_at, h.expires_at, h.payment_deadline, h.closed_at, coalesce(o.order_id, '')
		FROM reservations h LEFT JOIN orders o ON o.run_id = h.run_id AND o.reservation_id = h.reservation_id
		WHERE h.run_id = $1 AND h.seat_id = $2 ORDER BY h.created_at, h.reservation_id LIMIT $3`, runID, seatID, HistoryLimit+1)
	if err != nil {
		return h, err
	}
	if h.Holds, err = pgx.AppendRows([]Hold{}, rows, pgx.RowToStructByPos[Hold]); err != nil {
		return h, err
	}
	// A provider may say "pending" first. Its final word is what counts.
	rows, err = s.Pool.Query(ctx, `SELECT j.operation_key, j.kind, k.reservation_id, j.attempts, coalesce(a.status, ''),
		coalesce(a.authorization_id, j.authorization_id, ''), coalesce(a.effect_id, ''), a.received_at
		FROM checkouts k JOIN jobs j ON j.run_id = k.run_id AND j.checkout_id = k.checkout_id
		LEFT JOIN LATERAL (SELECT * FROM payment_answers p WHERE p.run_id = j.run_id AND p.operation_key = j.operation_key
			ORDER BY p.status = 'pending' LIMIT 1) a ON true
		WHERE k.run_id = $1 AND k.seat_id = $2 ORDER BY j.created_at, j.operation_key LIMIT $3`, runID, seatID, HistoryLimit+1)
	if err != nil {
		return h, err
	}
	if h.Payments, err = pgx.AppendRows([]Payment{}, rows, pgx.RowToStructByPos[Payment]); err != nil {
		return h, err
	}
	if len(h.Holds) > HistoryLimit {
		h.Holds, h.Truncated = h.Holds[:HistoryLimit], true
	}
	if len(h.Payments) > HistoryLimit {
		h.Payments, h.Truncated = h.Payments[:HistoryLimit], true
	}
	if len(h.Events) > HistoryLimit {
		h.Events, h.Truncated = h.Events[:HistoryLimit], true
	}
	if len(h.Attempts) > HistoryLimit {
		h.Attempts, h.Truncated = h.Attempts[:HistoryLimit], true
	}
	return h, nil
}

func missing(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
