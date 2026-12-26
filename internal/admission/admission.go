// Package admission is the waiting room in front of the seats. It decides who
// may shop and when. It never decides who gets a seat.
//
// Locks are taken in this order: the buyer, the run's queue row, ticket rows in
// ticket order. A claim skips the queue row: it shares its own ticket and then
// waits for the seat. Nothing here waits for a seat, so this cannot form a circle.
package admission

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"rush/internal/manifest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// States of a ticket. OPEN is the answer for a run without a waiting room.
const (
	Open     = "OPEN"
	Waiting  = "WAITING"
	Admitted = "ADMITTED"
	Left     = "LEFT"
	Lapsed   = "LAPSED"
	Served   = "SERVED"
	SoldOut  = "SOLD_OUT"
)

var (
	ErrFull          = errors.New("the line is full")
	ErrSoldOut       = errors.New("every seat is sold")
	ErrAlreadyBooked = errors.New("this buyer already has an order")
	ErrNoTicket      = errors.New("this buyer has no ticket")
)

type Service struct {
	Pool *pgxpool.Pool
	// Line answers "how many are ahead" from a cache. It may be nil, and it may
	// fail at any time. PostgreSQL then answers.
	Line *Line
	// OnMove is told what a pass over a line changed. It may be nil.
	OnMove func(Moved)
}

// Ticket is one buyer's place, as it stands now.
type Ticket struct {
	State  string `json:"state"`
	Number int64  `json:"ticket,omitempty"`
	// Ahead counts the people in front who are still waiting. From the cache it
	// can be slightly old, and is then too high, never too low.
	Ahead          *int64     `json:"ahead,omitempty"`
	AheadFrom      string     `json:"aheadFrom,omitempty"` // "cache" or "database"
	EnqueuedAt     *time.Time `json:"enqueuedAt,omitempty"`
	GrantedAt      *time.Time `json:"grantedAt,omitempty"`
	GrantExpiresAt *time.Time `json:"grantExpiresAt,omitempty"`
	ClosedAt       *time.Time `json:"closedAt,omitempty"`
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// LockBuyer makes everything one buyer does in a run happen one after another.
// Claims and queue commands share it. It ends with the transaction.
func LockBuyer(ctx context.Context, tx pgx.Tx, runID, buyerID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, digest(runID, buyerID))
	return err
}

// Create gives a new run its waiting room. Without a policy the run stays open.
func Create(ctx context.Context, tx pgx.Tx, runID string, q *manifest.Queue) error {
	if q == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO queues (run_id, slots, waiting_limit, grant_ttl_ms, admit_per_second) VALUES ($1, $2, $3, $4, $5)`,
		runID, q.Slots, q.WaitingLimit, q.GrantTTLMs, q.AdmitPerSecond)
	return err
}

func inTx(ctx context.Context, pool *pgxpool.Pool, do func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, do)
}

func clock(ctx context.Context, tx pgx.Tx) (t time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&t)
	return t.UTC(), err
}

// Join puts a buyer at the end of the line, once. The same key always leads to
// the same ticket, whatever became of it, and so does any key while that ticket
// is alive. Coming back after leaving or lapsing takes a new key and gives a new
// ticket at the end.
func (s *Service) Join(ctx context.Context, runID, buyerID, key string) (t Ticket, created bool, err error) {
	number := int64(0)
	err = inTx(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := LockBuyer(ctx, tx, runID, buyerID); err != nil {
			return err
		}
		var ended, full, ordered bool
		err := tx.QueryRow(ctx, `SELECT closed_at IS NOT NULL, waiting >= waiting_limit,
			EXISTS (SELECT FROM orders o WHERE o.run_id = q.run_id AND o.buyer_id = $2),
			coalesce((SELECT ticket FROM queue_entries e WHERE e.run_id = q.run_id AND e.buyer_id = $2
				AND (e.join_key = $3 OR e.state IN ('WAITING', 'ADMITTED')) ORDER BY e.join_key = $3 DESC LIMIT 1), 0)
			FROM queues q WHERE run_id = $1`, runID, buyerID, key).Scan(&ended, &full, &ordered, &number)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			t.State = Open
			return nil
		case err != nil:
			return err
		case number != 0:
			return nil
		case ordered:
			return ErrAlreadyBooked
		case ended:
			return ErrSoldOut
		case full: // most of an overload ends here, without waiting for the line
			return ErrFull
		}
		// Everybody who waits is in front of the newest ticket, so the row that
		// gives out the number also knows how many that are. Counting them, one
		// by one and for every newcomer, used to be the slowest part of joining.
		var ahead int64
		err = tx.QueryRow(ctx, `UPDATE queues SET last_ticket = last_ticket + 1, waiting = waiting + 1, revision = revision + 1
			WHERE run_id = $1 AND closed_at IS NULL AND waiting < waiting_limit RETURNING last_ticket, waiting - 1`, runID).Scan(&number, &ahead)
		if errors.Is(err, pgx.ErrNoRows) { // filled up or sold out since the look above
			if err := tx.QueryRow(ctx, `SELECT closed_at IS NOT NULL FROM queues WHERE run_id = $1`, runID).Scan(&ended); err != nil {
				return err
			}
			if ended {
				return ErrSoldOut
			}
			return ErrFull
		}
		if err != nil {
			return err
		}
		created = true
		t = Ticket{State: Waiting, Number: number, Ahead: &ahead, AheadFrom: "database"}
		return tx.QueryRow(ctx, `INSERT INTO queue_entries (run_id, ticket, buyer_id, join_key, enqueued_at, revision)
			SELECT run_id, $2, $3, $4, clock_timestamp(), revision FROM queues WHERE run_id = $1 RETURNING enqueued_at`, runID, number, buyerID, key).Scan(&t.EnqueuedAt)
	})
	if err != nil {
		return Ticket{}, false, err
	}
	if created || t.State == Open {
		return t, created, nil
	}
	t, err = s.ticket(ctx, runID, buyerID, number)
	return t, created, err
}

// Leave gives a place up, whether waiting or shopping. A seat the buyer already
// holds is not touched. Leaving twice is the same as leaving once.
func (s *Service) Leave(ctx context.Context, runID, buyerID string) (t Ticket, err error) {
	number := int64(0)
	err = inTx(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := LockBuyer(ctx, tx, runID, buyerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT FROM queues WHERE run_id = $1 FOR UPDATE`, runID); err != nil {
			return err
		}
		var state string
		err := tx.QueryRow(ctx, `SELECT ticket, state FROM queue_entries WHERE run_id = $1 AND buyer_id = $2
			ORDER BY ticket DESC LIMIT 1 FOR UPDATE`, runID, buyerID).Scan(&number, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoTicket
		}
		if err != nil || (state != Waiting && state != Admitted) {
			return err
		}
		return end(ctx, tx, runID, []ending{{number, state, Left}})
	})
	if err != nil {
		return t, err
	}
	return s.ticket(ctx, runID, buyerID, number)
}

type ending struct {
	Ticket   int64
	From, To string
}

// end closes tickets whose rows are locked, together with the queue row.
func end(ctx context.Context, tx pgx.Tx, runID string, endings []ending) error {
	if len(endings) == 0 {
		return nil
	}
	var tickets []int64
	var states []string
	waiting, admitted := 0, 0
	for _, e := range endings {
		tickets, states = append(tickets, e.Ticket), append(states, e.To)
		if e.From == Waiting {
			waiting++
		} else {
			admitted++
		}
	}
	tag, err := tx.Exec(ctx, `WITH q AS (UPDATE queues SET waiting = waiting - $2, admitted = admitted - $3, revision = revision + 1
			WHERE run_id = $1 RETURNING revision)
		UPDATE queue_entries e SET state = x.state, closed_at = clock_timestamp(), revision = q.revision
		FROM q, unnest($4::bigint[], $5::text[]) AS x(ticket, state) WHERE e.run_id = $1 AND e.ticket = x.ticket`,
		runID, waiting, admitted, tickets, states)
	if err == nil && tag.RowsAffected() != int64(len(endings)) {
		return fmt.Errorf("%d of %d tickets changed", tag.RowsAffected(), len(endings))
	}
	return err
}

// Status reports a buyer's newest ticket.
func (s *Service) Status(ctx context.Context, runID, buyerID string) (Ticket, error) {
	return s.ticket(ctx, runID, buyerID, 0)
}

func (s *Service) ticket(ctx context.Context, runID, buyerID string, number int64) (t Ticket, err error) {
	// A grant that has run out counts as over at once, even if nobody has
	// closed the ticket yet.
	err = s.Pool.QueryRow(ctx, `SELECT e.ticket, CASE WHEN e.state = 'ADMITTED' AND g.expires_at <= clock_timestamp() THEN 'LAPSED' ELSE e.state END,
		e.enqueued_at, g.issued_at, g.expires_at, e.closed_at
		FROM queue_entries e LEFT JOIN admission_grants g USING (run_id, ticket)
		WHERE e.run_id = $1 AND e.buyer_id = $2 AND ($3 = 0 OR e.ticket = $3) ORDER BY e.ticket DESC LIMIT 1`, runID, buyerID, number).
		Scan(&t.Number, &t.State, &t.EnqueuedAt, &t.GrantedAt, &t.GrantExpiresAt, &t.ClosedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var queued bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM queues WHERE run_id = $1)`, runID).Scan(&queued); err != nil {
			return t, err
		}
		if !queued {
			return Ticket{State: Open}, nil
		}
		return t, ErrNoTicket
	}
	if err != nil || t.State != Waiting {
		return t, err
	}
	ahead, ok := s.Line.Ahead(ctx, runID, t.Number)
	t.AheadFrom = "cache"
	if !ok {
		t.AheadFrom = "database"
		if ahead, err = s.count(ctx, runID, t.Number); err != nil {
			return t, err
		}
	}
	t.Ahead = &ahead
	return t, nil
}

func (s *Service) count(ctx context.Context, runID string, ticket int64) (ahead int64, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM queue_entries WHERE run_id = $1 AND state = 'WAITING' AND ticket < $2`, runID, ticket).Scan(&ahead)
	return ahead, err
}

// Pass is what a claim needs to know about its buyer.
type Pass struct {
	Needed    bool // the run has a waiting room
	Ticket    int64
	State     string // empty without a ticket
	ExpiresAt time.Time
}

// Good is the whole rule. At the exact deadline the grant is over.
func (p Pass) Good(at time.Time) bool {
	return !p.Needed || (p.State == Admitted && at.Before(p.ExpiresAt))
}

// Check reads the buyer's newest ticket inside a claim and keeps it from
// changing until the claim ends. If the ticket is being called up right now,
// this waits for that, so a refusal is true when it is given.
func Check(ctx context.Context, tx pgx.Tx, runID, buyerID string) (p Pass, err error) {
	if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM queues WHERE run_id = $1)`, runID).Scan(&p.Needed); err != nil || !p.Needed {
		return p, err
	}
	err = tx.QueryRow(ctx, `SELECT ticket, state FROM queue_entries WHERE run_id = $1 AND buyer_id = $2
		ORDER BY ticket DESC LIMIT 1 FOR SHARE`, runID, buyerID).Scan(&p.Ticket, &p.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil || p.State == Waiting {
		return p, err
	}
	err = tx.QueryRow(ctx, `SELECT expires_at FROM admission_grants WHERE run_id = $1 AND ticket = $2`, runID, p.Ticket).Scan(&p.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) { // left the line before being called
		return p, nil
	}
	return p, err
}

// Entry is one ticket as anybody may see it.
type Entry struct {
	Ticket     int64      `json:"ticket"`
	BuyerID    string     `json:"buyerId"`
	State      string     `json:"state"`
	EnqueuedAt time.Time  `json:"enqueuedAt"`
	GrantedAt  *time.Time `json:"grantedAt,omitempty"`
	ExpiresAt  *time.Time `json:"grantExpiresAt,omitempty"`
	ClosedAt   *time.Time `json:"closedAt,omitempty"`
}

// Room is the state of a run's waiting room and its first tickets.
type Room struct {
	Slots          int        `json:"slots"`
	WaitingLimit   int        `json:"waitingLimit"`
	GrantTTLMs     int        `json:"grantTtlMs"`
	AdmitPerSecond int        `json:"admitPerSecond"`
	Waiting        int        `json:"waiting"`
	Admitted       int        `json:"admitted"`
	LastTicket     int64      `json:"lastTicket"`
	SoldOutAt      *time.Time `json:"soldOutAt,omitempty"`
	Tickets        []Entry    `json:"tickets"`
	Truncated      bool       `json:"truncated"`
}

// RoomLimit bounds one page of tickets.
const RoomLimit = 200

// Room lists tickets after a given one, in order.
func (s *Service) Room(ctx context.Context, runID string, after int64) (r Room, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT slots, waiting_limit, grant_ttl_ms, admit_per_second, waiting, admitted, last_ticket, closed_at FROM queues WHERE run_id = $1`, runID).
		Scan(&r.Slots, &r.WaitingLimit, &r.GrantTTLMs, &r.AdmitPerSecond, &r.Waiting, &r.Admitted, &r.LastTicket, &r.SoldOutAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNoTicket
	}
	if err != nil {
		return r, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT e.ticket, e.buyer_id, e.state, e.enqueued_at, g.issued_at, g.expires_at, e.closed_at
		FROM queue_entries e LEFT JOIN admission_grants g USING (run_id, ticket)
		WHERE e.run_id = $1 AND e.ticket > $2 ORDER BY e.ticket LIMIT $3`, runID, after, RoomLimit+1)
	if err != nil {
		return r, err
	}
	if r.Tickets, err = pgx.AppendRows([]Entry{}, rows, pgx.RowToStructByPos[Entry]); err != nil {
		return r, err
	}
	if len(r.Tickets) > RoomLimit {
		r.Tickets, r.Truncated = r.Tickets[:RoomLimit], true
	}
	return r, nil
}
