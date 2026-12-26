package drill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"rush/internal/build"
	"rush/internal/harness"
	"rush/internal/local"
	"rush/internal/manifest"
	"rush/internal/mono"
	"rush/internal/trace"
	"rush/internal/verify"
)

type Options struct {
	Service  string // this machine's booking service
	Provider string // the synthetic payment provider's test controls
	Harness  string // the program that may end a worker, empty when there is none
	Secret   string // for the harness
	// Read-only, for the evidence.
	Bookings, Payments verify.Beginner
	Limit              time.Duration // when it should be shorter than the catalog says
	// Say reports progress: the phase, the run and one sentence.
	Say func(phase, runID, doing string)
}

var errStopped = errors.New("stopped")

// cleanUp is how long finishing or giving back what has begun may take.
const cleanUp = 25 * time.Second

type buyer struct {
	trace.Buyer
	token  string
	client *http.Client
}

// stage is one run of one drill.
type stage struct {
	Options
	spec    Spec
	m       manifest.Manifest
	run     string
	base    string // of the run
	seat    string
	control *http.Client
	buyers  []*buyer
	origin  time.Duration
	acting  context.Context // over when somebody presses stop or the time is up

	mu        sync.Mutex
	requests  []trace.DrillRequest
	marks     []trace.DrillStep
	holds     map[string]*buyer // not paid for and not given back yet
	checkouts []string
	worker    int // the spare worker that is running now
	killed    int
	spectator *trace.Watching
	delivered int
}

func (s *stage) now() float64 { return float64((mono.Now() - s.origin).Microseconds()) / 1000 }

func (s *stage) say(doing string) { s.Say("running", s.run, doing) }

// mark notes something the experiment did itself. Everything else is read from
// the databases afterwards.
func (s *stage) mark(m trace.DrillStep) {
	if m.AtMs == 0 {
		m.AtMs = s.now()
	}
	m.Clock = "client"
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks = append(s.marks, m)
}

// Run performs one drill. Closing stop ends it early. Whatever was begun is
// then finished or given back before it returns, so nothing is left behind.
func Run(ctx context.Context, o Options, name string, stop <-chan struct{}) (d trace.Drill, err error) {
	spec, ok := Find(name)
	if !ok {
		return d, errors.New("there is no such drill")
	}
	needProvider, needHarness := spec.Needs()
	if err := errors.Join(address("the service", o.Service, true), address("the provider", o.Provider, needProvider), address("the harness", o.Harness, needHarness)); err != nil {
		return d, err
	}
	m, err := manifest.Load(spec.Preset)
	if err != nil {
		return d, err
	}
	s := &stage{Options: o, spec: spec, m: m, seat: m.Seats[0], control: local.Client(2, 10*time.Second), origin: mono.Now(), holds: map[string]*buyer{}}
	defer s.control.CloseIdleConnections()
	d = trace.Drill{Schema: 1, Kind: "rush.drill", Source: trace.Measured, Name: name, SeatID: s.seat, Event: m.Event, Venue: m.Venue,
		RecordedAt: time.Now().UTC(), Revision: build.Revision, Manifest: trace.ManifestRef{ID: m.ID, SHA256: m.SHA256, Seed: m.Seed}, Buyers: []trace.Buyer{}, Promises: []trace.Promise{}}

	limit := spec.limit()
	if o.Limit > 0 {
		limit = min(limit, o.Limit)
	}
	acting, end := context.WithTimeoutCause(ctx, limit, context.DeadlineExceeded)
	defer end()
	s.acting = acting
	over := make(chan struct{})
	defer close(over)
	go func() {
		select {
		case <-stop:
			end()
		case <-over:
		}
	}()

	s.Say("preparing", "", "Making a fresh sale with one seat.")
	if err := s.open(ctx, &d); err != nil {
		return d, err
	}
	d.RunID = s.run
	defer func() {
		for _, b := range s.buyers {
			b.client.CloseIdleConnections()
		}
	}()
	s.origin = mono.Now()
	err = scripts[name](s)
	if acting.Err() != nil {
		// Whatever the script says now, it was cut short.
		d.Stopped, err = "asked", nil
		if errors.Is(context.Cause(acting), context.DeadlineExceeded) {
			d.Stopped = "time"
		}
	}
	tidy, done := context.WithTimeout(context.WithoutCancel(ctx), cleanUp)
	defer done()
	s.Say("draining", s.run, "Waiting until nothing is open any more.")
	if left := s.tidy(tidy); left != nil {
		return d, errors.Join(err, left)
	}
	if err != nil {
		return d, err
	}
	d.TookMs = int64(s.now())
	s.Say("checking", s.run, "Reading what every program wrote down.")
	return d, s.report(tidy, &d)
}

func address(who, base string, needed bool) error {
	if base == "" && !needed {
		return nil
	}
	if _, err := local.Target(base); err != nil {
		return fmt.Errorf("%s: %w", who, err)
	}
	return nil
}

// open makes a run of its own, so an earlier drill cannot get in the way.
func (s *stage) open(ctx context.Context, d *trace.Drill) error {
	s.control.Jar, _ = cookiejar.New(nil)
	if err := s.ask(ctx, "POST", s.Service+"/local/session", nil, nil, 200); err != nil {
		return err
	}
	var made struct {
		RunID          string `json:"runId"`
		ManifestSHA256 string `json:"manifestSha256"`
		Buyers         []struct {
			trace.Buyer
			Token string `json:"sessionToken"`
		} `json:"buyers"`
	}
	if err := s.ask(ctx, "POST", s.Service+"/v1/runs", map[string]string{"preset": s.m.ID}, &made, 201); err != nil {
		return err
	}
	if made.ManifestSHA256 != s.m.SHA256 {
		return errors.New("the service loaded a different manifest, rebuild both programs")
	}
	var ready struct {
		PostgreSQL string `json:"postgresql"`
	}
	if err := s.ask(ctx, "GET", s.Service+"/health/ready", nil, &ready, 200); err != nil {
		return err
	}
	d.Environment = trace.Environment{OS: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), Go: runtime.Version(),
		PostgreSQL: ready.PostgreSQL, Topology: "clients and every service on one machine"}
	s.run, s.base = made.RunID, s.Service+"/v1/runs/"+made.RunID
	for _, b := range made.Buyers {
		s.buyers = append(s.buyers, &buyer{Buyer: b.Buyer, token: b.Token, client: local.Client(1, 10*time.Second)})
		d.Buyers = append(d.Buyers, b.Buyer)
	}
	return nil
}

// ask is a request of the experiment itself, not of a buyer.
func (s *stage) ask(ctx context.Context, method, to string, body, into any, want int) error {
	status, _, err := send(ctx, s.control, method, to, nil, body, into)
	if err == nil && status != want {
		err = fmt.Errorf("%s %s answered %d", method, to, status)
	}
	return err
}

func send(ctx context.Context, c *http.Client, method, to string, header map[string]string, body, into any) (int, http.Header, error) {
	var content io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		content = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, to, content)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err == nil && into != nil && len(raw) > 0 {
		err = json.Unmarshal(raw, into)
	}
	return res.StatusCode, res.Header, err
}

// answer is what a buyer hears back about a claim or a checkout.
type answer struct {
	Status          int       `json:"-"`
	Replayed        bool      `json:"-"`
	Code            string    `json:"code"`
	RequestID       string    `json:"requestId"`
	HoldID          string    `json:"holdId"`
	CheckoutID      string    `json:"checkoutId"`
	PaymentDeadline time.Time `json:"paymentDeadline"`
}

// command sends one booking command. A request that is out always gets to hear
// its answer, even after stop: only a client that listens knows what it holds.
func (s *stage) command(b *buyer, does, path, key string, body any) (a answer, err error) {
	return s.commandOver(b.client, b, does, path, key, body)
}

func (s *stage) commandOver(c *http.Client, b *buyer, does, path, key string, body any) (a answer, err error) {
	r := trace.DrillRequest{Buyer: b.Name, Does: does, Key: key, SentMs: s.now()}
	status, header, err := send(context.WithoutCancel(s.acting), c, "POST", s.base+path,
		map[string]string{"Authorization": "Bearer " + b.token, "Idempotency-Key": key}, body, &a)
	a.Status, a.Replayed = status, header.Get("Idempotent-Replayed") == "true"
	r.EndedMs, r.Status, r.Code, r.RequestID, r.Replayed, r.CheckoutID = s.now(), status, a.Code, a.RequestID, a.Replayed, a.CheckoutID
	if r.RequestID == "" {
		r.RequestID = header.Get("X-Request-Id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r)
	if err != nil {
		return a, fmt.Errorf("%s of %s: %w", does, b.Name, err)
	}
	switch {
	case does == "hold" && status == 201:
		s.holds[a.HoldID] = b
	case does == "checkout" && status == 202:
		delete(s.holds, strings.Split(path, "/")[2]) // being paid for now
		if !slices.Contains(s.checkouts, a.CheckoutID) {
			s.checkouts = append(s.checkouts, a.CheckoutID)
		}
	}
	return a, nil
}

func (s *stage) hold(b *buyer) (answer, error) {
	return s.command(b, "hold", "/holds", "drill-hold-"+b.BuyerID, map[string]string{"seatId": s.seat})
}

func (s *stage) pay(b *buyer, hold string) (answer, error) {
	a, err := s.command(b, "checkout", "/holds/"+hold+"/checkout", "drill-pay-"+b.BuyerID, nil)
	if err == nil && a.Status != 202 {
		err = fmt.Errorf("the checkout of %s was answered %d %s", b.Name, a.Status, a.Code)
	}
	return a, err
}

// take claims the seat for a buyer who has to get it.
func (s *stage) take(b *buyer) (string, error) {
	a, err := s.hold(b)
	if err == nil && a.Status != 201 {
		err = fmt.Errorf("the claim of %s was answered %d %s", b.Name, a.Status, a.Code)
	}
	if err != nil {
		return "", err
	}
	return a.HoldID, s.acting.Err()
}

// until waits for something to become true, for as long as the drill may act.
func (s *stage) until(ctx context.Context, what string, true func() (bool, error)) error {
	for {
		if ok, err := true(); ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting until %s: %w", what, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type outcome struct {
	Status     string `json:"status"`
	Settlement string `json:"settlement"`
	OrderID    string `json:"orderId"`
}

func (o outcome) over() bool { return o.Status != "pending" && o.Settlement != "open" }

func (s *stage) outcome(ctx context.Context, checkout string) (o outcome, err error) {
	err = s.ask(ctx, "GET", s.base+"/checkouts/"+checkout, nil, &o, 200)
	return o, err
}

// settled waits until a payment is over, for the seat and for the money.
func (s *stage) settled(ctx context.Context, checkout string) (o outcome, err error) {
	err = s.until(ctx, "the payment is over", func() (bool, error) {
		o, err = s.outcome(ctx, checkout)
		return err == nil && o.over(), err
	})
	return o, err
}

func (s *stage) seatState(ctx context.Context) (string, error) {
	var v struct {
		State string `json:"state"`
	}
	err := s.ask(ctx, "GET", s.base+"/seats/"+s.seat, nil, &v, 200)
	return v.State, err
}

// treat tells the synthetic provider how to behave towards one buyer.
func (s *stage) treat(b *buyer, scenario string) error {
	return s.ask(context.WithoutCancel(s.acting), "PUT", s.Provider+"/test/runs/"+url.PathEscape(s.run)+"/buyers/"+url.PathEscape(b.BuyerID)+"/scenario",
		map[string]string{"name": scenario}, nil, 200)
}

// spare tells the harness to start its worker, kill it or let it go.
func (s *stage) spare(path string) (pid int, err error) {
	var v struct {
		PID     int    `json:"pid"`
		Message string `json:"message"`
	}
	status, _, err := send(context.WithoutCancel(s.acting), s.control, "POST", s.Harness+path, map[string]string{harness.SecretHeader: s.Secret}, nil, &v)
	if err == nil && status != 200 {
		err = fmt.Errorf("the harness answered %d: %s", status, v.Message)
	}
	return v.PID, err
}

// tidy gives back what nobody pays for and waits for what is being paid for.
func (s *stage) tidy(ctx context.Context) error {
	var problems []error
	for hold, b := range s.holds {
		_, err := s.command(b, "cancel", "/holds/"+hold+"/cancel", "drill-back-"+b.BuyerID, nil)
		problems = append(problems, err)
	}
	if s.m.Crew == "spare" && s.worker == 0 && len(s.checkouts) > 0 {
		// Nobody else will finish this payment.
		pid, err := s.spare("/worker")
		problems = append(problems, err)
		s.worker = pid
		if err == nil {
			s.mark(trace.DrillStep{By: trace.ByHarness, Text: "The harness starts another worker", PID: pid, Mark: trace.MarkStart})
		}
	}
	for _, c := range s.checkouts {
		_, err := s.settled(ctx, c)
		problems = append(problems, err)
	}
	if s.worker != 0 {
		_, err := s.spare("/worker/release")
		problems = append(problems, err)
		s.worker = 0
	}
	return errors.Join(problems...)
}

func names(buyers []trace.Buyer) map[string]string {
	out := map[string]string{}
	for _, b := range buyers {
		out[b.BuyerID] = b.Name
	}
	return out
}

// kindOf is the last part of a payment key: authorize, capture or void.
func kindOf(operation string) string { return operation[strings.LastIndexByte(operation, ':')+1:] }
