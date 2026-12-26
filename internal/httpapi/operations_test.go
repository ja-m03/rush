package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/events"
	"rush/internal/payment"
	"rush/internal/pulse"
	"rush/internal/testdb"
)

// scrape reads a program's metrics the way Prometheus does. text is all of it,
// exemplars included.
func scrape(t *testing.T, url string) (series map[string]float64, text string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/metrics", nil)
	req.Header.Set("Accept", "application/openmetrics-text; version=1.0.0")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%d %v", res.StatusCode, err)
	}
	series = map[string]float64{}
	for line := range strings.Lines(string(raw)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
			continue
		}
		line, _, _ = strings.Cut(line, " # ") // the rest is an exemplar
		at := strings.LastIndex(line, " ")
		value, err := strconv.ParseFloat(line[at+1:], 64)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		series[line[:at]] = value
	}
	return series, string(raw)
}

func ours(series map[string]float64) (names []string) {
	for name := range series {
		if strings.HasPrefix(name, "rush_") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// With ten times the buyers, seats and nonsense, each program reports exactly
// the same series as before anybody came.
func TestSeriesDoNotGrowWithBuyers(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	defer till.close()
	s.options.Pulse.Sample(context.Background())
	programs := map[string]string{"api": s.Server.URL, "worker": till.inbox.URL, "provider": till.provider.URL}
	before := map[string][]string{}
	for name, url := range programs {
		series, _ := scrape(t, url)
		before[name] = ours(series)
	}
	id := regexp.MustCompile(`(run|req|buyer|hold|chk|ord|cmd|evt|wrk|auth)[_-][a-z0-9]{2,}|[A-Y]-[0-4][0-9]`)
	requests, sold, refused := 0, 0, 0
	for _, buyers := range []int{10, 100} {
		run, sessions, m := s.openSale(t)
		for i, b := range sessions[:buyers] {
			seat := m.Seats[i%len(m.Seats)]
			if i < len(m.Seats) {
				paying := s.buy(t, run, b, seat)
				if i%10 == 0 {
					s.settled(t, run, paying.str("checkoutId"))
				}
				sold++
			} else {
				s.hold(t, run, b.Token, "too-late-1", seat)
				refused++
			}
			s.send(t, "GET", fmt.Sprintf("/v1/runs/%s/nothing/%d", run, i), nil, "")
			s.send(t, "GET", "/"+b.BuyerID, nil, "")
			requests += 3
		}
		s.options.Pulse.Sample(context.Background())
		for name, url := range programs {
			series, _ := scrape(t, url)
			now := ours(series)
			if !slices.Equal(now, before[name]) {
				t.Errorf("%s after %d buyers: %d series, %d before", name, buyers, len(now), len(before[name]))
			}
			for _, line := range now {
				if id.MatchString(line) {
					t.Errorf("%s has a label that names somebody: %s", name, line)
				}
			}
		}
	}
	series, _ := scrape(t, s.Server.URL)
	for name, want := range map[string]int{`rush_commands_total{command="hold",outcome="done"}`: sold, `rush_commands_total{command="hold",outcome="SEAT_UNAVAILABLE"}`: refused,
		`rush_http_requests_total{route="/",status="4xx"}`: 220} {
		if series[name] != float64(want) || want == 0 {
			t.Errorf("%s is %v, want %d", name, series[name], want)
		}
	}
	t.Logf("at least %d requests, series: api %d, worker %d, provider %d", requests, len(before["api"]), len(before["worker"]), len(before["provider"]))
}

type view struct {
	Service       string          `json:"service"`
	ReadAt        *time.Time      `json:"readAt"`
	LateMs        int64           `json:"lateMs"`
	Samples       []pulse.Sample  `json:"samples"`
	Payments      []pulse.Payment `json:"payments"`
	PaymentsTotal int             `json:"paymentsTotal"`
}

func (s stack) read(t *testing.T, path string, into any) int {
	t.Helper()
	res, err := http.Get(s.Server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

// One payment among several is ignored by the provider the first time. The view
// names it first, its trace says where the time went, and leads to its seat.
func TestDelayedPaymentIsFoundByItsTrace(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	defer till.close()
	run, buyers, m := s.openSale(t)
	const slow = 3
	s.scenario(t, run, buyers[slow].BuyerID, "timeout_first")
	var checkouts []string
	for i, b := range buyers[:8] {
		checkouts = append(checkouts, s.buy(t, run, b, m.Seats[i]).str("checkoutId"))
	}
	for i, id := range checkouts {
		if v := s.settled(t, run, id); v.Settlement != "captured" {
			t.Fatalf("buyer %d: %+v", i, v)
		}
	}
	var got view
	if status := s.read(t, "/local/operations", &got); status != 200 || got.PaymentsTotal != 16 || len(got.Payments) != 16 {
		t.Fatalf("%d, %d of %d payments", status, len(got.Payments), got.PaymentsTotal)
	}
	late := slices.DeleteFunc(slices.Clone(got.Payments), func(p pulse.Payment) bool { return p.TookMs < got.LateMs })
	first := got.Payments[0]
	// Both of its operations are ignored once, and no other is late.
	if len(late) != 2 || first.SeatID != m.Seats[slow] || late[1].SeatID != m.Seats[slow] || first.Attempts != 2 || first.State != "done" {
		t.Fatalf("late: %+v", late)
	}
	var trace pulse.Trace
	if status := s.read(t, "/local/traces/"+first.Trace, &trace); status != 200 {
		t.Fatal(status)
	}
	if trace.SeatID != m.Seats[slow] || trace.RunID != run || trace.BuyerID != buyers[slow].BuyerID || trace.CheckoutID != checkouts[slow] || trace.State != "CONFIRMED" {
		t.Fatalf("%+v", trace)
	}
	var tries []string
	for _, x := range trace.Steps {
		if x.What == "attempt" && x.Kind == "authorize" {
			tries = append(tries, x.Result)
			if took := x.EndedAt.Sub(x.At); (x.Attempt == 1) != (took >= payment.Patience) {
				t.Errorf("try %d took %v", x.Attempt, took)
			}
		}
	}
	if !slices.Equal(tries, []string{"no_answer", "settled"}) {
		t.Errorf("tries: %v", tries)
	}
	// The seat's own history was decided by the same request.
	h := s.history(t, run, trace.SeatID)
	if !slices.ContainsFunc(h.Attempts, func(a booking.Attempt) bool { return a.RequestID == first.Trace && a.Operation == "checkout" }) {
		t.Errorf("the seat does not know request %s", first.Trace)
	}
	series, text := scrape(t, till.inbox.URL)
	for name, want := range map[string]float64{
		`rush_payment_attempts_total{kind="authorize",result="no_answer"}`:      1,
		`rush_payment_attempts_total{kind="capture",result="no_answer"}`:        1,
		`rush_payment_settlement_seconds_count{kind="authorize"}`:               8,
		`rush_payment_settlement_seconds_bucket{kind="authorize",le="2.0"}`:     7,
		`rush_payment_answers_total{effect="order_confirmed",kind="authorize"}`: 8,
	} {
		if series[name] != want {
			t.Errorf("%s is %v, want %v", name, series[name], want)
		}
	}
	// The slow bucket itself names the trace.
	if !regexp.MustCompile(`(?m)^rush_payment_settlement_seconds_bucket\{kind="authorize",le="5\.0"\} 8 # \{trace="` + first.Trace + `"\}`).MatchString(text) {
		t.Error("no exemplar leads from the slow bucket to the trace")
	}
}

// A worker that died left an attempt without an end. The trace shows it as such.
func TestTraceShowsAnAttemptNobodyFinished(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	operation := paying.str("checkoutId") + ":authorize"
	till.abandon(t, s, booking.Answered, operation)
	defer till.employ(&booking.Service{Pool: s.options.Pool}, "wrk_second")()
	s.settled(t, run, paying.str("checkoutId"))
	var trace pulse.Trace
	s.read(t, "/local/traces/"+paying.str("requestId"), &trace)
	var told []string
	for _, x := range trace.Steps {
		if x.What == "attempt" && x.Operation == operation {
			told = append(told, fmt.Sprintf("%s %q %v", x.Worker, x.Result, x.EndedAt != nil))
		}
	}
	if want := []string{`wrk_first "" false`, `wrk_second "settled" true`}; !slices.Equal(told, want) {
		t.Errorf("%q, want %q", told, want)
	}
	for _, name := range []string{"req_aaaaaaaaaaaaaaaa", "nonsense"} {
		if r := s.send(t, "GET", "/local/traces/"+name, nil, ""); r.status != 404 {
			t.Errorf("%s: %d", name, r.status)
		}
	}
}

// What waits is counted while nobody works on it, and is gone once somebody has.
func TestReadingCountsWhatWaits(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	ctx := context.Background()
	look := func() pulse.Reading {
		t.Helper()
		r, err := pulse.Read(ctx, s.options.Pool)
		if err != nil {
			t.Fatal(err)
		}
		return *r
	}
	if r := look(); r != (pulse.Reading{}) {
		t.Fatalf("before anything happened: %+v", r)
	}
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	time.Sleep(60 * time.Millisecond)
	r := look()
	if r.JobsDue != 1 || r.JobsWorking != 0 || r.OldestDueMs < 50 || r.OldestOpenMs < 50 || r.Unshown != 2 || r.OldestUnshownMs < 50 {
		t.Errorf("nobody works: %+v", r)
	}
	job := s.lease(t, payment.Authorize)
	if r = look(); r.JobsDue != 0 || r.JobsWorking != 1 || r.OldestDueMs != 0 || r.OldestOpenMs < 50 {
		t.Errorf("at work: %+v", r)
	}
	if err := s.booking.Postpone(ctx, job, time.Minute, booking.ResultPending, "later", false); err != nil {
		t.Fatal(err)
	}
	if r = look(); r.JobsLater != 1 || r.JobsDue != 0 || r.JobsWorking != 0 {
		t.Errorf("postponed: %+v", r)
	}
	// A worker that says nothing until its lease is over leaves the job due.
	super := s.Connect(t, testdb.Superuser)
	if _, err := super.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() - interval '9 seconds', lease_expires_at = clock_timestamp() - interval '3 seconds'`); err != nil {
		t.Fatal(err)
	}
	if r = look(); r.JobsDue != 1 || r.OldestDueMs < 3000 || r.OldestDueMs > 8000 {
		t.Errorf("abandoned: %+v", r)
	}
	if _, err := super.Exec(ctx, `UPDATE jobs SET state = 'EXHAUSTED', finished_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	var got view
	s.read(t, "/local/operations", &got)
	if r = look(); r.Exhausted != 1 || r.JobsDue != 0 || len(got.Payments) != 1 || got.Payments[0].State != "unresolved" || got.Payments[0].Trace != paying.str("requestId") {
		t.Errorf("given up: %+v %+v", r, got.Payments)
	}
	var kinds []string
	shown := 0
	projector := &events.Projector{Pool: s.options.Pool, Shown: func(kind string, after time.Duration) {
		kinds = append(kinds, kind)
		if after >= 50*time.Millisecond && after < time.Minute {
			shown++
		}
	}}
	for range 2 { // the second finds nothing
		if _, err := projector.Project(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	if r = look(); r.Unshown != 0 || r.OldestUnshownMs != 0 || shown != 2 || !slices.Equal(kinds, []string{"seat.held", "checkout.started"}) {
		t.Errorf("shown: %+v %d %v", r, shown, kinds)
	}
	_ = till
}

// Without a database the view still answers. It leaves gaps where it knows
// nothing, and never a zero that looks like peace.
func TestOperationsViewWithoutADatabase(t *testing.T) {
	t.Parallel()
	s, _ := quietStack(t)
	run, buyers := s.newRun(t, load(t, "duel"))
	s.buy(t, run, buyers[0], "C-07")
	ctx := context.Background()
	k := s.options.Pulse
	k.Sample(ctx)
	k.Sample(ctx)
	series, _ := scrape(t, s.Server.URL)
	if series["rush_reading_ok"] != 1 || series[`rush_payment_jobs{state="due"}`] != 1 {
		t.Fatalf("with a database: %v", slices.Collect(maps.Keys(series)))
	}
	s.options.Pool.Close()
	k.Sample(ctx)
	var got view
	if status := s.read(t, "/local/operations", &got); status != 200 || got.Payments != nil || got.ReadAt == nil || len(got.Samples) != 3 {
		t.Fatalf("%d %+v", status, got)
	}
	was, now := got.Samples[1], got.Samples[2]
	if was.Database == nil || was.Changes == nil || was.Requests != 0 || now.Database != nil || now.Changes != nil || now.P95Ms != nil {
		t.Errorf("before %+v, after %+v", was, now)
	}
	if first := got.Samples[0]; first.Requests != 2 || first.P95Ms == nil { // the claim and the checkout
		t.Errorf("%+v", first)
	}
	var later view
	s.read(t, fmt.Sprintf("/local/operations?after=%d", got.Samples[1].Seq), &later)
	if len(later.Samples) != 1 || later.Samples[0].Seq != 3 || later.Service != got.Service {
		t.Errorf("after the second: %+v", later.Samples)
	}
	// What was so a moment ago stands for now only for a few seconds. Then the
	// metrics leave it out and say that it is missing.
	time.Sleep(6 * time.Second)
	series, _ = scrape(t, s.Server.URL)
	if _, there := series[`rush_payment_jobs{state="due"}`]; there || series["rush_reading_ok"] != 0 {
		t.Error("an old reading is passed off as a new one")
	}
	for range 400 {
		k.Sample(ctx)
	}
	if kept, _ := k.Since(0); len(kept) != 300 || kept[299].Seq != 403 {
		t.Errorf("%d samples are kept", len(kept))
	}
}
