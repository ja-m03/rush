package race

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"runtime"
	"slices"
	"sync"
	"time"

	"rush/internal/build"
	"rush/internal/local"
	"rush/internal/manifest"
	"rush/internal/trace"
)

type ticket struct {
	Ticket int64  `json:"ticket"`
	State  string `json:"state"`
	Code   string `json:"code"`
}

type claim struct {
	HoldID    string    `json:"holdId"`
	DecidedAt time.Time `json:"decidedAt"`
}

// person is one client of the waiting room, with a plan from the manifest.
type person struct {
	manifest.Buyer
	headers map[string]string
	client  *http.Client
	order   string // what this client was told
	moments []stamped
}

type stamped struct {
	at   time.Time
	kind string
}

func (p *person) note(kind string) { p.moments = append(p.moments, stamped{time.Now(), kind}) }

// Crowd sends the manifest's buyers to a run with a waiting room over HTTP and
// records what became of each.
func Crowd(ctx context.Context, base string, m manifest.Manifest) (t trace.Room, err error) {
	target, err := local.Target(base)
	if err != nil {
		return t, err
	}
	if m.Queue == nil {
		return t, errors.New("this preset has no waiting room")
	}
	ctx, cancel := context.WithTimeout(ctx, m.MaxRun())
	defer cancel()
	control := newClient()
	defer control.CloseIdleConnections()
	control.Jar, _ = cookiejar.New(nil)
	if _, err := call(ctx, control, "POST", target.String()+"/local/session", nil, nil, nil, 200); err != nil {
		return t, err
	}
	var created struct {
		RunID          string `json:"runId"`
		ManifestSHA256 string `json:"manifestSha256"`
		Buyers         []struct {
			trace.Buyer
			Token string `json:"sessionToken"`
		} `json:"buyers"`
	}
	if _, err := call(ctx, control, "POST", target.String()+"/v1/runs", nil, map[string]string{"preset": m.ID}, &created, 201); err != nil {
		return t, err
	}
	if created.ManifestSHA256 != m.SHA256 {
		return t, errors.New("the service loaded a different manifest, rebuild both programs")
	}
	runURL := target.String() + "/v1/runs/" + created.RunID
	t = trace.Room{Schema: 1, Kind: "rush.waiting-room", Source: trace.Measured, RunID: created.RunID, Event: m.Event, Venue: m.Venue,
		RecordedAt: time.Now().UTC(), Revision: build.Revision, Manifest: trace.ManifestRef{ID: m.ID, SHA256: m.SHA256, Seed: m.Seed},
		Slots: m.Queue.Slots, Limit: m.Queue.WaitingLimit, TurnMs: m.Queue.GrantTTLMs, Seats: m.Seats, Sales: []trace.Sale{}, Moments: []trace.Moment{}}

	people := make([]*person, len(m.Buyers))
	errs := make([]error, len(m.Buyers))
	start := time.Now()
	var wg sync.WaitGroup
	for i, b := range m.Buyers {
		people[i] = &person{Buyer: b, client: newClient(), headers: map[string]string{"Authorization": "Bearer " + created.Buyers[i].Token}}
		defer people[i].client.CloseIdleConnections()
		t.Buyers = append(t.Buyers, created.Buyers[i].Buyer)
		wg.Go(func() {
			if err := sleepUntil(ctx, start.Add(time.Duration(b.ArrivesMs)*time.Millisecond)); err != nil {
				errs[i] = err
				return
			}
			if err := people[i].visit(ctx, runURL, m); err != nil {
				errs[i] = fmt.Errorf("%s: %w", b.Name, err)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return t, err
	}
	return t, record(ctx, control, &t, people, runURL)
}

func sleepUntil(ctx context.Context, at time.Time) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(at)):
		return nil
	}
}

func (p *person) with(key string) map[string]string {
	h := map[string]string{"Idempotency-Key": key + ":" + p.BuyerID}
	for k, v := range p.headers {
		h[k] = v
	}
	return h
}

// visit is one buyer's whole evening.
func (p *person) visit(ctx context.Context, runURL string, m manifest.Manifest) error {
	line := runURL + "/admissions"
	var mine ticket
	for {
		mine = ticket{}
		status, err := call(ctx, p.client, "POST", line, p.with("join"), nil, &mine, 201, 409, 429)
		if err != nil {
			return err
		}
		if status == 201 {
			break
		}
		if status == 409 {
			p.note("sold_out.at_door")
			return nil
		}
		p.note("line.full")
		if err := sleepUntil(ctx, time.Now().Add(time.Second)); err != nil { // as Retry-After asks
			return err
		}
	}
	// Asking again must lead to the same place.
	var again ticket
	if _, err := call(ctx, p.client, "POST", line, p.with("join"), nil, &again, 200); err != nil {
		return err
	}
	if again.Ticket != mine.Ticket {
		return fmt.Errorf("asked twice and got tickets %d and %d", mine.Ticket, again.Ticket)
	}
	switch p.Plan {
	case "skip": // goes straight for the seat, past everybody else
		var got claim
		status, err := call(ctx, p.client, "POST", runURL+"/holds", p.with("jump-line"), map[string]string{"seatId": p.TargetSeat}, &got, 201, 403, 409, 410)
		if err != nil {
			return err
		}
		if status != 403 {
			// On a slow machine the turn can come before this request does. Then it
			// is a claim like any other, but only if the service can show the turn.
			var turn struct {
				GrantedAt *time.Time `json:"grantedAt"`
			}
			if _, err := call(ctx, p.client, "GET", line+"/me", p.headers, nil, &turn, 200); err != nil {
				return err
			}
			if turn.GrantedAt == nil || turn.GrantedAt.After(got.DecidedAt) {
				return fmt.Errorf("jumped the line: answered %d at %s, called at %v", status, got.DecidedAt, turn.GrantedAt)
			}
			if status == 201 {
				return p.pay(ctx, runURL, got.HoldID)
			}
			break // too late for this seat or this turn, carry on like everybody else
		}
		p.note("jump.refused")
	case "leave":
		if err := sleepUntil(ctx, time.Now().Add(700*time.Millisecond)); err != nil {
			return err
		}
		_, err := call(ctx, p.client, "DELETE", line+"/me", p.headers, nil, nil, 200)
		return err
	}
	for {
		if _, err := call(ctx, p.client, "GET", line+"/me", p.headers, nil, &mine, 200); err != nil {
			return err
		}
		if mine.State == "ADMITTED" {
			break
		}
		if mine.State != "WAITING" {
			return nil
		}
		if err := sleepUntil(ctx, time.Now().Add(25*time.Millisecond)); err != nil {
			return err
		}
	}
	if p.Plan == "wander" {
		return nil // called up, but never comes back
	}
	if err := sleepUntil(ctx, time.Now().Add(600*time.Millisecond)); err != nil { // looks around
		return err
	}
	return p.shop(ctx, runURL, m.Seats)
}

// shop tries the wanted seat first and then the others.
func (p *person) shop(ctx context.Context, runURL string, seats []string) error {
	first := slices.Index(seats, p.TargetSeat)
	for i := range seats {
		seat := seats[(first+i)%len(seats)]
		var got claim
		status, err := call(ctx, p.client, "POST", runURL+"/holds", p.with("hold:"+seat), map[string]string{"seatId": seat}, &got, 201, 409, 410)
		if err != nil {
			return err
		}
		if status == 410 {
			return nil // took too long, the turn is over
		}
		if status == 409 {
			continue
		}
		return p.pay(ctx, runURL, got.HoldID)
	}
	return nil
}

func (p *person) pay(ctx context.Context, runURL, holdID string) error {
	var c checkout
	if _, err := call(ctx, p.client, "POST", runURL+"/holds/"+holdID+"/checkout", p.with("pay"), nil, &c, 202); err != nil {
		return err
	}
	id := c.CheckoutID
	for c.Status = "pending"; c.Status == "pending" || c.Settlement == "open"; {
		if err := sleepUntil(ctx, time.Now().Add(20*time.Millisecond)); err != nil {
			return err
		}
		if _, err := call(ctx, p.client, "GET", runURL+"/checkouts/"+id, nil, nil, &c, 200); err != nil {
			return err
		}
	}
	if c.Status != "confirmed" {
		return fmt.Errorf("the payment ended as %s", c.Status)
	}
	p.order = c.OrderID
	return nil
}

// record waits until the line is empty and reads what the service remembers.
func record(ctx context.Context, control *http.Client, t *trace.Room, people []*person, runURL string) error {
	var room struct {
		Waiting   int        `json:"waiting"`
		Admitted  int        `json:"admitted"`
		SoldOutAt *time.Time `json:"soldOutAt"`
		Truncated bool       `json:"truncated"`
		Tickets   []struct {
			Ticket     int64      `json:"ticket"`
			BuyerID    string     `json:"buyerId"`
			State      string     `json:"state"`
			EnqueuedAt time.Time  `json:"enqueuedAt"`
			GrantedAt  *time.Time `json:"grantedAt"`
			ClosedAt   *time.Time `json:"closedAt"`
		} `json:"tickets"`
	}
	for {
		if _, err := call(ctx, control, "GET", runURL+"/admissions", nil, nil, &room, 200); err != nil {
			return err
		}
		if room.Waiting+room.Admitted == 0 {
			break
		}
		if err := sleepUntil(ctx, time.Now().Add(25*time.Millisecond)); err != nil {
			return fmt.Errorf("%d still waiting, %d still shopping: %w", room.Waiting, room.Admitted, err)
		}
	}
	if len(room.Tickets) == 0 || room.Truncated {
		return errors.New("the list of tickets is empty or incomplete")
	}
	origin := room.Tickets[0].EnqueuedAt
	since := func(at time.Time) int64 {
		us := max(at.Sub(origin).Microseconds(), 0)
		t.EndUs = max(t.EndUs, us)
		return us
	}
	optional := func(at *time.Time) *int64 {
		if at == nil {
			return nil
		}
		us := since(*at)
		return &us
	}
	for _, x := range room.Tickets {
		t.Tickets = append(t.Tickets, trace.Ticket{Number: x.Ticket, BuyerID: x.BuyerID, State: x.State,
			JoinedUs: since(x.EnqueuedAt), CalledUs: optional(x.GrantedAt), ClosedUs: optional(x.ClosedAt)})
	}
	told := map[string]string{}
	for _, p := range people {
		if p.order != "" {
			told[p.order] = p.BuyerID
		}
		for _, n := range p.moments { // one machine, so its clock is the database's
			t.Moments = append(t.Moments, trace.Moment{AtUs: since(n.at), Kind: n.kind, BuyerID: p.BuyerID})
		}
	}
	slices.SortStableFunc(t.Moments, func(a, b trace.Moment) int { return int(a.AtUs - b.AtUs) })
	for _, seat := range t.Seats {
		var history struct {
			Receipts []struct {
				OrderID  string    `json:"orderId"`
				BuyerID  string    `json:"buyerId"`
				IssuedAt time.Time `json:"issuedAt"`
			} `json:"receipts"`
		}
		if _, err := call(ctx, control, "GET", runURL+"/seats/"+seat+"/history", nil, nil, &history, 200); err != nil {
			return err
		}
		for _, r := range history.Receipts {
			if told[r.OrderID] != r.BuyerID {
				return fmt.Errorf("order %s belongs to %s, but %q was told", r.OrderID, r.BuyerID, told[r.OrderID])
			}
			delete(told, r.OrderID)
			t.Sales = append(t.Sales, trace.Sale{OrderID: r.OrderID, BuyerID: r.BuyerID, SeatID: seat, AtUs: since(r.IssuedAt)})
		}
	}
	if len(told) > 0 {
		return fmt.Errorf("orders were promised that nobody recorded: %v", told)
	}
	slices.SortFunc(t.Sales, func(a, b trace.Sale) int { return int(a.AtUs - b.AtUs) })
	var ready struct {
		PostgreSQL   string `json:"postgresql"`
		Dependencies struct {
			Cache struct {
				Status string `json:"status"`
			} `json:"cache"`
		} `json:"dependencies"`
	}
	if _, err := call(ctx, control, "GET", "http://"+hostOf(runURL)+"/health/ready", nil, nil, &ready, 200); err != nil {
		return err
	}
	t.Environment = trace.Environment{OS: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), Go: runtime.Version(),
		PostgreSQL: ready.PostgreSQL, Topology: "clients, API, payment worker, synthetic provider and database on one machine, position cache " + ready.Dependencies.Cache.Status}
	return nil
}
