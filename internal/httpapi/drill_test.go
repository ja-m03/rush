package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/drill"
	"rush/internal/harness"
	"rush/internal/httpapi"
	"rush/internal/store"
	"rush/internal/trace"
	"rush/internal/verify"
)

const harnessSecret = "only-used-by-these-tests-too"

// rehearsal is a complete local sale with everything the experiments need. The
// worker that gets killed is the real program in a process of its own.
type rehearsal struct {
	stack
	*till
	worker string
}

func rehearse(t *testing.T) rehearsal {
	t.Helper()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	stop := s.keepProjecting()
	t.Cleanup(func() { stop(); till.close() })
	worker := filepath.Join(t.TempDir(), "worker")
	if runtime.GOOS == "windows" {
		worker += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", worker, "rush/cmd/worker").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return rehearsal{s, till, worker}
}

// harness starts one that is closed when the test ends.
func (r rehearsal) harness(t *testing.T) string {
	t.Helper()
	h := &harness.Harness{Secret: harnessSecret, Log: slog.New(slog.DiscardHandler), Longest: harness.Longest, Worker: func() *exec.Cmd {
		return harness.Spare(r.worker, append(os.Environ(), "RUSH_DATABASE_URL="+r.DB.URL(store.RoleApp), "RUSH_PROVIDER_URL="+r.provider.URL, "RUSH_CALLBACK_SECRET="+strings.Repeat("c", 40)))
	}}
	server := httptest.NewServer(h.Handler())
	t.Cleanup(func() { server.Close(); h.Close() })
	return server.URL
}

func (r rehearsal) play(t *testing.T, o drill.Options, name string, stop <-chan struct{}) trace.Drill {
	t.Helper()
	o.Service, o.Provider, o.Secret = r.stack.Server.URL, r.provider.URL, harnessSecret
	o.Bookings, o.Payments = r.options.Verifier, r.options.Payments
	if o.Harness == "" {
		o.Harness = r.harness(t)
	}
	if o.Say == nil {
		o.Say = func(string, string, string) {}
	}
	d, err := drill.Run(context.Background(), o, name, stop)
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, d.Explain())
	}
	return d
}

func broken(p []trace.Promise) (ids []string) {
	for _, x := range p {
		if !x.OK {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// Every experiment of the page, F03 F04 F06 F10 F12 and F16, on real services.
// Then its record is falsified in one place at a time, and the promise that is
// about this has to notice.
func TestDrillsKeepTheirPromises(t *testing.T) {
	r := rehearse(t)
	type lies map[string]struct {
		promise string
		tell    func(e *trace.DrillEvidence)
	}
	request := func(e *trace.DrillEvidence, does string, status int) *trace.DrillRequest {
		return &e.Requests[slices.IndexFunc(e.Requests, func(r trace.DrillRequest) bool { return r.Does == does && r.Status == status })]
	}
	money := func(e *trace.DrillEvidence, outcome string) *trace.MoneyRequest {
		return &e.Provider[slices.IndexFunc(e.Provider, func(p trace.MoneyRequest) bool { return p.Outcome == outcome })]
	}
	slowly := func(e *trace.DrillEvidence, does string) { // one after the other
		at := 0.0
		for i := range e.Requests {
			if e.Requests[i].Does == does {
				e.Requests[i].SentMs, e.Requests[i].EndedMs = at, at+1
				at += 2
			}
		}
	}
	everywhere := lies{
		"no order": {"one-order", func(e *trace.DrillEvidence) { e.Seat.(map[string]any)["receipts"] = []any{} }},
		"a second order": {"one-order", func(e *trace.DrillEvidence) {
			seat := e.Seat.(map[string]any)
			seat["receipts"] = append(seat["receipts"].([]any), seat["receipts"].([]any)[0])
		}},
		"no money":    {"paid-once", func(e *trace.DrillEvidence) { money(e, "captured").Outcome = "" }},
		"money twice": {"paid-once", func(e *trace.DrillEvidence) { e.Provider = append(e.Provider, *money(e, "captured")) }},
	}
	for name, c := range map[string]struct {
		lit  []string // who took part, besides buyers, api, database and provider
		lies lies
	}{
		"rivals": {[]string{trace.ByWorker}, lies{
			"one after the other": {"happened", func(e *trace.DrillEvidence) { slowly(e, "hold") }},
			"an unclear answer":   {"told", func(e *trace.DrillEvidence) { request(e, "hold", 409).Status = 500 }},
			"two winners":         {"told", func(e *trace.DrillEvidence) { request(e, "hold", 409).Status = 201 }},
		}},
		"double-click": {[]string{trace.ByWorker}, lies{
			"one after the other": {"happened", func(e *trace.DrillEvidence) { slowly(e, "checkout") }},
			"another checkout":    {"same", func(e *trace.DrillEvidence) { request(e, "checkout", 202).CheckoutID = "chk_other" }},
			"one click failed":    {"same", func(e *trace.DrillEvidence) { request(e, "checkout", 202).Status = 500 }},
		}},
		"late-approval": {[]string{trace.ByWorker}, lies{
			"the approval was in time": {"happened", func(e *trace.DrillEvidence) {
				for i := range e.Provider {
					if at := e.Provider[i].AvailableAt; at != nil {
						early := at.Add(-time.Minute)
						e.Provider[i].AvailableAt = &early
					}
				}
			}},
			"it was never cancelled": {"cancelled", func(e *trace.DrillEvidence) { money(e, "voided").Outcome = "" }},
		}},
		"lost-reply": {[]string{trace.ByWorker}, lies{
			"the answer arrived":   {"happened", func(e *trace.DrillEvidence) { request(e, "checkout", 0).Status = 202 }},
			"a second checkout":    {"same", func(e *trace.DrillEvidence) { request(e, "checkout", 0).CheckoutID = "chk_other" }},
			"the retry was no one": {"same", func(e *trace.DrillEvidence) { request(e, "checkout", 202).Replayed = false }},
		}},
		"worker-restart": {[]string{trace.BySpare, trace.ByHarness}, lies{
			"another process died":  {"happened", func(e *trace.DrillEvidence) { e.Ended++ }},
			"nobody took over":      {"taken-over", func(e *trace.DrillEvidence) { e.Attempts = e.Attempts[:1] }},
			"the dead one went on":  {"taken-over", func(e *trace.DrillEvidence) { e.Attempts[1].PID = e.Attempts[0].PID }},
			"it was taken too soon": {"taken-over", func(e *trace.DrillEvidence) { e.Attempts[1].LeasedAt = e.Attempts[0].LeasedAt }},
		}},
		"spectator": {[]string{trace.ByWorker, trace.BySpectator}, lies{
			"nothing was missed": {"happened", func(e *trace.DrillEvidence) { e.Spectator.Missed = 0 }},
			"one change is lost": {"caught-up", func(e *trace.DrillEvidence) { e.Spectator.CaughtUp-- }},
			"one came twice":     {"caught-up", func(e *trace.DrillEvidence) { e.Spectator.Twice++ }},
			"another picture":    {"picture", func(e *trace.DrillEvidence) { e.Spectator.Digest = strings.Repeat("0", 64) }},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := r.play(t, drill.Options{}, name, nil)
			if !d.Kept() {
				t.Fatalf("not as promised:\n%s", d.Explain())
			}
			v, err := verify.Run(context.Background(), r.options.Verifier, r.options.Payments, d.RunID)
			if err != nil || v.Verdict != verify.OneWinner {
				t.Fatalf("%s %+v %v", v.Verdict, failing(v), err)
			}

			// Only who really did something counts as part of it.
			want := append([]string{trace.ByBuyers, trace.ByAPI, trace.ByDatabase, trace.ByProvider}, c.lit...)
			if name == "worker-restart" {
				// The provider also reports to the usual worker, a moment after it
				// has answered. If that is stored first, that worker did take part.
				// The payment itself is never its job.
				if slices.ContainsFunc(d.Evidence.Answers, func(a trace.MoneyAnswer) bool { return a.Source == "callback" }) {
					want = append(want, trace.ByWorker)
				}
				for _, a := range d.Evidence.Attempts {
					if a.Crew != "spare" {
						t.Errorf("the %s crew took up the payment", a.Crew)
					}
				}
			}
			lit := []string{}
			for _, p := range d.Parts {
				if p.Count > 0 {
					lit = append(lit, p.ID)
				}
				if p.Did == "" {
					t.Errorf("nothing is said about %s", p.ID)
				}
			}
			slices.Sort(want)
			slices.Sort(lit)
			if !slices.Equal(lit, want) {
				t.Errorf("%v took part, want %v", lit, want)
			}
			at := 0.0
			for i, step := range d.Steps {
				if !slices.Contains(lit, step.By) || step.Text == "" || step.Seq != i+1 || step.AtMs < at {
					t.Errorf("step %+v after %.1f ms", step, at)
				}
				at = step.AtMs
			}
			if d.ClockErrorMs <= 0 || d.ClockErrorMs > 100 {
				t.Errorf("clocks compared to %.3f ms", d.ClockErrorMs)
			}

			raw, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "sessionToken") || strings.Contains(string(raw), "ses_") || strings.Contains(string(raw), "backendPid") {
				t.Error("the record contains a credential or a server's process number")
			}
			all := lies{}
			for _, group := range []lies{everywhere, c.lies} {
				for what, lie := range group {
					all[what] = lie
				}
			}
			for what, lie := range all {
				var copy trace.Drill
				if err := json.Unmarshal(raw, &copy); err != nil {
					t.Fatal(err)
				}
				lie.tell(&copy.Evidence)
				if judged, err := drill.Judge(copy); err != nil || !slices.Contains(broken(judged), lie.promise) {
					t.Errorf("%s: broken %v, want %s %v", what, broken(judged), lie.promise, err)
				}
			}
			if judged, err := drill.Judge(d); err != nil || !slices.Equal(judged, d.Promises) {
				t.Errorf("judging the same record again gives %+v %v", judged, err)
			}
		})
	}
}

// Stop at every sentence of every experiment. Nothing may stay open: no seat, no
// job, no worker.
func TestStoppedDrillsLeaveNothingBehind(t *testing.T) {
	r := rehearse(t)
	ctx := context.Background()
	check := func(t *testing.T, d trace.Drill, h, reason string) {
		t.Helper()
		if d.Stopped != reason || len(d.Promises) != 0 || d.Kept() {
			t.Errorf("stopped %q with %d promises", d.Stopped, len(d.Promises))
		}
		reader := r.Connect(t, store.RoleVerify)
		var seats, jobs int
		if err := reader.QueryRow(ctx, `SELECT (SELECT count(*) FROM seats WHERE run_id = $1 AND state NOT IN ('AVAILABLE', 'CONFIRMED')),
			(SELECT count(*) FROM jobs WHERE run_id = $1 AND state <> 'DONE')`, d.RunID).Scan(&seats, &jobs); err != nil || seats+jobs != 0 {
			t.Errorf("%d seats and %d jobs are still open %v\n%s", seats, jobs, err, d.Explain())
		}
		if d.Name == "worker-restart" {
			req, _ := http.NewRequest("POST", h+"/worker/kill", nil)
			req.Header.Set(harness.SecretHeader, harnessSecret)
			if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 409 {
				t.Errorf("its worker is still running: %v %v", res, err)
			}
			// After the kill somebody has to finish the payment, and the record has
			// to say where that process came from. These sales share one database, so
			// here the workers may help each other out and their numbers prove nothing.
			dead := false
			for _, x := range d.Steps {
				if x.By == trace.ByHarness {
					dead = x.Mark == trace.MarkFault
				}
			}
			if dead {
				t.Errorf("a worker was killed, and no other one was started\n%s", d.Explain())
			}
		}
	}
	// The page runs one experiment at a time. The small ones do not mind company
	// here, but seven times a hundred new connections in the same moment are more
	// than Windows lets wait at one listener, and it refuses the rest.
	var hundred sync.Mutex
	alone := func(name string) func() {
		if name != "rivals" {
			return func() {}
		}
		hundred.Lock()
		return hundred.Unlock
	}
	for _, spec := range drill.Catalog {
		sentences := 4
		if spec.Name == "worker-restart" {
			sentences = 6
		}
		for at := 1; at <= sentences; at++ {
			t.Run(spec.Name+"/"+string(rune('0'+at)), func(t *testing.T) {
				t.Parallel()
				defer alone(spec.Name)()
				h, stop, said := r.harness(t), make(chan struct{}), 0
				var once sync.Once
				d := r.play(t, drill.Options{Harness: h, Say: func(phase, _, _ string) {
					if said++; said == at || phase == "draining" {
						once.Do(func() { close(stop) })
						time.Sleep(5 * time.Millisecond)
					}
				}}, spec.Name, stop)
				if d.Stopped == "" {
					t.Fatalf("it was over after %d sentences\n%s", said, d.Explain())
				}
				check(t, d, h, "asked")
			})
		}
		t.Run(spec.Name+"/time", func(t *testing.T) {
			t.Parallel()
			defer alone(spec.Name)()
			h := r.harness(t)
			check(t, r.play(t, drill.Options{Harness: h, Limit: time.Millisecond}, spec.Name, nil), h, "time")
		})
	}
}

func TestDrillsOnlyReachThisMachine(t *testing.T) {
	t.Parallel()
	for _, far := range []string{"http://example.com:80", "http://10.0.0.1:8090", "https://127.0.0.1:8090", "http://127.0.0.1.example.com:80", "http://user@127.0.0.1:8090", "http://127.0.0.1:8090/path"} {
		for _, o := range []drill.Options{{Service: far}, {Service: "http://127.0.0.1:1", Provider: far}, {Service: "http://127.0.0.1:1", Provider: "http://127.0.0.1:1", Harness: far}} {
			o.Say = func(phase, _, _ string) { t.Errorf("%s: it began (%s)", far, phase) }
			if _, err := drill.Run(context.Background(), o, "worker-restart", nil); err == nil {
				t.Errorf("%+v was accepted", o)
			}
		}
	}
}

// The spare worker and the one that serves everybody else never touch each
// other's sales.
func TestCrewsDoNotShareJobs(t *testing.T) {
	t.Parallel()
	s, _ := quietStack(t)
	ctx := context.Background()
	house, spare := &booking.Service{Pool: s.booking.Pool}, &booking.Service{Pool: s.booking.Pool, Crew: "spare"}
	for i, w := range []*booking.Service{house, spare} {
		if err := w.Register(ctx, []string{"wrk_house", "wrk_spare"}[i], i+1); err != nil {
			t.Fatal(err)
		}
	}
	want := map[*booking.Service]string{}
	for preset, w := range map[string]*booking.Service{"duel": house, "worker-restart": spare} {
		run, buyers := s.newRun(t, load(t, preset))
		s.buy(t, run, buyers[0], "C-07")
		want[w] = run
	}
	for w, run := range want {
		jobs, err := w.Lease(ctx, map[*booking.Service]string{house: "wrk_house", spare: "wrk_spare"}[w], 10, time.Minute)
		if err != nil || len(jobs) != 1 || jobs[0].RunID != run {
			t.Errorf("crew %q got %+v, want one job of %s %v", w.Crew, jobs, run, err)
		}
	}
}

// The buttons: one experiment at a time however often somebody clicks, a pause
// afterwards, a stop, and nothing but a name to choose.
func TestDrillButtons(t *testing.T) {
	r := rehearse(t)
	life, end := context.WithCancel(context.Background())
	defer end()
	serve := func(change func(*httpapi.Options)) string {
		server := httptest.NewUnstartedServer(nil)
		o := r.options
		o.SelfURL, o.PaymentControl, o.Life = "http://"+server.Listener.Addr().String(), r.provider.URL, life
		change(&o)
		server.Config.Handler = httpapi.New(o)
		server.Start()
		t.Cleanup(server.Close)
		return o.SelfURL
	}
	self := serve(func(o *httpapi.Options) { o.Harness, o.HarnessSecret = r.harness(t), harnessSecret })
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	ask := func(method, path, body string) reply {
		req, _ := http.NewRequest(method, self+path, strings.NewReader(body))
		res, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return reply{}
		}
		defer res.Body.Close()
		out := reply{status: res.StatusCode, after: res.Header.Get("Retry-After")}
		if err := json.NewDecoder(res.Body).Decode(&out.body); err != nil {
			t.Error(err)
		}
		return out
	}
	over := func() reply {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if v := ask("GET", "/local/drills", ""); v.str("state") == "done" || v.str("state") == "failed" || time.Now().After(deadline) {
				if v.str("state") != "done" {
					t.Fatalf("%+v", v)
				}
				return v
			}
		}
	}
	for _, method := range []string{"POST", "DELETE"} {
		if v := ask(method, "/local/drills", `{"name":"rivals"}`); v.status != 401 {
			t.Fatalf("%s without a control session: %+v", method, v)
		}
	}
	ask("POST", "/local/session", "")
	for body, status := range map[string]int{`{"name":"release"}`: 422, `{"name":""}`: 422, `{"name":"../rivals"}`: 422, `{"name":"rivals","url":"http://example.com"}`: 400,
		`{"name":"rivals","buyers":100000}`: 400, `{"name":"worker-restart","pid":4}`: 400} {
		if v := ask("POST", "/local/drills", body); v.status != status {
			t.Errorf("%s: %+v", body, v)
		}
	}
	if v := ask("GET", "/local/drills", ""); v.str("state") != "idle" || len(v.body["missing"].(map[string]any)) != 0 {
		t.Fatalf("%+v", v)
	}
	if v := ask("GET", "/local/drills/catalog", ""); len(v.body["drills"].([]any)) != 6 {
		t.Errorf("%+v", v)
	}

	// Twenty clicks at once.
	before := 0
	count := func() (n int) {
		if err := r.Connect(t, store.RoleVerify).QueryRow(context.Background(), `SELECT count(*) FROM runs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before = count()
	statuses := make([]int, 20)
	var clicking sync.WaitGroup
	for i := range statuses {
		clicking.Go(func() { statuses[i] = ask("POST", "/local/drills", `{"name":"spectator"}`).status })
	}
	clicking.Wait()
	slices.Sort(statuses)
	if statuses[0] != 202 || statuses[1] != 409 || statuses[19] != 409 {
		t.Errorf("twenty clicks were answered %v", statuses)
	}
	for _, path := range []string{"/local/audience", "/local/scenarios"} {
		if v := ask("POST", path, map[string]string{"/local/audience": `{"preset":"smoke"}`, "/local/scenarios": `{"name":"duel"}`}[path]); v.status != 409 {
			t.Errorf("%s in the middle of it: %+v", path, v)
		}
	}
	done := over()
	if made := count() - before; made != 1 {
		t.Errorf("twenty clicks made %d runs", made)
	}
	if v := ask("POST", "/local/drills", `{"name":"rivals"}`); v.status != 429 || v.after == "" {
		t.Errorf("right after the last one: %+v", v)
	}
	stored := ask("GET", "/v1/runs/"+done.str("runId")+"/report", "")
	if stored.status != 200 || stored.body["report"].(map[string]any)["verdict"] != verify.OneWinner || stored.body["trace"].(map[string]any)["kind"] != "rush.drill" {
		t.Errorf("%+v", stored)
	}

	// Stop, also twice, and with nothing running.
	time.Sleep(1100 * time.Millisecond)
	if v := ask("POST", "/local/drills", `{"name":"worker-restart"}`); v.status != 202 {
		t.Fatalf("%+v", v)
	}
	for v := ask("GET", "/local/drills", ""); v.str("state") != "running"; v = ask("GET", "/local/drills", "") {
		time.Sleep(5 * time.Millisecond)
	}
	for range 3 {
		if v := ask("DELETE", "/local/drills", ""); v.status != 202 {
			t.Errorf("%+v", v)
		}
	}
	stopped := ask("GET", "/v1/runs/"+over().str("runId")+"/report", "")
	if tr := stopped.body["trace"].(map[string]any); tr["stopped"] != "asked" || len(tr["promises"].([]any)) != 0 {
		t.Errorf("%v %v", tr["stopped"], tr["promises"])
	}
	if v := ask("DELETE", "/local/drills", ""); v.status != 202 || v.str("state") != "done" {
		t.Errorf("stopping nothing: %+v", v)
	}

	// Without the optional programs only what needs them is off, and says why.
	for _, c := range []struct {
		change func(*httpapi.Options)
		off    []string
	}{{func(*httpapi.Options) {}, []string{"worker-restart"}},
		{func(o *httpapi.Options) { o.PaymentControl = "" }, []string{"late-approval", "spectator", "worker-restart"}}} {
		self = serve(c.change)
		ask("POST", "/local/session", "")
		off := []string{}
		for name := range ask("GET", "/local/drills", "").body["missing"].(map[string]any) {
			off = append(off, name)
			if v := ask("POST", "/local/drills", `{"name":"`+name+`"}`); v.status != 503 {
				t.Errorf("%s: %+v", name, v)
			}
		}
		if slices.Sort(off); !slices.Equal(off, c.off) {
			t.Errorf("off are %v, want %v", off, c.off)
		}
	}
}
