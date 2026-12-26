package events

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Schema is the version of every message and snapshot, see
// contracts/stream.schema.json.
const Schema = 1

var ErrNoRun = errors.New("no such run")

// Cursor is a position in a run's log. It is 64 bits wide, so a string on the
// wire.
type Cursor int64

func (c Cursor) MarshalText() ([]byte, error) { return strconv.AppendInt(nil, int64(c), 10), nil }

func (c *Cursor) UnmarshalText(raw []byte) error {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	*c = Cursor(n)
	return err
}

// Event is one change of one seat as spectators get it.
type Event struct {
	Cursor  Cursor `json:"cursor"`
	EventID string `json:"eventId"`
	Kind    string `json:"kind"`
	SeatID  string `json:"seatId"`
	Buyer   string `json:"buyer"` // the synthetic alias, never the session
	From    string `json:"from"`
	To      string `json:"to"`
	Version int64  `json:"version"`
	HoldID  string `json:"holdId"`
	CauseID string `json:"causeId,omitempty"` // a command or a payment operation, nothing when only time passed
	// ElapsedMs is for playback and never runs backwards. The two times below
	// are the measured ones: when the booking was decided, and when spectators
	// could first read about it. Both are the database's clock.
	ElapsedMs int64     `json:"elapsedMs"`
	DecidedAt time.Time `json:"decidedAt"`
	VisibleAt time.Time `json:"visibleAt"`
}

type Seat struct {
	SeatID  string `json:"seatId"`
	State   string `json:"state"`
	Version int64  `json:"version"`
	HoldID  string `json:"holdId,omitempty"`
	Buyer   string `json:"buyer,omitempty"`
}

// Counts are kept event by event, not recounted from the seats, so a reader can
// compare the two.
type Counts struct {
	Available int   `json:"available"`
	Held      int   `json:"held"`
	Paying    int   `json:"paying"`
	Sold      int   `json:"sold"`
	Claims    int64 `json:"claims"` // how often a seat was taken, ever
}

// Snapshot is every seat exactly as of its cursor.
type Snapshot struct {
	Schema    int       `json:"schema"`
	RunID     string    `json:"runId"`
	Cursor    Cursor    `json:"cursor"`
	StartedAt time.Time `json:"startedAt"` // elapsedMs counts from here
	ElapsedMs int64     `json:"elapsedMs"`
	Counts    Counts    `json:"counts"`
	Digest    string    `json:"digest"`
	Seats     []Seat    `json:"seats"`
}

// Digest is one line per seat, in seat order, hashed. The page and the verifier
// each have their own version of these lines.
func Digest(seats []Seat) string {
	h := sha256.New()
	for _, s := range seats {
		fmt.Fprintf(h, "%s %s %d %s %s\n", s.SeatID, s.State, s.Version, dash(s.HoldID), dash(s.Buyer))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ReadSnapshot reads the view and its cursor in a single statement, so both are
// from the same moment.
func ReadSnapshot(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, runID string) (Snapshot, error) {
	s := Snapshot{Schema: Schema, RunID: runID}
	var seats []byte
	err := db.QueryRow(ctx, `SELECT coalesce(p.cursor, 0), r.created_at, coalesce(p.elapsed_ms, 0), coalesce(p.held, 0), coalesce(p.paying, 0), coalesce(p.sold, 0), coalesce(p.claims, 0),
		(SELECT json_agg(json_build_object('seatId', s.seat_id, 'state', coalesce(v.state, 'AVAILABLE'), 'version', coalesce(v.version, 0),
			'holdId', coalesce(v.reservation_id, ''), 'buyer', coalesce(v.buyer_alias, '')) ORDER BY s.seat_id COLLATE "C")
			FROM seats s LEFT JOIN seat_views v USING (run_id, seat_id) WHERE s.run_id = r.run_id)
		FROM runs r LEFT JOIN projections p USING (run_id) WHERE r.run_id = $1`, runID).
		Scan(&s.Cursor, &s.StartedAt, &s.ElapsedMs, &s.Counts.Held, &s.Counts.Paying, &s.Counts.Sold, &s.Counts.Claims, &seats)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNoRun
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(seats, &s.Seats); err != nil {
		return s, err
	}
	s.Counts.Available = len(s.Seats) - s.Counts.Held - s.Counts.Paying - s.Counts.Sold
	s.Digest = Digest(s.Seats)
	return s, nil
}

// after reads the next entries of a run's log, each event by its key, as in
// Project.
func (h *Hub) after(ctx context.Context, runID string, cursor Cursor, limit int) ([]Event, error) {
	rows, err := h.Pool.Query(ctx, `SELECT l.cursor, e.event_id, e.kind, e.seat_id, b.alias, e.from_state, e.to_state, e.seat_version, e.reservation_id,
			coalesce(e.command_id, e.operation_key, ''), l.elapsed_ms, e.occurred_at, l.visible_at
		FROM (SELECT * FROM stream_events WHERE run_id = $1 AND cursor > $2 ORDER BY cursor LIMIT $3) l
		JOIN LATERAL (SELECT * FROM domain_events WHERE run_id = l.run_id AND event_id = l.event_id OFFSET 0) e ON true
		JOIN LATERAL (SELECT alias FROM buyers WHERE run_id = l.run_id AND buyer_id = e.buyer_id OFFSET 0) b ON true
		ORDER BY l.cursor`, runID, int64(cursor), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e Event, err error) {
		var at int64
		err = row.Scan(&at, &e.EventID, &e.Kind, &e.SeatID, &e.Buyer, &e.From, &e.To, &e.Version, &e.HoldID, &e.CauseID, &e.ElapsedMs, &e.DecidedAt, &e.VisibleAt)
		e.Cursor, e.DecidedAt, e.VisibleAt = Cursor(at), e.DecidedAt.UTC(), e.VisibleAt.UTC()
		return e, err
	})
}
