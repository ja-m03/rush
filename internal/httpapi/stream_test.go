package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/events"
	"rush/internal/httpapi"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
)

// openSale is a run without a line in which holds last longer than any test.
func (s stack) openSale(t *testing.T) (string, []booking.Session, manifest.Manifest) {
	t.Helper()
	m := load(t, "soak")
	m.Queue, m.HoldTTLMs = nil, 60_000
	run, sessions := s.newRun(t, m)
	return run, sessions, m
}

// take claims a seat, and gives it back if asked to. It leaves one or two events.
func (s stack) take(t *testing.T, run string, buyer booking.Session, seat string, giveBack bool) {
	t.Helper()
	ctx, a := context.Background(), booking.Actor{RunID: run, BuyerID: buyer.BuyerID}
	key := fmt.Sprintf("take-%d", time.Now().UnixNano())
	got, err := s.booking.Hold(ctx, a, seat, key)
	if err == nil && got.Status != 201 {
		err = fmt.Errorf("%d %s", got.Status, got.Code)
	}
	if err == nil && giveBack {
		got, err = s.booking.Cancel(ctx, a, got.HoldID, key)
	}
	if err != nil {
		t.Errorf("%s: %v", seat, err)
	}
}

func (s stack) project(t *testing.T, run string) events.Moved {
	t.Helper()
	moved, err := (&events.Projector{Pool: s.options.Pool}).Project(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	return moved
}

// keepProjecting is what the worker does, until the returned function is called.
func (s stack) keepProjecting() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&events.Projector{Pool: s.options.Pool}).Keep(ctx, 5*time.Millisecond, slog.New(slog.DiscardHandler))
	}()
	return func() { cancel(); <-done }
}

func (s stack) shown(t *testing.T, run string) verify.StreamReport {
	t.Helper()
	r, err := verify.Stream(context.Background(), s.Connect(t, store.RoleVerify), run)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// allShown waits until spectators can see everything, and requires that it is right.
func (s stack) allShown(t *testing.T, run string) verify.StreamReport {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if r := s.shown(t, run); r.Verdict == verify.Matches {
			return r
		} else if time.Now().After(deadline) {
			t.Fatalf("%+v", r.Checks)
		}
	}
}

func (s stack) snapshot(t *testing.T, run string) events.Snapshot {
	t.Helper()
	res, err := http.Get(s.Server.URL + "/v1/runs/" + run + "/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v events.Snapshot
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil || res.StatusCode != 200 {
		t.Fatalf("%d %v", res.StatusCode, err)
	}
	return v
}

// spectator applies events the way the contract says: skip what is known, and
// never step over a gap.
type spectator struct {
	run    string
	cursor events.Cursor
	seats  map[string]events.Seat
	ids    []string
	twice  int
	resync string
}

func watching(v events.Snapshot) *spectator {
	p := &spectator{run: v.RunID, cursor: v.Cursor, seats: map[string]events.Seat{}}
	for _, seat := range v.Seats {
		p.seats[seat.SeatID] = seat
	}
	return p
}

func (p *spectator) digest() string {
	all := []events.Seat{}
	for _, seat := range p.seats {
		all = append(all, seat)
	}
	slices.SortFunc(all, func(a, b events.Seat) int { return strings.Compare(a.SeatID, b.SeatID) })
	return events.Digest(all)
}

func (p *spectator) apply(m events.Message) error {
	if m.RunID != p.run || m.Schema != events.Schema {
		return fmt.Errorf("a message for %s in schema %d", m.RunID, m.Schema)
	}
	for _, e := range m.Events {
		if e.Cursor <= p.cursor {
			p.twice++
			continue
		}
		seat := p.seats[e.SeatID]
		if e.Cursor != p.cursor+1 || e.Version != seat.Version+1 || e.From != seat.State {
			return fmt.Errorf("event %d of %s version %d after event %d and %+v", e.Cursor, e.SeatID, e.Version, p.cursor, seat)
		}
		seat = events.Seat{SeatID: e.SeatID, State: e.To, Version: e.Version}
		if e.To != "AVAILABLE" {
			seat.HoldID, seat.Buyer = e.HoldID, e.Buyer
		}
		p.seats[e.SeatID], p.cursor, p.ids = seat, e.Cursor, append(p.ids, e.EventID)
	}
	if m.Type != "hello" && m.Type != "resync" && m.Cursor > p.cursor {
		return fmt.Errorf("a %s says %d, but only %d arrived", m.Type, m.Cursor, p.cursor)
	}
	p.resync = m.Reason
	return nil
}

// follow watches from the spectator's own cursor until enough says so.
func (p *spectator) follow(url string, enough func(events.Message) bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, fmt.Sprintf("%s/v1/runs/%s/stream?after=%d", url, p.run, p.cursor), nil)
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var m events.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		if err := p.apply(m); err != nil {
			return err
		}
		if enough(m) {
			return nil
		}
	}
}

// F22 with the real booking service. The first claim writes its event and then
// has to wait before it can commit, so the second claim's event has the higher
// position and becomes visible first.
func TestF22LowerEventCommitsAfterAHigherOne(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, _ := s.openSale(t)
	blocker, err := s.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// An uncommitted row with the same key. The claim does not see it and runs
	// into it only when it stores its answer, after the event.
	if _, err := blocker.Exec(ctx, `INSERT INTO commands (run_id, buyer_id, operation, idempotency_key, command_id, fingerprint, status, response, seat_id, arrived_at, decided_at, backend_pid)
		VALUES ($1, $2, 'hold', 'the-slow-one', 'cmd_blockblockblock1', repeat('0', 64), 409, '{}', 'C-01', now(), now(), 1)`, run, buyers[0].BuyerID); err != nil {
		t.Fatal(err)
	}
	slow := make(chan reply, 1)
	go func() { slow <- s.hold(t, run, buyers[0].Token, "the-slow-one", "C-01") }()
	observer := s.Connect(t, testdb.Superuser)
	for deadline, waiting := time.Now().Add(5*time.Second), 0; waiting == 0; time.Sleep(5 * time.Millisecond) {
		if err := observer.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1
			AND wait_event_type = 'Lock' AND query LIKE 'INSERT INTO commands%'`, s.app).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the first claim never got as far as its answer")
		}
	}
	if r := s.hold(t, run, buyers[1].Token, "the-fast-one", "C-02"); r.status != 201 {
		t.Fatalf("%+v", r)
	}
	if moved := s.project(t, run); moved.Shown != 1 {
		t.Fatalf("%+v", moved)
	}
	p := watching(s.snapshot(t, run))
	if p.cursor != 1 || p.seats["C-02"].State != "HELD" || p.seats["C-01"].State != "AVAILABLE" {
		t.Fatalf("%d %+v %+v", p.cursor, p.seats["C-01"], p.seats["C-02"])
	}
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-slow; r.status != 201 {
		t.Fatalf("%+v", r)
	}
	var overtaken bool
	if err := s.Connect(t, store.RoleOwner).QueryRow(ctx, `SELECT (SELECT position FROM event_outbox WHERE run_id = $1) < pg_sequence_last_value(pg_get_serial_sequence('event_outbox', 'position')::regclass)`, run).Scan(&overtaken); err != nil || !overtaken {
		t.Fatalf("the late event does not have the lower position: %v %v", overtaken, err)
	}
	if moved := s.project(t, run); moved.Shown != 1 {
		t.Fatalf("the late event: %+v", moved)
	}
	if err := p.follow(s.Server.URL, func(events.Message) bool { return p.cursor == 2 }); err != nil {
		t.Fatal(err)
	}
	if r := s.allShown(t, run); r.Digest != p.digest() || r.Overtaken != 1 {
		t.Errorf("spectator %s, booked %s, overtaken %d", p.digest(), r.Digest, r.Overtaken)
	}
}

// Events that come again, projectors that are stopped at any moment, and two of
// them at once: every event is in the log once and counted once.
func TestRepeatedEventsAreCountedOnce(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, m := s.openSale(t)
	stopFirst, stopSecond := s.keepProjecting(), s.keepProjecting()
	var sale sync.WaitGroup
	for i, seat := range m.Seats {
		sale.Go(func() {
			s.take(t, run, buyers[i], seat, true)
			s.take(t, run, buyers[len(m.Seats)+i], seat, i%2 == 0)
		})
	}
	for range 20 { // one of the two is always being replaced
		stopFirst()
		stopFirst = s.keepProjecting()
	}
	sale.Wait()
	before := s.allShown(t, run)
	stopFirst()
	stopSecond()
	want := int64(len(m.Seats)*2 + len(m.Seats) + len(m.Seats)/2)
	first := s.snapshot(t, run)
	if before.Cursor != want || first.Counts.Claims != int64(2*len(m.Seats)) || first.Counts.Held != len(m.Seats)/2 || first.Digest != before.Digest {
		t.Fatalf("%d events, want %d, %+v", before.Cursor, want, first.Counts)
	}
	if _, err := s.Connect(t, store.RoleOwner).Exec(ctx, `INSERT INTO event_outbox (run_id, event_id) SELECT run_id, event_id FROM domain_events, generate_series(1, 2) WHERE run_id = $1`, run); err != nil {
		t.Fatal(err)
	}
	if moved := s.project(t, run); moved.Shown != 0 || moved.Repeated != int(2*want) {
		t.Errorf("%+v", moved)
	}
	if again := s.snapshot(t, run); again.Cursor != first.Cursor || again.Counts != first.Counts || again.Digest != first.Digest {
		t.Errorf("%+v became %+v", first.Counts, again.Counts)
	}
	s.allShown(t, run)
}

// A change whose predecessor is not there yet waits for it. Other seats go on.
func TestLaterChangeOfASeatWaitsForTheEarlierOne(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, _ := s.openSale(t)
	s.take(t, run, buyers[0], "C-01", true)
	s.take(t, run, buyers[1], "C-02", false)
	owner := s.Connect(t, store.RoleOwner)
	hidden := ""
	if err := owner.QueryRow(ctx, `DELETE FROM event_outbox o USING domain_events e WHERE e.event_id = o.event_id AND e.seat_id = 'C-01' AND e.seat_version = 1 RETURNING e.event_id`).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if moved := s.project(t, run); moved != (events.Moved{Shown: 1, Waiting: 1}) {
		t.Fatalf("%+v", moved)
	}
	if r := s.shown(t, run); r.Verdict != verify.Differs {
		t.Error("the verifier does not notice that something is missing")
	}
	if _, err := owner.Exec(ctx, `INSERT INTO event_outbox (run_id, event_id) VALUES ($1, $2)`, run, hidden); err != nil {
		t.Fatal(err)
	}
	if moved := s.project(t, run); moved != (events.Moved{Shown: 2}) { // the earlier version now has the higher position
		t.Fatalf("%+v", moved)
	}
	s.allShown(t, run)
}

// F16: spectators who come and go in the middle of a sale and continue where
// they were. F19: another sale with the same names does not show up here.
func TestF16SpectatorsResumeWithoutAGap(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, buyers, m := s.openSale(t)
	other, others, _ := s.openSale(t)
	defer s.keepProjecting()()
	var sale sync.WaitGroup
	for i := range m.Seats {
		sale.Go(func() {
			for round := range 4 {
				time.Sleep(time.Duration(i) * time.Millisecond)
				s.take(t, run, buyers[i], m.Seats[i], round < 3)
				s.take(t, other, others[i], m.Seats[i], true)
			}
		})
	}
	want := events.Cursor(len(m.Seats) * 7)
	var viewers sync.WaitGroup
	seen := make([]*spectator, 6)
	for i := range seen {
		viewers.Go(func() {
			p := watching(s.snapshot(t, run))
			seen[i] = p
			for p.cursor < want {
				left := 1 + i*3 // each leaves after another number of messages
				if err := p.follow(s.Server.URL, func(events.Message) bool { left--; return p.cursor >= want || (i > 0 && left == 0) }); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	sale.Wait()
	viewers.Wait()
	r := s.allShown(t, run)
	for i, p := range seen {
		if p.cursor != want || p.digest() != r.Digest {
			t.Errorf("spectator %d ends at %d with %s, booked is %d with %s", i, p.cursor, p.digest(), r.Cursor, r.Digest)
		}
	}
	late := watching(s.snapshot(t, run))
	late.cursor = want + 5
	if err := late.follow(s.Server.URL, func(events.Message) bool { return late.resync != "" }); err != nil || late.resync != events.NotInLog {
		t.Errorf("a cursor from the future: %q %v", late.resync, err)
	}
	s.options.Events.CatchUp = 10
	old := &spectator{run: run, seats: map[string]events.Seat{}}
	if err := old.follow(s.Server.URL, func(events.Message) bool { return old.resync != "" }); err != nil || old.resync != events.TooFar {
		t.Errorf("a cursor from long ago: %q %v", old.resync, err)
	}
}

// smallPipes gives every connection small buffers, so that a spectator who
// stops reading is noticed after kilobytes and not after megabytes.
type smallPipes struct{ net.Listener }

func (l smallPipes) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		c.(*net.TCPConn).SetWriteBuffer(2 << 10)
	}
	return c, err
}

// F17: a spectator who opens the stream and never reads. Their queue stays
// short, they are let go, and neither buyers nor other spectators wait.
func TestF17SpectatorWhoStopsReading(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	hub := s.options.Events
	hub.Queue = 8
	server := httptest.NewUnstartedServer(httpapi.New(s.options))
	server.Listener = smallPipes{server.Listener}
	server.Start()
	defer server.Close()
	run, buyers, m := s.openSale(t)
	defer s.keepProjecting()()

	stuck, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	stuck.(*net.TCPConn).SetReadBuffer(2 << 10)
	fmt.Fprintf(stuck, "GET /v1/runs/%s/stream HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: MDEyMzQ1Njc4OWFiY2RlZg==\r\n\r\n", run, stuck.RemoteAddr())

	want := events.Cursor(0)
	healthy, arrived := watching(s.snapshot(t, run)), make(chan error, 1)
	stop := make(chan struct{})
	go func() {
		arrived <- healthy.follow(server.URL, func(events.Message) bool {
			select {
			case <-stop:
				return healthy.cursor >= want
			default:
				return false
			}
		})
	}()
	stats := func() events.Stats {
		v, err := hub.Stats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	gone := func(v events.Stats) bool { return v.BrokenOff+v.Resyncs[events.TooSlow] > 0 }
	slowest, taken := time.Duration(0), 0
	for deadline := time.Now().Add(25 * time.Second); !gone(stats()); {
		if time.Now().After(deadline) {
			t.Fatalf("still connected after %d events: %+v", want, stats())
		}
		var claims sync.WaitGroup
		var mu sync.Mutex
		for i := range 10 {
			claims.Go(func() {
				began := time.Now()
				s.take(t, run, buyers[i], m.Seats[i], true)
				mu.Lock()
				defer mu.Unlock()
				slowest = max(slowest, time.Since(began))
				taken++
				want += 2
			})
		}
		claims.Wait()
	}
	letGo := stats()
	s.take(t, run, buyers[20], m.Seats[20], true)
	want += 2
	close(stop) // only now is it certain how much there is to see
	if err := <-arrived; err != nil {
		t.Fatalf("the other spectator: %v", err)
	}
	// The other spectator may only be looked at once they have stopped.
	t.Logf("let go after %d claims, %+v, the other spectator ended at %d of %d", taken, letGo, healthy.cursor, want)
	if r := s.allShown(t, run); r.Digest != healthy.digest() || healthy.twice > 0 {
		t.Errorf("the other spectator has %s, booked is %s, %d events twice", healthy.digest(), r.Digest, healthy.twice)
	}
	if v := stats(); v.Overflows != 1 || v.BrokenOff+v.Resyncs[events.TooSlow] != 1 {
		t.Errorf("%+v", v)
	}
	if slowest > 2*time.Second {
		t.Errorf("a claim and its cancellation took %s", slowest)
	}
	t.Logf("let go after %d claims, the slowest took %s with its cancellation", taken, slowest)
}

// The same without a network in between, so that every step is certain: one
// spectator stands still in the middle of a message, one arrives with an old
// cursor, and a third just watches.
func TestQueuesAreShortAndLateArrivalsMissNothing(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, buyers, m := s.openSale(t)
	hub := events.NewHub(s.options.Events.Pool, slog.New(slog.DiscardHandler))
	hub.Queue, hub.Every = 3, time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go hub.Run(ctx)
	// watch follows from a cursor and hands over what it got, message by message.
	watch := func(after, end events.Cursor, pause <-chan struct{}) (*spectator, <-chan events.Message) {
		p, got := &spectator{run: run, cursor: after, seats: map[string]events.Seat{}}, make(chan events.Message, 1000)
		for _, seat := range m.Seats {
			p.seats[seat] = events.Seat{SeatID: seat, State: "AVAILABLE"}
		}
		go hub.Follow(ctx, run, after, end, func(raw []byte) error {
			var v events.Message
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			if v.Type == "events" {
				<-pause
			}
			got <- v
			return nil
		})
		return p, got
	}
	until := func(who string, p *spectator, got <-chan events.Message, enough func() bool) (n int) {
		t.Helper()
		for !enough() {
			select {
			case v := <-got:
				n++
				if err := p.apply(v); err != nil {
					t.Fatalf("%s: %v", who, err)
				}
			case <-ctx.Done():
				t.Fatalf("%s stands at %d", who, p.cursor)
			}
		}
		return n
	}
	free, stuck := make(chan struct{}), make(chan struct{})
	close(free)
	steady, news := watch(0, 0, free)
	slow, held := watch(0, 0, stuck)
	until("steady", steady, news, func() bool { return len(news) == 0 && steady.cursor == 0 })
	time.Sleep(50 * time.Millisecond) // both are in the room
	next := 0
	// The service may put two sales into one message. It cannot if the next
	// sale waits until somebody has been told about the last one.
	sell := func(n int) {
		for range n {
			s.take(t, run, buyers[next], m.Seats[next], false)
			next++
			s.project(t, run)
			until("steady", steady, news, func() bool { return steady.cursor == events.Cursor(next) })
		}
	}
	sell(10)
	// They have everything up to 2, which was the end of the log when the
	// service looked. It is at 10 now.
	late, rest := watch(2, 2, free)
	until("late", late, rest, func() bool { return late.cursor == 10 })
	sell(2)
	until("late", late, rest, func() bool { return late.cursor == 12 })
	close(stuck)
	got := until("slow", slow, held, func() bool { return slow.resync != "" })
	if slow.resync != events.TooSlow || got > 3+hub.Queue || slow.cursor > 1+events.Cursor(hub.Queue) {
		t.Errorf("%d messages up to %d, then %q", got, slow.cursor, slow.resync)
	}
	if v, err := hub.Stats(ctx); err != nil || v.Overflows != 1 || v.Resyncs[events.TooSlow] != 1 {
		t.Errorf("%+v %v", v, err)
	}
}

// Somebody reads the log up to its end and joins a room that is not there yet.
// What the room is told next they partly have, and get only the rest of it.
func TestWhoIsAheadOfTheRoomGetsNothingTwice(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, buyers, m := s.openSale(t)
	hub := events.NewHub(s.options.Events.Pool, slog.New(slog.DiscardHandler)) // it does not run yet
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	watch := func(end events.Cursor) (*spectator, <-chan events.Message) {
		p, got := &spectator{run: run, seats: map[string]events.Seat{}}, make(chan events.Message, 100)
		for _, seat := range m.Seats {
			p.seats[seat] = events.Seat{SeatID: seat, State: "AVAILABLE"}
		}
		go hub.Follow(ctx, run, 0, end, func(raw []byte) error {
			var v events.Message
			err := json.Unmarshal(raw, &v)
			got <- v
			return err
		})
		return p, got
	}
	until := func(who string, p *spectator, got <-chan events.Message, cursor events.Cursor) {
		t.Helper()
		for greeted := false; !greeted || p.cursor < cursor; greeted = true {
			select {
			case v := <-got:
				if err := p.apply(v); err != nil {
					t.Fatalf("%s: %v", who, err)
				}
			case <-ctx.Done():
				t.Fatalf("%s stands at %d", who, p.cursor)
			}
		}
	}
	sell := func(from, to int) {
		for i := from; i < to; i++ {
			s.take(t, run, buyers[i], m.Seats[i], false)
		}
		s.project(t, run)
	}
	first, news := watch(0)
	until("first", first, news, 0)
	time.Sleep(100 * time.Millisecond) // the room is there now and stands at 0
	sell(0, 10)
	ahead, rest := watch(10)
	until("ahead", ahead, rest, 10)
	time.Sleep(100 * time.Millisecond)
	sell(10, 15)
	go hub.Run(ctx)
	until("first", first, news, 15)
	until("ahead", ahead, rest, 15)
	if first.twice > 0 || ahead.twice > 0 || first.digest() != ahead.digest() {
		t.Errorf("twice: %d and %d, seats: %s and %s", first.twice, ahead.twice, first.digest(), ahead.digest())
	}
}

// A connection that has worked since the doors opened knows the tables only as
// they were then, empty. If PostgreSQL kept the plans it made for them, showing
// a few new events would read more and more old ones, and spectators would fall
// further behind the longer a sale takes.
func TestLongSaleCostsNoMoreThanAShortOne(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, m := s.openSale(t)
	admin := s.Connect(t, testdb.Superuser)
	// Fresh statistics would throw the old plans away, sooner or later. Not now.
	if _, err := admin.Exec(ctx, `ALTER TABLE domain_events SET (autovacuum_enabled = off)`); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, s.DB.URL(store.RoleApp), 1, "since the doors opened")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	projector := &events.Projector{Pool: pool}
	rounds := func(n int) {
		var sale sync.WaitGroup
		for i := range 10 {
			sale.Go(func() {
				for range n {
					s.take(t, run, buyers[i], m.Seats[i], true)
				}
			})
		}
		sale.Wait()
	}
	show := func() (shown int) {
		t.Helper()
		for {
			moved, err := projector.Project(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			if shown += moved.Shown; moved.Shown == 0 {
				return shown
			}
		}
	}
	hub := events.NewHub(pool, slog.New(slog.DiscardHandler))
	listen := func(after, end events.Cursor) { // a listener who missed what came in between
		t.Helper()
		sent := 0
		if _, err := hub.Follow(ctx, run, after, end, func([]byte) error {
			if sent++; sent == 2 {
				return io.EOF
			}
			return nil
		}); !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	}
	for i := range 12 { // PostgreSQL looks at a query several times before it keeps a plan
		rounds(1)
		show()
		listen(events.Cursor(20*i), events.Cursor(20*i+20))
	}
	// Has it kept any? The numbers below show what that would cost, but not each
	// time: a session that has missed too much news of others drops its plans.
	var asked, kept int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(min(custom_plans + generic_plans), 0), coalesce(sum(generic_plans), 0)::bigint
		FROM pg_prepared_statements WHERE statement LIKE '%JOIN LATERAL (SELECT * FROM domain_events%' AND statement NOT LIKE '%pg_prepared_statements%'`).Scan(&asked, &kept); err != nil {
		t.Fatal(err)
	}
	if asked < 10 || kept > 0 {
		t.Errorf("queries for events ran at least %d times, %d times with a plan that was kept", asked, kept)
	}
	rounds(120)
	show()
	rounds(5)
	read := func() (n int64) {
		t.Helper()
		if err := admin.QueryRow(ctx, `SELECT seq_tup_read + idx_tup_fetch FROM pg_stat_user_tables WHERE relname = 'domain_events'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	report := func() { // a session reports now and then what it has read, or when it is told to
		t.Helper()
		if _, err := pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`); err != nil {
			t.Fatal(err)
		}
	}
	s.options.Pool.Reset() // the buyers' sessions report when they end
	report()
	before := read()
	for quiet := 0; quiet < 5; quiet++ {
		time.Sleep(200 * time.Millisecond)
		if now := read(); now != before {
			before, quiet = now, 0
		}
	}
	if shown := show(); shown != 100 {
		t.Fatalf("%d events were shown", shown)
	}
	listen(2640, 2740)
	report()
	n := int64(0)
	for deadline := time.Now().Add(10 * time.Second); n < 200 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		n = read() - before
	}
	if n < 200 || n > 1000 {
		t.Errorf("showing 100 events of 2740, and sending them once, read %d", n)
	}
}

// A projector that hangs in the middle of its work holds up spectators only.
func TestStuckProjectorDoesNotHoldUpTheSale(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, m := s.openSale(t)
	s.take(t, run, buyers[0], m.Seats[0], false)
	s.project(t, run)
	s.take(t, run, buyers[1], m.Seats[1], false)
	stuck, err := s.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stuck.Exec(ctx, `SELECT FROM projections WHERE run_id = $1 FOR UPDATE`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := stuck.Exec(ctx, `DELETE FROM event_outbox WHERE run_id = $1`, run); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	for i := 2; i < 12; i++ {
		s.take(t, run, buyers[i], m.Seats[i], true)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("ten claims took %s", took)
	}
	if moved := s.project(t, run); moved != (events.Moved{}) {
		t.Errorf("a second projector worked on the same run: %+v", moved)
	}
	if v, err := s.options.Events.Stats(ctx); err != nil || v.Waiting < 20 || v.OldestWaitingMs < 1 {
		t.Errorf("the backlog is not reported: %+v %v", v, err)
	}
	if err := stuck.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// The other way round it does not wait for buyers either, who hold seats.
	buying, err := s.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer buying.Rollback(ctx)
	if _, err := buying.Exec(ctx, `SELECT FROM seats WHERE run_id = $1 FOR UPDATE`, run); err != nil {
		t.Fatal(err)
	}
	began = time.Now()
	if moved := s.project(t, run); moved.Shown != 21 || time.Since(began) > time.Second {
		t.Errorf("%+v after %s", moved, time.Since(began))
	}
	s.allShown(t, run)
}

func TestStreamRefusals(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, _, _ := s.openSale(t)
	at := "/v1/runs/" + run + "/stream"
	dial := func(path string, header http.Header) (int, string) {
		conn, res, err := websocket.Dial(ctx, s.Server.URL+path, &websocket.DialOptions{HTTPHeader: header})
		if err == nil {
			conn.CloseNow()
			return 101, ""
		}
		var problem struct{ Code string }
		raw, _ := io.ReadAll(res.Body)
		json.Unmarshal(raw, &problem)
		return res.StatusCode, problem.Code
	}
	for name, c := range map[string]struct {
		path   string
		header http.Header
		status int
		code   string
	}{
		"command line":          {at, nil, 101, ""},
		"own page":              {at, http.Header{"Origin": {s.Server.URL}}, 101, ""},
		"another page":          {at, http.Header{"Origin": {"http://example.com"}}, 403, "FORBIDDEN_ORIGIN"},
		"another page's crowd":  {"/local/audience/stream", http.Header{"Origin": {"http://example.com"}}, 403, "FORBIDDEN_ORIGIN"},
		"an unknown run":        {"/v1/runs/run_aaaaaaaaaaaaaaaa/stream", nil, 404, "NOT_FOUND"},
		"a negative cursor":     {at + "?after=-1", nil, 422, "INVALID_CURSOR"},
		"a cursor with letters": {at + "?after=1e3", nil, 422, "INVALID_CURSOR"},
	} {
		if status, code := dial(c.path, c.header); status != c.status || code != c.code {
			t.Errorf("%s: %d %s", name, status, code)
		}
	}
	if r := s.send(t, "GET", at, nil, ""); r.status != 426 || r.str("code") != "UPGRADE_REQUIRED" {
		t.Errorf("without an upgrade: %+v", r)
	}
	if r := s.send(t, "GET", "/v1/runs/run_aaaaaaaaaaaaaaaa/snapshot", nil, ""); r.status != 404 {
		t.Errorf("snapshot of an unknown run: %+v", r)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) { // the ones above are leaving
		if v, _ := s.options.Events.Stats(ctx); v.Watching == 0 {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("%d spectators never left", v.Watching)
		}
	}
	s.options.Events.Limit = 1
	conn, _, err := websocket.Dial(ctx, s.Server.URL+at, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if status, code := dial(at, nil); status != 503 || code != "TOO_MANY_SPECTATORS" {
		t.Errorf("one too many: %d %s", status, code)
	}
	// Whatever a spectator says ends the conversation.
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"seatId":"C-07"}`)); err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, _, err = conn.Read(ctx)
	}
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("talking back: %v", err)
	}
}

// A service that stops says so, instead of leaving spectators with a dead line.
func TestSpectatorsAreToldWhenTheServiceStops(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, _, _ := s.openSale(t)
	life, end := context.WithCancel(context.Background())
	defer end()
	options := s.options
	options.Life = life
	api := httpapi.New(options)
	server := httptest.NewServer(api)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, path := range []string{"/v1/runs/" + run + "/stream", "/local/audience/stream"} {
		conn, _, err := websocket.Dial(ctx, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if _, raw, err := conn.Read(ctx); err != nil || !strings.Contains(string(raw), `"hello"`) && !strings.Contains(string(raw), `"idle"`) {
			t.Fatalf("%s: %s %v", path, raw, err)
		}
		defer func() {
			var closed websocket.CloseError
			_, _, err := conn.Read(ctx)
			if !errors.As(err, &closed) || closed.Code != websocket.StatusServiceRestart {
				t.Errorf("%s: %v", path, err)
			}
		}()
	}
	end()
}

// slowListener hands out connections on which a write returns some time after its
// bytes have left.
type slowListener struct {
	net.Listener
	wait time.Duration
}

type slowConn struct {
	net.Conn
	wait time.Duration
}

func (l slowListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return slowConn{c, l.wait}, nil
}

func (c slowConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	time.Sleep(c.wait)
	return n, err
}

// The service stops while a message to the spectator is still being written.
// The spectator hears why all the same.
func TestStoppingDoesNotCutAMessageShort(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, _, _ := s.openSale(t)
	for _, path := range []string{"/v1/runs/" + run + "/stream", "/local/audience/stream"} {
		life, end := context.WithCancel(context.Background())
		defer end()
		options := s.options
		options.Life = life
		server := httptest.NewUnstartedServer(httpapi.New(options))
		server.Listener = slowListener{server.Listener, 300 * time.Millisecond}
		server.Start()
		defer server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(ctx); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		end() // the write of what was just read has not returned yet
		for err == nil {
			_, _, err = conn.Read(ctx)
		}
		if websocket.CloseStatus(err) != websocket.StatusServiceRestart {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestVerifierNoticesDamagedLogs(t *testing.T) {
	t.Parallel()
	s, ctx := privateStack(t), context.Background()
	run, buyers, m := s.openSale(t)
	for i := range 6 {
		s.take(t, run, buyers[i], m.Seats[i], i%2 == 0)
	}
	s.project(t, run)
	s.allShown(t, run)
	owner, failing := s.Connect(t, store.RoleOwner), func(r verify.StreamReport) (ids []string) {
		for _, c := range r.Checks {
			if !c.OK {
				ids = append(ids, c.ID)
			}
		}
		return ids
	}
	for name, c := range map[string]struct{ check, sql string }{
		"a gap at the end":       {"DENSE", `DELETE FROM stream_events WHERE cursor = (SELECT max(cursor) FROM stream_events)`},
		"an event left out":      {"ONCE", `DELETE FROM stream_events WHERE cursor = 4`},
		"an event still waiting": {"ONCE", `INSERT INTO event_outbox (run_id, event_id) SELECT run_id, event_id FROM domain_events LIMIT 1`},
		"two versions swapped": {"ORDER", `UPDATE stream_events SET cursor = -cursor + 1000 WHERE seat_id = 'C-01';
			UPDATE stream_events SET cursor = CASE seat_version WHEN 1 THEN 2 ELSE 1 END WHERE seat_id = 'C-01'`},
		"playback running backwards":  {"ORDER", `UPDATE stream_events SET elapsed_ms = elapsed_ms + 100000 WHERE cursor = 1`},
		"another owner":               {"SEATS", `UPDATE seat_views SET buyer_alias = 'somebody else' WHERE state <> 'AVAILABLE'`},
		"a free seat shown as sold":   {"SEATS", `UPDATE seat_views SET state = 'CONFIRMED', reservation_id = 'x', buyer_alias = 'x' WHERE seat_id = 'C-01'`},
		"a claim counted twice":       {"COUNTS", `UPDATE projections SET claims = claims + 1`},
		"a hold that is never closed": {"COUNTS", `UPDATE projections SET held = held + 1`},
	} {
		tx, err := owner.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, c.sql); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := verify.Stream(ctx, savepoints{tx}, run)
		if err != nil || r.Verdict != verify.Differs || !slices.Contains(failing(r), c.check) {
			t.Errorf("%s: %s, failing %v, %v", name, r.Verdict, failing(r), err)
		}
		tx.Rollback(ctx)
	}
}

// savepoints lets the verifier look at changes that are never committed.
type savepoints struct{ pgx.Tx }

func (s savepoints) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	return s.Tx.Begin(ctx)
}
