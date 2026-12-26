package audience

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/cookiejar"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"rush/internal/build"
	"rush/internal/local"
	"rush/internal/manifest"
	"rush/internal/mono"
	"rush/internal/trace"
)

// Status is what a watcher sees while a run is under way.
type Status struct {
	Phase   string     `json:"phase"` // preparing, running or draining
	RunID   string     `json:"runId,omitempty"`
	Planned int        `json:"planned"`
	Now     trace.Tick `json:"now"`
}

type Options struct {
	Service  string // both must be on this machine, there is no way to allow others
	Provider string
	Manifest manifest.Manifest
	// Heavy has to be set for a crowd that can slow the whole computer down.
	Heavy bool
	// Stop is the kill switch. Closing it ends the run.
	Stop     <-chan struct{}
	Progress func(Status)
}

// drainTime is how long requests that are already out may take once the run is
// stopping. Cutting them off would leave their outcome unknown.
const drainTime = 10 * time.Second

type run struct {
	ctx         context.Context // carries requests, outlives halt
	halt        chan struct{}   // closed when nobody may take another step
	wire, sweep *wire
	at          string // path of this run
	started     time.Duration
	place       [places]atomic.Int64
	arrived     atomic.Int64
	active      atomic.Int64
	called      atomic.Int64
	lost        atomic.Int64
}

func (r *run) since() int64 { return (mono.Now() - r.started).Milliseconds() }

func (r *run) tick() trace.Tick {
	return trace.Tick{AtMs: r.since(), Arrived: int(r.arrived.Load()), Waiting: int(r.place[waiting].Load()), Shopping: int(r.place[shopping].Load()),
		Booked: int(r.place[booked].Load()), Gone: int(r.place[gone].Load())}
}

// Run sends the manifest's crowd to the service and records what became of
// everybody. It returns a journal even when the run was stopped. Only a run
// that could not begin is an error.
func Run(ctx context.Context, o Options) (j trace.Audience, err error) {
	m := o.Manifest
	service, err := local.Target(o.Service)
	if err != nil {
		return j, err
	}
	provider, err := local.Target(o.Provider)
	if err != nil {
		return j, fmt.Errorf("payment provider: %w", err)
	}
	if m.Clients == nil || m.Queue == nil {
		return j, fmt.Errorf("%s is not a crowd", m.ID)
	}
	say := func(s Status) {
		if o.Progress != nil {
			s.Planned = len(m.Buyers)
			o.Progress(s)
		}
	}
	say(Status{Phase: "preparing"})
	if err := Preflight(m, o.Heavy); err != nil {
		return j, err
	}
	requests, cut := context.WithCancel(ctx)
	defer cut()
	r := &run{ctx: requests, halt: make(chan struct{}), wire: newWire(service, m.Clients.Connections), sweep: newWire(service, 8)}
	defer r.wire.close()
	defer r.sweep.close()
	payments := newWire(provider, 8)
	defer payments.close()

	tokens, postgres, err := r.prepare(ctx, m, payments)
	if err != nil {
		return j, err
	}
	runID := r.at[len("/v1/runs/"):]
	limits := trace.Limits{Shopping: m.Queue.Slots, Waiting: m.Queue.WaitingLimit, Actors: m.Clients.MaxActors, Connections: m.Clients.Connections,
		ArrivalsMs: m.Buyers[len(m.Buyers)-1].ArrivesMs, DeadlineMs: m.MaxRun().Milliseconds()}
	j = trace.Audience{Schema: 1, Kind: "rush.audience", Source: trace.Measured, RunID: runID, Event: m.Event, Venue: m.Venue,
		RecordedAt: time.Now().UTC(), Revision: build.Revision, Manifest: trace.ManifestRef{ID: m.ID, SHA256: m.SHA256, Seed: m.Seed},
		Environment: trace.Environment{OS: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), Go: runtime.Version(), PostgreSQL: postgres,
			Topology: "clients, API, payment worker, synthetic provider and database on one machine"},
		Capacity: len(m.Seats), Limits: limits}

	// From here on the run has a clock, a deadline and a kill switch.
	r.started = mono.Now()
	deadline := time.NewTimer(m.MaxRun())
	defer deadline.Stop()
	ended := make(chan struct{})
	var stopped *trace.Stopped
	var halting sync.WaitGroup
	halting.Go(func() {
		reason := ""
		select {
		case <-ended:
			return
		case <-o.Stop:
			reason = "stopped"
		case <-ctx.Done():
			reason = "stopped"
		case <-deadline.C:
			reason = "deadline"
		}
		stopped = &trace.Stopped{Reason: reason, AtMs: r.since()}
		close(r.halt)
		select { // requests that are out may still come back
		case <-ended:
		case <-time.After(drainTime):
			cut()
		}
	})
	halting.Go(func() {
		for {
			j.Timeline = append(j.Timeline, r.tick())
			phase := "running"
			select {
			case <-r.halt:
				phase = "draining"
			default:
			}
			say(Status{Phase: phase, RunID: runID, Now: j.Timeline[len(j.Timeline)-1]})
			select {
			case <-ended:
				j.Timeline = append(j.Timeline, r.tick())
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	})
	actors, late, peak := r.admitAll(m, tokens)
	close(ended)
	halting.Wait()

	j.ElapsedMs, j.Stopped = r.since(), stopped
	j.Latency = r.wire.latency()
	j.Traffic = trace.Traffic{Requests: int(r.wire.requests.Load()), LostReplies: int(r.lost.Load()), Called: int(r.called.Load()), PeakInFlight: int(r.wire.peak.Load()),
		PeakActors: peak, Opened: int(r.wire.opened.Load()), LateStartMs: ms(late), PerSecond: math.Round(10*float64(r.wire.requests.Load())/max(float64(j.ElapsedMs)/1000, 0.001)) / 10}
	count(&j, actors)
	return j, r.cleanUp(ctx, &j, actors)
}

// prepare makes sure everything answers, creates the run, and tells the payment
// service how to treat each buyer. All of that is fixed before anybody arrives.
func (r *run) prepare(ctx context.Context, m manifest.Manifest, payments *wire) (tokens map[string]string, postgres string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	must := func(w *wire, q request, into any, status int) error {
		got, err := w.send(ctx, q, into)
		if err == nil && got.Status != status {
			err = fmt.Errorf("%s %s answered %d %s", q.method, q.path, got.Status, got.Code)
		}
		return err
	}
	control := r.sweep
	control.client.Jar, _ = cookiejar.New(nil)
	var ready struct {
		PostgreSQL string `json:"postgresql"`
	}
	var created struct {
		RunID          string `json:"runId"`
		ManifestSHA256 string `json:"manifestSha256"`
		Buyers         []struct {
			BuyerID string `json:"buyerId"`
			Token   string `json:"sessionToken"`
		} `json:"buyers"`
	}
	if err := errors.Join(must(control, request{"prepare", "GET", "/health/ready", nil, nil}, &ready, 200),
		must(payments, request{"prepare", "GET", "/health/ready", nil, nil}, nil, 200)); err != nil {
		return nil, "", fmt.Errorf("not everything is running: %w", err)
	}
	if err := must(control, request{"prepare", "POST", "/local/session", nil, nil}, nil, 200); err != nil {
		return nil, "", err
	}
	if err := must(control, request{"prepare", "POST", "/v1/runs", nil, map[string]string{"preset": m.ID}}, &created, 201); err != nil {
		return nil, "", err
	}
	if created.ManifestSHA256 != m.SHA256 || len(created.Buyers) != len(m.Buyers) {
		return nil, "", errors.New("the service loaded a different manifest, rebuild both programs")
	}
	r.at = "/v1/runs/" + created.RunID
	tokens = map[string]string{}
	for _, b := range created.Buyers {
		tokens[b.BuyerID] = b.Token
	}
	for _, b := range m.Buyers {
		if b.Payment == "" {
			continue
		}
		path := "/test/runs/" + created.RunID + "/buyers/" + b.BuyerID + "/scenario"
		if err := must(payments, request{"prepare", "PUT", path, nil, map[string]string{"name": b.Payment}}, nil, 200); err != nil {
			return nil, "", err
		}
	}
	return tokens, ready.PostgreSQL, nil
}

// admitAll starts every buyer at their planned time, whether or not the service
// keeps up. When too many are under way already, the next one is dropped and
// counted. Nobody is made to wait quietly.
func (r *run) admitAll(m manifest.Manifest, tokens map[string]string) (actors []*actor, late time.Duration, peak int) {
	var wg sync.WaitGroup
	timer := time.NewTimer(0)
	defer timer.Stop()
	for _, b := range m.Buyers {
		a := &actor{Buyer: b, run: r, token: tokens[b.BuyerID],
			seen: trace.Actor{BuyerID: b.BuyerID, Name: b.Name, Plan: b.Plan, PlannedMs: b.ArrivesMs, Outcome: trace.NeverStarted}}
		actors = append(actors, a)
		planned := r.started + time.Duration(b.ArrivesMs)*time.Millisecond
		timer.Reset(planned - mono.Now())
		select {
		case <-r.halt:
			continue
		case <-timer.C:
		}
		select { // both may have been ready
		case <-r.halt:
			continue
		default:
		}
		if int(r.active.Load()) >= m.Clients.MaxActors {
			a.seen.Outcome = trace.Dropped
			continue
		}
		late = max(late, mono.Now()-planned)
		peak = max(peak, int(r.active.Add(1)))
		r.arrived.Add(1)
		r.place[outside].Add(1)
		wg.Go(func() {
			defer r.active.Add(-1)
			a.live()
		})
	}
	wg.Wait()
	return actors, late, peak
}

func (a *actor) live() {
	a.seen.StartedMs = a.run.since()
	a.giveUp = time.Now().Add(time.Duration(a.PatienceMs) * time.Millisecond)
	outcome, err := a.visit()
	a.seen.EndedMs = a.run.since()
	if err != nil {
		outcome, a.seen.Detail = trace.Failed, err.Error()
		select {
		case <-a.run.halt: // whatever went wrong after that is part of stopping
			outcome = trace.Interrupted
		default:
		}
	}
	a.seen.Outcome = outcome
	switch outcome {
	case trace.Booked:
		a.goTo(booked)
	case trace.Interrupted: // still where they were, nobody saw them leave
	default:
		a.goTo(gone)
	}
}

func count(j *trace.Audience, actors []*actor) {
	t := trace.Totals{Planned: len(actors), Outcomes: map[string]int{}}
	for _, a := range actors {
		t.Outcomes[a.seen.Outcome]++
		j.Traffic.Retries += a.seen.Retries
		switch a.seen.Outcome {
		case trace.NeverStarted:
			t.NeverStarted++
		case trace.Dropped:
			t.Dropped++
		case trace.Interrupted:
			t.Interrupted++
			t.Started++
		default:
			t.Finished++
			t.Started++
		}
		j.Actors = append(j.Actors, a.seen)
	}
	j.Totals = t
}

// cleanUp notes what a stopped run left open, before giving anything back.
func (r *run) cleanUp(ctx context.Context, j *trace.Audience, actors []*actor) error {
	if j.Stopped == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	s := j.Stopped
	s.NeverStarted, s.Interrupted = j.Totals.NeverStarted, j.Totals.Interrupted
	var line struct {
		Waiting  int `json:"waiting"`
		Admitted int `json:"admitted"`
	}
	var seats struct {
		Held           int `json:"held"`
		PaymentPending int `json:"paymentPending"`
	}
	for path, into := range map[string]any{r.at + "/admissions": &line, r.at: &seats} {
		if got, err := r.sweep.send(ctx, request{"tidy", http.MethodGet, path, nil, nil}, into); err != nil {
			return fmt.Errorf("what is still open is unknown: %w", err)
		} else if got.Status != 200 {
			return fmt.Errorf("what is still open is unknown: %s answered %d %s", path, got.Status, got.Code)
		}
	}
	s.Waiting, s.Shopping, s.Held, s.Paying = line.Waiting, line.Admitted, seats.Held, seats.PaymentPending
	back := make(chan int)
	open := 0
	for _, a := range actors {
		if a.seen.Outcome == trace.Interrupted {
			open++
			go func() { back <- a.tidy(ctx) }()
		}
	}
	for range open {
		s.GivenBack += <-back
	}
	return nil
}
