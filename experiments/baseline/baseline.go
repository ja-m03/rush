// Package baseline is a deliberately broken booking path. It checks a seat,
// waits, then writes without checking again. It runs against its own database
// with its own credentials. The booking service must never import it.
package baseline

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"rush/internal/build"
	"rush/internal/id"
	"rush/internal/manifest"
	"rush/internal/mono"
	"rush/internal/store"
	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var Migrations embed.FS

const Database = "rush_baseline"

// Setup provisions the separate database. Safe to repeat.
func Setup(ctx context.Context, admin *pgx.Conn, password string) error {
	if err := store.EnsureRole(ctx, admin, store.RoleBaseline, password); err != nil {
		return err
	}
	return store.EnsureDatabase(ctx, admin, Database, store.RoleBaseline, store.RoleVerify)
}

// barrier releases everybody once the expected number has arrived.
type barrier struct {
	mu      sync.Mutex
	waiting int
	open    chan struct{}
}

func newBarrier(n int) *barrier { return &barrier{waiting: n, open: make(chan struct{})} }

func (b *barrier) wait(ctx context.Context) error {
	b.mu.Lock()
	if b.waiting--; b.waiting == 0 {
		close(b.open)
	}
	b.mu.Unlock()
	select {
	case <-b.open:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("barrier: %w", ctx.Err())
	}
}

type client struct {
	conn  *pgx.Conn
	pid   int32
	buyer manifest.Buyer
	reply trace.Reply
	read  string
	readU int64
	steps []trace.Step
}

// Rig holds one database session per buyer, plus one for bookkeeping. Races
// reuse the sessions, so connecting is never part of what is measured.
type Rig struct {
	manifest manifest.Manifest
	desk     *pgx.Conn
	sessions []*pgx.Conn
}

func Open(ctx context.Context, url string, m manifest.Manifest) (*Rig, error) {
	rig := &Rig{manifest: m}
	for range len(m.Buyers) + 1 {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			rig.Close()
			return nil, err
		}
		if rig.desk == nil {
			rig.desk = conn
		} else {
			rig.sessions = append(rig.sessions, conn)
		}
	}
	return rig, nil
}

func (r *Rig) Close() {
	for _, conn := range append(r.sessions, r.desk) {
		if conn != nil {
			conn.Close(context.Background())
		}
	}
}

// Race sends every buyer after the same seat in a fresh run. With force set,
// nobody may write until everybody has read.
func (r *Rig) Race(ctx context.Context, force bool) (trace.Trace, error) {
	m := r.manifest
	ctx, cancel := context.WithTimeout(ctx, m.MaxRun())
	defer cancel()
	seat := m.Seats[0]
	t := trace.Trace{
		Schema: 1, Kind: "rush.duel", Source: trace.Measured,
		Strategy: trace.StrategyBaseline, Stage: trace.StageReceipt,
		RunID: id.New("run"), SeatID: seat, Event: m.Event, Venue: m.Venue,
		RecordedAt: time.Now().UTC(), Revision: build.Revision,
		Manifest: trace.ManifestRef{ID: m.ID, SHA256: m.SHA256, Seed: m.Seed},
		Timing:   trace.Timing{Forced: force, Description: "Both buyers start together. Nothing coordinates them afterwards."},
		Issued:   []trace.Issue{},
	}
	if force {
		t.Timing.Description = "A barrier held both buyers after their read, so neither could write until both had seen the seat available."
	}
	if _, err := r.desk.Exec(ctx, `INSERT INTO seats (run_id, seat_id, state) VALUES ($1, $2, 'AVAILABLE')`, t.RunID, seat); err != nil {
		return t, err
	}
	clients := make([]*client, len(m.Buyers))
	for i, b := range m.Buyers {
		conn := r.sessions[i]
		clients[i] = &client{conn: conn, pid: int32(conn.PgConn().PID()), buyer: b}
		t.Buyers = append(t.Buyers, trace.Buyer{BuyerID: b.BuyerID, Alias: b.Alias, Name: b.Name})
	}

	var gate *barrier
	if force {
		gate = newBarrier(len(clients))
	}
	start := newBarrier(len(clients))
	origin := mono.Now()
	since := func() int64 { return (mono.Now() - origin).Microseconds() }
	errs := make([]error, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Go(func() {
			if errs[i] = start.wait(ctx); errs[i] == nil {
				errs[i] = c.book(ctx, t.RunID, seat, gate, since)
			}
			if errs[i] != nil {
				cancel() // release a rival that is waiting for us
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return t, err
	}

	for _, c := range clients {
		t.Steps = append(t.Steps, c.steps...)
		t.Replies = append(t.Replies, c.reply)
		_, err := r.desk.Exec(ctx, `INSERT INTO buyer_replies
			(run_id, buyer_id, status, order_id, read_state, backend_pid, sent_us, read_us, replied_us)
			VALUES ($1, $2, $3, nullif($4, ''), $5, $6, $7, $8, $9)`,
			t.RunID, c.buyer.BuyerID, c.reply.Status, c.reply.Ref, c.read, c.pid, c.reply.SentUs, c.readU, c.reply.ReceivedUs)
		if err != nil {
			return t, err
		}
	}
	if err := collect(ctx, r.desk, &t); err != nil {
		return t, err
	}
	t.Steps = append(t.Steps, trace.Step{AtUs: since(), Clock: "client", Kind: "seat.final",
		SeatState: t.Final.SeatState, SeatVersion: t.Final.SeatVersion, Ref: t.Final.Ref})
	t.Order()
	return t, nil
}

// book is the bug: the decision rests on a read that is stale by the time of
// the write, and the write does not check.
func (c *client) book(ctx context.Context, run, seat string, gate *barrier, since func() int64) error {
	step := func(kind string, s trace.Step) int64 {
		s.Kind, s.BuyerID, s.Clock, s.AtUs = kind, c.buyer.BuyerID, "client", since()
		c.steps = append(c.steps, s)
		return s.AtUs
	}
	c.reply = trace.Reply{BuyerID: c.buyer.BuyerID, BackendPID: c.pid}
	c.reply.SentUs = step("read.sent", trace.Step{})
	var version int64
	if err := c.conn.QueryRow(ctx, `SELECT state, version FROM seats WHERE run_id = $1 AND seat_id = $2`, run, seat).Scan(&c.read, &version); err != nil {
		return err
	}
	c.readU = step("read.returned", trace.Step{SeatState: c.read, SeatVersion: version})
	if gate != nil {
		if err := gate.wait(ctx); err != nil {
			return err
		}
		step("barrier.released", trace.Step{})
	}
	if c.read != "AVAILABLE" {
		c.reply.Status, c.reply.Code = trace.Unavailable, "SEAT_UNAVAILABLE"
		c.reply.ReceivedUs = step("reply.received", trace.Step{Outcome: c.reply.Status})
		return nil
	}
	order := id.New("ord")
	step("write.sent", trace.Step{Ref: order})
	err := pgx.BeginFunc(ctx, c.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO receipt_ledger (run_id, order_id, seat_id, buyer_id) VALUES ($1, $2, $3, $4)`,
			run, order, seat, c.buyer.BuyerID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE seats SET state = 'CONFIRMED', holder_buyer_id = $3, order_id = $4, version = version + 1
			WHERE run_id = $1 AND seat_id = $2`, run, seat, c.buyer.BuyerID, order)
		return err
	})
	if err != nil {
		return err
	}
	c.reply.Status, c.reply.Ref = trace.Confirmed, order
	c.reply.ReceivedUs = step("reply.received", trace.Step{Outcome: c.reply.Status, Ref: order})
	return nil
}

func collect(ctx context.Context, conn *pgx.Conn, t *trace.Trace) error {
	rows, err := conn.Query(ctx, `SELECT order_id, buyer_id, seat_id, issued_at FROM receipt_ledger WHERE run_id = $1 ORDER BY issued_at, order_id`, t.RunID)
	if err != nil {
		return err
	}
	if t.Issued, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (i trace.Issue, err error) {
		err = row.Scan(&i.Ref, &i.BuyerID, &i.SeatID, &i.IssuedAt)
		i.IssuedAt = i.IssuedAt.UTC()
		return i, err
	}); err != nil {
		return err
	}
	f := &t.Final
	err = conn.QueryRow(ctx, `SELECT state, coalesce(holder_buyer_id, ''), coalesce(order_id, ''), version,
		(SELECT count(*) FROM seats WHERE run_id = $1 AND state = 'CONFIRMED'), (SELECT count(*) FROM seats WHERE run_id = $1)
		FROM seats WHERE run_id = $1 AND seat_id = $2`, t.RunID, t.SeatID).
		Scan(&f.SeatState, &f.HolderBuyerID, &f.Ref, &f.SeatVersion, &f.OccupiedSeats, &f.Capacity)
	if err != nil {
		return err
	}
	var version string
	if err := conn.QueryRow(ctx, `SHOW server_version`).Scan(&version); err != nil {
		return err
	}
	t.Environment = trace.Environment{OS: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(),
		Go: runtime.Version(), PostgreSQL: version, Topology: "clients and database on one machine"}
	return nil
}
