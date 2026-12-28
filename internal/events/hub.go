package events

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Message is everything a spectator is ever sent.
type Message struct {
	Schema int    `json:"schema"`
	Type   string `json:"type"` // hello, events, beat or resync
	RunID  string `json:"runId"`
	// Cursor is the last entry this spectator has been sent, this message
	// included. In a hello it is where the log ends.
	Cursor Cursor    `json:"cursor"`
	SentAt time.Time `json:"sentAt"`
	Reason string    `json:"reason,omitempty"`
	Events []Event   `json:"events,omitempty"`
}

// Reasons to start over from a fresh snapshot.
const (
	TooSlow   = "too_slow"   // messages piled up, this spectator was let go
	TooFar    = "too_far"    // the snapshot is cheaper than all that was missed
	NotInLog  = "not_in_log" // the spectator claims to know more than there is
	pageSize  = 200
	perSample = 1024
)

var ErrFull = errors.New("too many spectators")

// Hub reads each watched run's log once and hands the result to all of its
// spectators. It has database connections of its own and holds none while it
// sends. A spectator who does not keep up fills only their own short queue.
type Hub struct {
	Pool    *pgxpool.Pool
	Log     *slog.Logger
	Every   time.Duration // between looks at the log
	Beat    time.Duration // a sign of life at least this often
	Queue   int           // messages one spectator may be behind
	CatchUp int           // log entries that are sent again after a break
	Limit   int           // spectators at once
	// Sent is told how long a change took to one spectator. It may be nil.
	Sent func(time.Duration)

	mu    sync.Mutex
	rooms map[string]*room
	stats Stats
	lag   []float64
}

type room struct {
	cursor  Cursor // everybody in the room has been handed the log up to here
	viewers map[*viewer]struct{}
}

type viewer struct {
	queue chan delivery
	slow  chan struct{} // closed when the queue was full
}

// delivery is encoded once and shared by all spectators of the run.
type delivery struct {
	raw       []byte
	events    []Event
	cursor    Cursor
	visibleAt time.Time
}

// Stats counts since the process started.
type Stats struct {
	Watching  int            `json:"watching"`
	Limit     int            `json:"limit"`
	Messages  int            `json:"messages"`
	Resyncs   map[string]int `json:"resyncs"`   // by reason
	Overflows int            `json:"overflows"` // queues that were full, never waited for
	BrokenOff int            `json:"brokenOff"` // could not be written to in time
	// Sending is from when an event could be read to when it had been handed to
	// the network, for the last messages.
	Sending Lag `json:"sending"`
	// Waiting events are committed but not in the log yet.
	Waiting         int   `json:"waiting"`
	OldestWaitingMs int64 `json:"oldestWaitingMs"`
}

type Lag struct {
	Count int     `json:"count"`
	P50Ms float64 `json:"p50Ms"`
	P95Ms float64 `json:"p95Ms"`
	MaxMs float64 `json:"maxMs"`
}

func NewHub(pool *pgxpool.Pool, log *slog.Logger) *Hub {
	return &Hub{Pool: pool, Log: log, Every: 25 * time.Millisecond, Beat: 2 * time.Second, Queue: 64, CatchUp: 2000, Limit: 200, rooms: map[string]*room{}}
}

func encode(runID, kind string, cursor Cursor, reason string, events []Event) []byte {
	raw, err := json.Marshal(Message{Schema, kind, runID, cursor, time.Now().UTC(), reason, events})
	if err != nil {
		panic(err)
	}
	return raw
}

// Run looks for news about the watched runs until the context ends.
func (h *Hub) Run(ctx context.Context) {
	tick := time.NewTicker(h.Every)
	defer tick.Stop()
	var said time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := h.look(ctx); err != nil && ctx.Err() == nil && time.Since(said) > 5*time.Second {
			said = time.Now()
			h.Log.Warn("spectators get no news", "error", err.Error())
		}
	}
}

func (h *Hub) look(ctx context.Context) error {
	h.mu.Lock()
	runs := make([]string, 0, len(h.rooms))
	for runID := range h.rooms {
		runs = append(runs, runID)
	}
	h.mu.Unlock()
	if len(runs) == 0 {
		return nil
	}
	rows, err := h.Pool.Query(ctx, `SELECT run_id, cursor FROM projections WHERE run_id = ANY($1)`, runs)
	if err != nil {
		return err
	}
	var runID string
	var end int64
	ends := map[string]Cursor{}
	if _, err := pgx.ForEachRow(rows, []any{&runID, &end}, func() error { ends[runID] = Cursor(end); return nil }); err != nil {
		return err
	}
	for runID, end := range ends {
		h.mu.Lock()
		r := h.rooms[runID]
		from := end
		if r != nil {
			from = r.cursor
		}
		h.mu.Unlock()
		if from >= end {
			continue
		}
		news, err := h.after(ctx, runID, from, pageSize) // the rest follows with the next look
		if err != nil {
			return err
		}
		if len(news) > 0 {
			h.publish(r, runID, news)
		}
	}
	return nil
}

func (h *Hub) publish(r *room, runID string, news []Event) {
	last := news[len(news)-1]
	d := delivery{encode(runID, "events", last.Cursor, "", news), news, last.Cursor, last.VisibleAt}
	h.mu.Lock()
	defer h.mu.Unlock()
	r.cursor = last.Cursor
	for v := range r.viewers {
		select {
		case v.queue <- d:
		default: // never wait for one of them
			h.stats.Overflows++
			close(v.slow)
			h.leave(runID, r, v)
		}
	}
}

// leave needs the lock.
func (h *Hub) leave(runID string, r *room, v *viewer) {
	delete(r.viewers, v)
	if len(r.viewers) == 0 && h.rooms[runID] == r {
		delete(h.rooms, runID)
	}
}

// End is where the log of a run ends now.
func (h *Hub) End(ctx context.Context, runID string) (Cursor, error) {
	var end int64
	err := h.Pool.QueryRow(ctx, `SELECT coalesce(p.cursor, 0) FROM runs r LEFT JOIN projections p USING (run_id) WHERE r.run_id = $1`, runID).Scan(&end)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNoRun
	}
	return Cursor(end), err
}

// Enter counts a spectator in. The returned function counts them out.
func (h *Hub) Enter() (leave func(), err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stats.Watching >= h.Limit {
		return nil, ErrFull
	}
	h.stats.Watching++
	return func() { h.mu.Lock(); h.stats.Watching--; h.mu.Unlock() }, nil
}

// Follow sends one spectator everything after their cursor, then whatever comes,
// until the context ends or sending fails. It returns the reason if the
// spectator has to start over. write must give up by itself after a while.
func (h *Hub) Follow(ctx context.Context, runID string, after, end Cursor, write func([]byte) error) (resync string, err error) {
	send := func(raw []byte) error {
		err := write(raw)
		if errors.Is(err, context.DeadlineExceeded) { // not if they left, or we are stopping
			h.mu.Lock()
			h.stats.BrokenOff++
			h.mu.Unlock()
		}
		return err
	}
	over := func(reason string) (string, error) {
		h.mu.Lock()
		if h.stats.Resyncs == nil {
			h.stats.Resyncs = map[string]int{}
		}
		h.stats.Resyncs[reason]++
		h.mu.Unlock()
		return reason, send(encode(runID, "resync", after, reason, nil))
	}
	deliver := func(d delivery) error {
		if d.cursor <= after {
			return nil
		}
		raw := d.raw
		if d.events[0].Cursor <= after { // they had read on by themselves before they joined
			known := slices.IndexFunc(d.events, func(e Event) bool { return e.Cursor > after })
			raw = encode(runID, "events", d.cursor, "", d.events[known:])
		}
		if err := send(raw); err != nil {
			return err
		}
		after = max(after, d.cursor)
		h.note(time.Since(d.visibleAt))
		return nil
	}
	// catchUp reads the log itself, up to a point the room has passed.
	catchUp := func(to Cursor) error {
		for after < to {
			missed, err := h.after(ctx, runID, after, pageSize)
			if err != nil {
				return err
			}
			if len(missed) == 0 {
				return nil
			}
			last := missed[len(missed)-1]
			if err := send(encode(runID, "events", last.Cursor, "", missed)); err != nil {
				return err
			}
			after = last.Cursor
		}
		return nil
	}
	if after > end {
		return over(NotInLog)
	}
	if int(end-after) > h.CatchUp {
		return over(TooFar)
	}
	if err := send(encode(runID, "hello", end, "", nil)); err != nil {
		return "", err
	}
	if err := catchUp(end); err != nil {
		return "", err
	}
	// Join first and then close the gap to where the room is. The other way
	// round, an event in between would be missed. The room can also be behind
	// them, and then deliver leaves out what they have.
	v := &viewer{queue: make(chan delivery, h.Queue), slow: make(chan struct{})}
	h.mu.Lock()
	r := h.rooms[runID]
	if r == nil {
		r = &room{cursor: after, viewers: map[*viewer]struct{}{}}
		h.rooms[runID] = r
	}
	r.viewers[v] = struct{}{}
	joinedAt := r.cursor
	h.mu.Unlock()
	defer func() { h.mu.Lock(); h.leave(runID, r, v); h.mu.Unlock() }()
	if err := catchUp(joinedAt); err != nil {
		return "", err
	}
	beat := time.NewTicker(h.Beat)
	defer beat.Stop()
	for {
		select {
		case <-v.slow: // before anything that is still queued
			return over(TooSlow)
		default:
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-v.slow:
			return over(TooSlow)
		case d := <-v.queue:
			if err := deliver(d); err != nil {
				return "", err
			}
		case <-beat.C:
			if err := send(encode(runID, "beat", after, "", nil)); err != nil {
				return "", err
			}
		}
	}
}

func (h *Hub) note(lag time.Duration) {
	if h.Sent != nil {
		h.Sent(lag)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ms := float64(lag.Microseconds()) / 1000
	if len(h.lag) < perSample {
		h.lag = append(h.lag, ms)
	} else {
		h.lag[h.stats.Messages%perSample] = ms
	}
	h.stats.Messages++
}

// Counts is the part of Stats that needs neither the database nor much time.
func (h *Hub) Counts() Stats {
	if h == nil {
		return Stats{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.stats
	s.Resyncs = map[string]int{}
	for reason, n := range h.stats.Resyncs {
		s.Resyncs[reason] = n
	}
	return s
}

// Stats reports on the spectators and on what they have not been shown yet.
func (h *Hub) Stats(ctx context.Context) (Stats, error) {
	s := h.Counts()
	h.mu.Lock()
	lag := slices.Clone(h.lag)
	h.mu.Unlock()
	s.Limit = h.Limit
	if s.Sending.Count = len(lag); len(lag) > 0 {
		slices.Sort(lag)
		at := func(q float64) float64 { return lag[min(int(q*float64(len(lag))), len(lag)-1)] }
		s.Sending.P50Ms, s.Sending.P95Ms, s.Sending.MaxMs = at(0.5), at(0.95), lag[len(lag)-1]
	}
	err := h.Pool.QueryRow(ctx, `SELECT count(*), coalesce(extract(epoch FROM clock_timestamp() - min(queued_at)) * 1000, 0)::bigint FROM event_outbox`).
		Scan(&s.Waiting, &s.OldestWaitingMs)
	return s, err
}
