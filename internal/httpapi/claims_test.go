package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/db"
	"rush/internal/admission"
	"rush/internal/booking"
	"rush/internal/events"
	"rush/internal/httpapi"
	"rush/internal/manifest"
	"rush/internal/provider"
	"rush/internal/pulse"
	"rush/internal/race"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/trace"
	"rush/internal/verify"
)

const (
	poolSize  = 16
	atTheDoor = 64 // smaller than in the service, which the P08 gate tests at full size
)

func TestMain(m *testing.M) { testdb.Main(m) }

type stack struct {
	testdb.DB
	app string // names this test's own database sessions
	*httptest.Server
	booking  *booking.Service
	payments testdb.DB // the provider's database
	lines    *admission.Service
	options  httpapi.Options
}

// newStack is an API on databases it shares with the other tests here. One
// worker and one provider serve them all.
func newStack(t *testing.T) stack {
	t.Helper()
	s := stackOn(t, testdb.Shared(t, store.RoleOwner, db.Migrations, store.RoleApp, store.RoleVerify),
		testdb.Shared(t, store.RoleOwner, provider.Migrations, store.RoleProvider, store.RoleVerify))
	sharedTill.Do(func() { sharedTill.till, sharedTill.err = openTill(s.DB, s.payments) })
	if sharedTill.err != nil {
		t.Fatal(sharedTill.err)
	}
	return s
}

func stackOn(t *testing.T, database, payments testdb.DB) stack {
	t.Helper()
	app := "test-" + t.Name()
	pool, err := store.Open(context.Background(), database.URL(store.RoleApp), poolSize, app)
	if err != nil {
		t.Fatal(err)
	}
	version, err := store.LatestVersion(db.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	service, lines := &booking.Service{Pool: pool}, &admission.Service{Pool: pool}
	verifier, err := store.Open(context.Background(), database.URL(store.RoleVerify), 2, app+"-verify")
	if err != nil {
		t.Fatal(err)
	}
	books, err := store.Open(context.Background(), payments.URL(store.RoleVerify), 2, app+"-verify")
	if err != nil {
		t.Fatal(err)
	}
	watching, err := store.Open(context.Background(), database.URL(store.RoleApp), 4, app+"-events")
	if err != nil {
		t.Fatal(err)
	}
	life, end := context.WithCancel(context.Background())
	hub := events.NewHub(watching, slog.New(slog.DiscardHandler))
	var looking sync.WaitGroup
	looking.Go(func() { hub.Run(life) })
	server := httptest.NewUnstartedServer(nil)
	options := httpapi.Options{
		Pool: pool, Pulse: &pulse.Keeper{Pool: pool, Sales: pool, Log: slog.New(slog.DiscardHandler)}, Events: hub, Life: life, Booking: service, Admission: lines, Crowd: atTheDoor, Verifier: verifier, Payments: books, SelfURL: "http://" + server.Listener.Addr().String(),
		SchemaVersion: version, Instance: "test", Log: slog.New(slog.DiscardHandler)}
	server.Config.Handler = httpapi.New(options)
	server.Start()
	t.Cleanup(pool.Close)
	t.Cleanup(func() { end(); looking.Wait(); watching.Close() })
	t.Cleanup(verifier.Close)
	t.Cleanup(books.Close)
	t.Cleanup(server.Close)
	return stack{database, app, server, service, payments, lines, options}
}

func load(t *testing.T, preset string) manifest.Manifest {
	t.Helper()
	m, err := manifest.Load(preset)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (s stack) newRun(t *testing.T, m manifest.Manifest) (string, []booking.Session) {
	t.Helper()
	run, sessions, err := s.booking.CreateRun(context.Background(), m, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.observe(t, run)
	return run, sessions
}

type reply struct {
	status   int
	replayed bool
	after    string // Retry-After
	body     map[string]any
}

func (r reply) str(key string) string { v, _ := r.body[key].(string); return v }

func (s stack) send(t *testing.T, method, path string, headers map[string]string, body string) reply {
	t.Helper()
	req, err := http.NewRequest(method, s.Server.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
		}
		req.Header.Set(k, v)
	}
	// A private transport per request rules out client-side queueing.
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		t.Error(err)
		return reply{}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := reply{status: res.StatusCode, replayed: res.Header.Get("Idempotent-Replayed") == "true", after: res.Header.Get("Retry-After")}
	if err := json.Unmarshal(raw, &out.body); err != nil {
		t.Errorf("%s %s: not JSON: %s", method, path, raw)
	}
	return out
}

func (s stack) hold(t *testing.T, run, token, key, seat string) reply {
	t.Helper()
	return s.send(t, "POST", "/v1/runs/"+run+"/holds",
		map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": key}, `{"seatId":"`+seat+`"}`)
}

// F02 and F03: the frozen inputs for two and for a hundred buyers, real HTTP
// clients that go all the way to a receipt, and a verdict from a separate role
// that shares no code with booking and also reads the provider's records.
func TestF02OneWinnerPerRace(t *testing.T) {
	t.Parallel()
	newStack(t).races(t, "duel", 20)
}

func TestF03OneOfAHundredWins(t *testing.T) {
	t.Parallel()
	newStack(t).races(t, "collision", 5)
}

func (s stack) races(t *testing.T, preset string, rounds int) {
	t.Helper()
	verifier, books := s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify)
	m := load(t, preset)
	winners, overlaps := map[string]int{}, 0
	for range rounds {
		tr, err := race.Run(context.Background(), s.Server.URL, m)
		if err != nil {
			t.Fatal(err)
		}
		s.observe(t, tr.RunID)
		r, err := verify.Protected(context.Background(), verifier, books, tr)
		if err != nil {
			t.Fatal(err)
		}
		if r.Verdict != verify.OneWinner || r.DistinctRefs != 1 || r.Payments.Captures != 1 || r.Payments.Authorizations != 1 {
			t.Fatalf("%s: verdict %s: %+v", preset, r.Verdict, r.Checks)
		}
		sold, refused := 0, 0
		backends := map[int32]bool{}
		for _, reply := range tr.Replies {
			backends[reply.BackendPID] = true
			switch {
			case reply.HTTPStatus == 202 && reply.Status == trace.Confirmed && reply.Ref != "":
				sold++
				winners[reply.BuyerID]++
			case reply.HTTPStatus == 409 && reply.Code == booking.CodeSeatUnavailable:
				refused++
			}
		}
		if sold != 1 || refused != len(m.Buyers)-1 {
			t.Fatalf("%s: %d sold, %d refused of %d", preset, sold, refused, len(m.Buyers))
		}
		if len(backends) > 1 {
			overlaps++
		}
	}
	if overlaps == 0 {
		t.Errorf("%s: every race used one database session, so nothing was contested", preset)
	}
	t.Logf("%s: %d races, one winner each, %d used several database sessions, wins by buyer %v", preset, rounds, overlaps, winners)
}

// One winner alone proves little: a mutex, a pool of one or a polite client
// would also produce it. Hold the seat row from outside, and require the
// rivals to be waiting inside PostgreSQL at the same moment before letting go.
func TestRivalsQueueInsideTheDatabase(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	ctx := context.Background()
	observer := s.Connect(t, testdb.Superuser)
	for preset, wantBlocked := range map[string]int{"duel": 2, "collision": poolSize} {
		m := load(t, preset)
		run, sessions := s.newRun(t, m)
		blocker, err := s.Connect(t, store.RoleOwner).Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := blocker.Exec(ctx, `SELECT FROM seats WHERE run_id = $1 FOR UPDATE`, run); err != nil {
			t.Fatal(err)
		}
		replies := make([]reply, len(sessions))
		var wg sync.WaitGroup
		for i, b := range sessions {
			wg.Go(func() { replies[i] = s.hold(t, run, b.Token, "contended-1", "C-07") })
		}
		blocked, deadline := 0, time.Now().Add(4*time.Second)
		for blocked < wantBlocked && time.Now().Before(deadline) {
			if err := observer.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND application_name = $1 AND wait_event_type = 'Lock'`, s.app).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err := blocker.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if blocked != wantBlocked {
			t.Fatalf("%s: %d claims were waiting in the database at once, want %d", preset, blocked, wantBlocked)
		}
		counts := map[int]int{}
		for _, r := range replies {
			counts[r.status]++
		}
		if counts[201] != 1 || counts[409] != len(sessions)-1 {
			t.Fatalf("%s: statuses %v", preset, counts)
		}
		r, err := verify.Run(ctx, s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify), run)
		if err != nil || r.Verdict != verify.OneWinner {
			t.Fatalf("%s: %s %v %+v", preset, r.Verdict, err, r.Checks)
		}
		t.Logf("%s: %d claims blocked on the same row at once, then one winner", preset, blocked)
	}
}

// F04: twenty copies of one command make one hold and one event.
func TestF04IdenticalCommandsShareOneAnswer(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, sessions := s.newRun(t, load(t, "duel"))
	replies := make([]reply, 20)
	var wg sync.WaitGroup
	for i := range replies {
		wg.Go(func() { replies[i] = s.hold(t, run, sessions[0].Token, "same-key-1", "C-07") })
	}
	wg.Wait()
	fresh := 0
	for _, r := range replies {
		if r.status != 201 || r.str("holdId") != replies[0].str("holdId") || r.str("commandId") != replies[0].str("commandId") ||
			r.str("expiresAt") != replies[0].str("expiresAt") || r.str("holdId") == "" {
			t.Fatalf("answers differ: %+v and %+v", r, replies[0])
		}
		if !r.replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Errorf("%d answers claimed to be the original", fresh)
	}
	h, err := s.booking.History(context.Background(), run, "C-07")
	if err != nil || len(h.Events) != 1 || len(h.Attempts) != 1 {
		t.Fatalf("%d events, %d commands, %v", len(h.Events), len(h.Attempts), err)
	}
}

// F05: the same key with another seat changes nothing.
func TestF05KeyReuseWithAnotherSeatIsRefused(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "duel")
	m.Seats = []string{"C-07", "C-08"}
	run, sessions := s.newRun(t, m)
	first := s.hold(t, run, sessions[0].Token, "reused-key", "C-07")
	second := s.hold(t, run, sessions[0].Token, "reused-key", "C-08")
	if first.status != 201 || second.status != 409 || second.str("code") != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("%+v then %+v", first, second)
	}
	if seat, err := s.booking.Seat(context.Background(), run, "C-08"); err != nil || seat.State != "AVAILABLE" || seat.Version != 0 {
		t.Fatalf("second seat was touched: %+v %v", seat, err)
	}
	if again := s.hold(t, run, sessions[0].Token, "reused-key", "C-07"); again.str("holdId") != first.str("holdId") || !again.replayed {
		t.Fatalf("original answer was lost: %+v", again)
	}
}

// F21: one buyer reaching for two seats gets at most one.
func TestF21OneBuyerCannotHoldTwoSeats(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "duel")
	m.Seats = []string{"C-07", "C-08"}
	for range 10 {
		run, sessions := s.newRun(t, m)
		var replies [2]reply
		var wg sync.WaitGroup
		for i, seat := range m.Seats {
			wg.Go(func() { replies[i] = s.hold(t, run, sessions[0].Token, "two-seats-"+seat, seat) })
		}
		wg.Wait()
		won, lost := replies[0], replies[1]
		if won.status != 201 {
			won, lost = lost, won
		}
		if won.status != 201 || lost.status != 409 || lost.str("code") != booking.CodeBuyerHasHold {
			t.Fatalf("%+v and %+v", replies[0], replies[1])
		}
		// The refused seat is untouched and still for sale.
		if other := s.hold(t, run, sessions[1].Token, "second-buyer", lost.str("seatId")); other.status != 201 {
			t.Fatalf("refused seat is stuck: %+v", other)
		}
	}
}

// F19 at the claim boundary: runs that reuse every label stay apart.
func TestF19RunsDoNotInterfere(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "duel")
	one, first := s.newRun(t, m)
	two, second := s.newRun(t, m)
	a := s.hold(t, one, first[0].Token, "shared-key", "C-07")
	b := s.hold(t, two, second[0].Token, "shared-key", "C-07")
	if a.status != 201 || b.status != 201 || b.replayed || a.str("holdId") == b.str("holdId") {
		t.Fatalf("%+v and %+v", a, b)
	}
	if r := s.hold(t, two, first[1].Token, "crossing-over", "C-07"); r.status != 403 || r.str("code") != "UNKNOWN_SESSION" {
		t.Fatalf("a session worked in another run: %+v", r)
	}
}

func TestRequestsAreValidatedBeforeTheyReachABooking(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, sessions := s.newRun(t, load(t, "duel"))
	path := "/v1/runs/" + run + "/holds"
	good := func(extra map[string]string) map[string]string {
		h := map[string]string{"Authorization": "Bearer " + sessions[0].Token, "Idempotency-Key": "valid-key-1"}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	seat := `{"seatId":"C-07"}`
	for name, c := range map[string]struct {
		path    string
		headers map[string]string
		body    string
		status  int
		code    string
	}{
		"no session":        {path, map[string]string{"Idempotency-Key": "valid-key-1"}, seat, 401, "SESSION_REQUIRED"},
		"unknown session":   {path, good(map[string]string{"Authorization": "Bearer nope"}), seat, 403, "UNKNOWN_SESSION"},
		"no key":            {path, map[string]string{"Authorization": "Bearer " + sessions[0].Token}, seat, 400, "IDEMPOTENCY_KEY_REQUIRED"},
		"malformed seat":    {path, good(nil), `{"seatId":"Z-99"}`, 422, "INVALID_SEAT"},
		"client-side owner": {path, good(nil), `{"seatId":"C-07","buyerId":"buyer-b"}`, 400, "INVALID_BODY"},
		"trailing data":     {path, good(nil), seat + seat, 400, "INVALID_BODY"},
		"huge body":         {path, good(nil), `{"seatId":"` + strings.Repeat("C", 8000) + `"}`, 413, "BODY_TOO_LARGE"},
		"unknown run":       {"/v1/runs/run_2222222222222222/holds", good(nil), seat, 403, "UNKNOWN_SESSION"},
		"malformed run":     {"/v1/runs/x/holds", good(nil), seat, 404, "NOT_FOUND"},
		"seat not for sale": {path, good(map[string]string{"Idempotency-Key": "other-seat"}), `{"seatId":"A-01"}`, 404, "SEAT_NOT_FOUND"},
		"foreign origin":    {path, good(map[string]string{"Origin": "https://example.com"}), seat, 403, "FORBIDDEN_ORIGIN"},
		"foreign host":      {path, good(map[string]string{"Host": "rebound.example.com"}), seat, 403, "FORBIDDEN_ORIGIN"},
		"cross-site":        {path, good(map[string]string{"Sec-Fetch-Site": "cross-site"}), seat, 403, "FORBIDDEN_ORIGIN"},
		"no control":        {"/v1/runs", nil, `{"preset":"duel"}`, 401, "CONTROL_SESSION_REQUIRED"},
	} {
		r := s.send(t, "POST", c.path, c.headers, c.body)
		if r.status != c.status || r.str("code") != c.code || r.str("requestId") == "" {
			t.Errorf("%s: got %d %v, want %d %s", name, r.status, r.body, c.status, c.code)
		}
	}
	if v, err := s.booking.Seat(context.Background(), run, "C-07"); err != nil || v.State != "AVAILABLE" {
		t.Errorf("a refused request changed the seat: %+v %v", v, err)
	}
}

// The waiting room scenario from the page: a dozen people, five seats, three
// may shop at a time. It is judged like any other run.
func TestWaitingRoomScenario(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	defer till.close()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.lines.KeepDispatching(ctx, 20*time.Millisecond, slog.New(slog.DiscardHandler))
	}()
	defer func() { stop(); <-done }()
	room, err := race.Crowd(ctx, s.Server.URL, load(t, "waiting-room"))
	if err != nil {
		t.Fatal(err)
	}
	s.verified(t, room.RunID)
	happened, bought := map[string]int{}, map[string]bool{}
	for _, x := range room.Sales {
		bought[x.BuyerID] = true
	}
	for _, x := range room.Tickets {
		// On a slow machine a turn can end while its buyer is still paying. The
		// ticket has lapsed then, and the seat is theirs all the same.
		if bought[x.BuyerID] && (x.State == admission.Served || x.State == admission.Lapsed) {
			happened["bought"]++
		} else {
			happened[x.State]++
		}
	}
	for _, x := range room.Moments {
		happened[x.Kind]++
	}
	if len(room.Sales) != 5 || happened["bought"] != 5 || happened["line.full"] == 0 {
		t.Errorf("%d sales, %v", len(room.Sales), happened)
	}
	wanderer(t, room)
	// Somebody goes straight for a seat. They are refused, unless this machine is
	// so slow that their turn came first, and race.Crowd fails without proof of
	// that. TestNobodyClaimsBeforeTheirTurn has a line in which it cannot happen.
	if happened["jump.refused"] != 1 {
		t.Logf("nobody was refused for jumping the line, their turn had come: %v", happened)
	}
}

// wanderer looks at the one person who is called up and never comes back. Their
// turn runs out, unless this machine was so slow that the last seat was sold
// first. That has to be visible in the times. TestGrantEndsOnTimeAndTakesNothingAway
// has a line in which nobody buys, so a turn can only run out.
func wanderer(t *testing.T, room trace.Room) {
	t.Helper()
	const jonah = "buyer-02"
	lastSale := int64(0)
	for _, x := range room.Sales {
		lastSale = max(lastSale, x.AtUs)
	}
	turn := int64(room.TurnMs) * 1000
	for _, x := range room.Tickets {
		if x.BuyerID != jonah {
			continue
		}
		switch {
		case x.State == admission.Lapsed && x.CalledUs != nil && x.ClosedUs != nil && *x.ClosedUs-*x.CalledUs >= turn:
		case x.State == admission.SoldOut && x.ClosedUs != nil && *x.ClosedUs >= lastSale && (x.CalledUs == nil || lastSale < *x.CalledUs+turn):
			t.Logf("the last seat was sold before the turn of %s was over: joined at %d us, last sale at %d us", jonah, x.JoinedUs, lastSale)
		default:
			t.Errorf("%s was called, never came back, and ended as %+v, the last sale was at %d us", jonah, x, lastSale)
		}
		return
	}
	for _, m := range room.Moments {
		if m.BuyerID == jonah && m.Kind == "sold_out.at_door" {
			return
		}
	}
	t.Errorf("nothing is known about %s", jonah)
}

// Losing the database is not the same as losing the seat.
func TestDatabaseLossIsNotReportedAsAConflict(t *testing.T) {
	t.Parallel()
	pool, err := store.Open(context.Background(), "postgres://nobody:x@127.0.0.1:1/none?sslmode=disable", 2, "rush-test")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	server := httptest.NewServer(httpapi.New(httpapi.Options{Pool: pool, Booking: &booking.Service{Pool: pool}, Admission: &admission.Service{Pool: pool}, Log: slog.New(slog.DiscardHandler)}))
	defer server.Close()
	s := stack{Server: server}
	r := s.hold(t, "run_2222222222222222", "token", "some-key-1", "C-07")
	if r.status != 503 || r.str("code") != "DATABASE_UNAVAILABLE" || r.body["retryable"] != true {
		t.Fatalf("%+v", r)
	}
	if live := s.send(t, "GET", "/health/live", nil, ""); live.status != 200 {
		t.Fatalf("live: %+v", live)
	}
	if ready := s.send(t, "GET", "/health/ready", nil, ""); ready.status != 503 {
		t.Fatalf("ready: %+v", ready)
	}
}

// The button in the local page: a real race, a separate check, and a stored
// result that can be read back.
func TestScenarioRacesVerifiesAndPersists(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	post := func(path, body string) (int, []byte) {
		res, err := client.Post(s.Server.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, raw
	}
	if status, _ := post("/local/scenarios", `{"name":"duel"}`); status != 401 {
		t.Fatalf("ran without a control session: %d", status)
	}
	if status, _ := post("/local/session", ""); status != 200 {
		t.Fatalf("control session: %d", status)
	}
	if status, _ := post("/local/scenarios", `{"name":"../../etc"}`); status != 422 {
		t.Fatalf("unknown scenario: %d", status)
	}
	status, raw := post("/local/scenarios", `{"name":"duel"}`)
	var live struct {
		Trace  trace.Trace
		Report verify.Report
	}
	if err := json.Unmarshal(raw, &live); status != 200 || err != nil {
		t.Fatalf("%d %v %s", status, err, raw)
	}
	if live.Report.Verdict != verify.OneWinner || live.Trace.Strategy != trace.StrategyProtected || live.Trace.Stage != trace.StageReceipt {
		t.Fatalf("%s %s %s", live.Report.Verdict, live.Trace.Strategy, live.Trace.Stage)
	}
	stored := s.send(t, "GET", "/v1/runs/"+live.Trace.RunID+"/report", nil, "")
	if report, _ := stored.body["report"].(map[string]any); stored.status != 200 || report["verdict"] != verify.OneWinner {
		t.Fatalf("stored report: %+v", stored)
	}
	// Overlapping clicks run one scenario at a time and say so.
	statuses := make([]int, 6)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() { statuses[i], _ = post("/local/scenarios", `{"name":"duel"}`) })
	}
	wg.Wait()
	ran := 0
	for _, status := range statuses {
		if status == 200 {
			ran++
		} else if status != 409 {
			t.Errorf("unexpected status %d", status)
		}
	}
	if ran == 0 {
		t.Error("no overlapping scenario ran")
	}
}
