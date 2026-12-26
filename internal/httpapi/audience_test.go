package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/audience"
	"rush/internal/httpapi"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/coder/websocket"
)

// theater is a complete local sale: service, dispatcher, worker and provider.
// Tests that send a crowd to one are not parallel, so they run before all the
// parallel ones. Among them they would only measure how busy this machine is.
func theater(t *testing.T) (stack, *till) {
	t.Helper()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	// What the API does beside answering. Without the sweeper a hold that ran
	// out while nobody asked for the seat would stay, on a slow machine only.
	silent := slog.New(slog.DiscardHandler)
	var working sync.WaitGroup
	working.Go(func() { s.lines.KeepDispatching(ctx, 20*time.Millisecond, silent) })
	working.Go(func() { s.booking.KeepSweeping(ctx, time.Second, silent) })
	t.Cleanup(func() { stop(); working.Wait(); till.close() })
	return s, till
}

func (s stack) crowd(t *testing.T, till *till, m manifest.Manifest, stop <-chan struct{}) trace.Audience {
	t.Helper()
	j, err := audience.Run(context.Background(), audience.Options{Service: s.Server.URL, Provider: till.provider.URL, Manifest: m, Stop: stop})
	if err != nil {
		t.Fatal(err)
	}
	s.observe(t, j.RunID, j)
	return j
}

func (s stack) judged(t *testing.T, j trace.Audience) verify.Report {
	t.Helper()
	r, err := verify.Audience(context.Background(), s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify), j)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func failing(r verify.Report) (ids []string) {
	for _, c := range r.Checks {
		if !c.OK {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// A small mixed crowd, every buyer compared with the database. Then the journal
// is falsified in one place at a time, and each lie has to be noticed.
func TestCrowdIsReconciledBuyerByBuyer(t *testing.T) {
	s, till := theater(t)
	m := load(t, "soak")
	j := s.crowd(t, till, m, nil)
	r := s.judged(t, j)
	if r.Verdict != verify.OneWinner || j.Stopped != nil {
		t.Fatalf("%s %+v\n%s", r.Verdict, r.Checks, j.Explain())
	}
	if o := j.Totals.Outcomes; o[trace.Booked] == 0 || o[trace.Browsed] != 7 || j.Traffic.LostReplies == 0 || j.Traffic.PeakInFlight > m.Clients.Connections {
		t.Errorf("%+v %+v", o, j.Traffic)
	}

	find := func(outcome string, a []trace.Actor) *trace.Actor {
		i := slices.IndexFunc(a, func(x trace.Actor) bool { return x.Outcome == outcome })
		if i < 0 {
			t.Fatalf("nobody ended as %s", outcome)
		}
		return &a[i]
	}
	recount := func(j *trace.Audience) {
		j.Totals.Outcomes = map[string]int{}
		for _, a := range j.Actors {
			j.Totals.Outcomes[a.Outcome]++
		}
	}
	for name, lie := range map[string]struct {
		check string
		tell  func(j *trace.Audience)
	}{
		"another order number": {"CLIENTS", func(j *trace.Audience) { find(trace.Booked, j.Actors).OrderID = "ord_zzzzzzzzzzzzzzzz" }},
		"another seat":         {"CLIENTS", func(j *trace.Audience) { find(trace.Booked, j.Actors).SeatID = "Y-40" }},
		"a sale kept quiet": {"CLIENTS", func(j *trace.Audience) {
			a := find(trace.Booked, j.Actors)
			a.Outcome, a.OrderID, a.SeatID = trace.SeatsGone, "", ""
			recount(j)
		}},
		"a hold not mentioned":  {"CLIENTS", func(j *trace.Audience) { find(trace.Booked, j.Actors).Holds-- }},
		"a refusal invented":    {"CLIENTS", func(j *trace.Audience) { find(trace.Browsed, j.Actors).Refused++ }},
		"another input file":    {"CLIENTS", func(j *trace.Audience) { j.Manifest.SHA256 = strings.Repeat("0", 64) }},
		"somebody missing":      {"I8", func(j *trace.Audience) { j.Actors = j.Actors[1:]; recount(j) }},
		"somebody twice":        {"I8", func(j *trace.Audience) { j.Actors[0] = j.Actors[1]; recount(j) }},
		"a failure in the sums": {"I8", func(j *trace.Audience) { j.Totals.Outcomes[trace.Booked]++ }},
		"a dropped buyer": {"I8", func(j *trace.Audience) {
			find(trace.Browsed, j.Actors).Outcome = trace.Dropped
			recount(j)
			j.Totals.Dropped++
			j.Totals.Started--
			j.Totals.Finished--
		}},
	} {
		raw, _ := json.Marshal(j)
		var copy trace.Audience
		if err := json.Unmarshal(raw, &copy); err != nil {
			t.Fatal(err)
		}
		lie.tell(&copy)
		if r := s.judged(t, copy); r.Verdict != verify.Incomplete || !slices.Contains(failing(r), lie.check) {
			t.Errorf("%s: %s, failing %v", name, r.Verdict, failing(r))
		}
	}
}

// The kill switch: nobody new starts, requests that are out still get their
// answer, and the verdict says what is missing.
func TestStoppedCrowdSaysWhatIsMissing(t *testing.T) {
	stoppedCrowd(t, load(t, "soak"))
}

// Somebody who is stopped between a lost reply and asking again holds a seat
// and does not know it. Nobody can give that seat back, so time has to.
func TestStoppedCrowdLeavesNoSeatBehind(t *testing.T) {
	m := load(t, "soak")
	for i := range m.Buyers {
		m.Buyers[i].Loses = "hold"
	}
	stoppedCrowd(t, m)
}

func stoppedCrowd(t *testing.T, m manifest.Manifest) {
	t.Helper()
	s, till := theater(t)
	stop := make(chan struct{})
	time.AfterFunc(900*time.Millisecond, func() { close(stop) })
	started := time.Now()
	j := s.crowd(t, till, m, stop)
	x, y := j.Totals, j.Stopped
	if y == nil || y.Reason != "stopped" || x.NeverStarted == 0 || x.Interrupted == 0 || x.Outcomes[trace.Failed] != 0 ||
		x.Planned != x.Started+x.NeverStarted+x.Dropped || x.Started != x.Finished+x.Interrupted {
		t.Fatalf("%+v %+v", x, y)
	}
	for _, a := range j.Actors {
		if a.StartedMs > y.AtMs+50 {
			t.Errorf("%s started %d ms after the stop", a.BuyerID, a.StartedMs-y.AtMs)
		}
	}
	if end := j.Timeline[len(j.Timeline)-1]; end.Booked != x.Outcomes[trace.Booked] || end.Booked+end.Gone != x.Finished {
		t.Errorf("the last count %+v calls somebody finished who was interrupted: %+v", end, x)
	}
	if y.Waiting+y.Shopping == 0 || y.GivenBack == 0 {
		t.Errorf("nothing was open or nothing was given back: %+v", y)
	}
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("stopping took %s", took)
	}
	if r := s.judged(t, j); r.Verdict != verify.Incomplete || !slices.Contains(failing(r), "I8") {
		t.Errorf("%s, failing %v", r.Verdict, failing(r))
	}
	// What was cut short does not stay in the way.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		r := s.judged(t, j)
		if !slices.Contains(failing(r), "DRAINED") {
			if got := failing(r); r.Verdict != verify.Incomplete || !slices.Equal(got, []string{"I8"}) {
				t.Errorf("after the drain: %s, failing %v", r.Verdict, got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still open: %+v", r.Checks)
		}
	}
}

func TestCrowdHasADeadlineAndALimit(t *testing.T) {
	s, till := theater(t)
	late := load(t, "soak")
	late.MaxRunMs = 1000 // measured by another clock, so allow it a few milliseconds
	j := s.crowd(t, till, late, nil)
	if j.Stopped == nil || j.Stopped.Reason != "deadline" || j.Stopped.AtMs < 985 || j.Stopped.AtMs > 1500 {
		t.Errorf("deadline: %+v", j.Stopped)
	}
	// More people than the generator can play are dropped, and it says so.
	small := load(t, "soak")
	small.Clients = &manifest.Clients{MaxActors: 5, Connections: 2}
	j = s.crowd(t, till, small, nil)
	if j.Totals.Dropped == 0 || j.Traffic.PeakActors > 5 || j.Traffic.PeakInFlight > 2 || j.Totals.Planned != j.Totals.Started+j.Totals.Dropped {
		t.Errorf("limit: %+v %+v", j.Totals, j.Traffic)
	}
	if r := s.judged(t, j); r.Verdict != verify.Incomplete || !slices.Equal(failing(r), []string{"I8"}) {
		t.Errorf("lost workload: %s, failing %v", r.Verdict, failing(r))
	}
}

// followed watches the crowd over WebSocket until it is over, and returns the
// states it went through. Every message must be newer than the one before, or
// the same again.
func followed(t *testing.T, url string) <-chan []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	conn, _, err := websocket.Dial(ctx, url+"/local/audience/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan []string, 1)
	go func() {
		defer cancel()
		defer conn.CloseNow()
		var states []string
		defer func() { out <- states }()
		var seq int64
		for len(states) == 0 || states[len(states)-1] != "done" {
			var v struct {
				Service, State string
				Seq            int64
			}
			_, raw, err := conn.Read(ctx)
			if err == nil {
				err = json.Unmarshal(raw, &v)
			}
			if err != nil || v.Service == "" || v.Seq < seq {
				t.Errorf("%v after %d: %s", err, seq, raw)
				return
			}
			seq = v.Seq
			if len(states) == 0 || states[len(states)-1] != v.State {
				states = append(states, v.State)
			}
		}
	}()
	return out
}

// The button of the page: one crowd at a time, with progress and a kill switch.
func TestAudienceButton(t *testing.T) {
	s, till := theater(t)
	life, end := context.WithCancel(context.Background())
	defer end()
	server := httptest.NewUnstartedServer(nil)
	self := "http://" + server.Listener.Addr().String()
	options := s.options
	options.SelfURL, options.PaymentControl, options.Life = self, till.provider.URL, life
	server.Config.Handler = httpapi.New(options)
	server.Start()
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	ask := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, self+path, strings.NewReader(body))
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v map[string]any
		if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, v
	}
	for _, method := range []string{"POST", "DELETE"} {
		if status, v := ask(method, "/local/audience", `{"preset":"smoke"}`); status != 401 {
			t.Fatalf("%s without a control session: %d %v", method, status, v)
		}
	}
	ask("POST", "/local/session", "")
	if status, v := ask("GET", "/local/audience", ""); status != 200 || v["state"] != "idle" {
		t.Fatalf("%d %v", status, v)
	}
	for _, body := range []string{`{"preset":"release"}`, `{"preset":"duel"}`, `{"preset":"smoke","url":"http://example.com"}`} {
		if status, v := ask("POST", "/local/audience", body); status != 422 && status != 400 {
			t.Errorf("%s: %d %v", body, status, v)
		}
	}
	states := followed(t, self)
	if status, v := ask("POST", "/local/audience", `{"preset":"smoke"}`); status != 202 || v["planned"] != 200.0 {
		t.Fatalf("%d %v", status, v)
	}
	if status, v := ask("POST", "/local/audience", `{"preset":"smoke"}`); status != 409 || v["code"] != "SCENARIO_RUNNING" {
		t.Errorf("a second crowd: %d %v", status, v)
	}
	if status, v := ask("POST", "/local/scenarios", `{"name":"duel"}`); status != 409 {
		t.Errorf("a duel in the middle of it: %d %v", status, v)
	}
	var v map[string]any
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(25 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if _, v = ask("GET", "/local/audience", ""); ok() {
				return
			}
			if v["state"] == "failed" || time.Now().After(deadline) {
				t.Fatalf("%s: %v", what, v)
			}
		}
	}
	until("people arrive", func() bool { now, _ := v["now"].(map[string]any); return now["arrived"].(float64) > 20 })
	if status, v := ask("DELETE", "/local/audience", ""); status != 202 {
		t.Fatalf("%d %v", status, v)
	}
	until("the run ends", func() bool { return v["state"] == "done" || v["state"] == "failed" })
	run, _ := v["runId"].(string)
	status, stored := ask("GET", "/v1/runs/"+run+"/report", "")
	if v["state"] != "done" || status != 200 {
		t.Fatalf("%v %d", v, status)
	}
	report, journal := stored["report"].(map[string]any), stored["trace"].(map[string]any)
	if report["verdict"] != verify.Incomplete || journal["kind"] != "rush.audience" || journal["stopped"] == nil {
		t.Errorf("%v %v", report["verdict"], journal["stopped"])
	}
	// Only the newest state is sent, so a short one may be left out.
	told, all := <-states, []string{"idle", "preparing", "running", "draining", "checking", "done"}
	inOrder := slices.IsSortedFunc(told, func(a, b string) int { return slices.Index(all, a) - slices.Index(all, b) })
	if !inOrder || len(told) == 0 || told[0] != "idle" || !slices.Contains(told, "running") || told[len(told)-1] != "done" {
		t.Errorf("a spectator of the crowd was told %v", told)
	}
	// A service without the provider's test controls has no such button.
	options.PaymentControl = ""
	plain := httptest.NewServer(httpapi.New(options))
	defer plain.Close()
	self = plain.URL
	ask("POST", "/local/session", "")
	if status, v := ask("POST", "/local/audience", `{"preset":"smoke"}`); status != 503 || v["code"] != "NO_TEST_PROVIDER" {
		t.Errorf("%d %v", status, v)
	}
}
