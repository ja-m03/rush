// Package race sends real HTTP clients after one seat and records what each of
// them saw. It knows the public API and nothing about the database.
package race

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
	"sync"
	"time"

	"rush/internal/build"
	"rush/internal/local"
	"rush/internal/manifest"
	"rush/internal/mono"
	"rush/internal/trace"
)

type buyer struct {
	trace.Buyer
	token  string
	client *http.Client
	reply  trace.Reply
	decide time.Time // the database's time for the claim, and when it was sent and answered
	sent   int64
	told   int64
	steps  []trace.Step
}

// Run creates a fresh run from the manifest and races its buyers. Each buyer
// has a private TCP connection that is already open when the start signal fires.
func Run(ctx context.Context, base string, m manifest.Manifest) (trace.Trace, error) {
	t := trace.Trace{
		Schema: 1, Kind: "rush.duel", Source: trace.Measured,
		Strategy: trace.StrategyProtected, Stage: trace.StageReceipt,
		SeatID: m.Seats[0], Event: m.Event, Venue: m.Venue,
		RecordedAt: time.Now().UTC(), Revision: build.Revision,
		Manifest: trace.ManifestRef{ID: m.ID, SHA256: m.SHA256, Seed: m.Seed},
		Timing:   trace.Timing{Description: "Every buyer reads the seat, then all of them send their request on one start signal. Nothing waits inside the claim. The winner then checks out and waits for the receipt."},
		Issued:   []trace.Issue{},
	}
	target, err := local.Target(base)
	if err != nil {
		return t, err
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
	t.RunID = created.RunID
	runURL := target.String() + "/v1/runs/" + t.RunID
	seatURL := runURL + "/seats/" + t.SeatID

	origin := mono.Now()
	since := func() int64 { return (mono.Now() - origin).Microseconds() }
	buyers := make([]*buyer, len(created.Buyers))
	for i, b := range created.Buyers {
		buyers[i] = &buyer{Buyer: b.Buyer, token: b.Token, client: newClient()}
		defer buyers[i].client.CloseIdleConnections()
		t.Buyers = append(t.Buyers, b.Buyer)
	}

	// Phase one: everybody looks. Phase two: everybody asks at once.
	if err := together(buyers, func(b *buyer) error { return b.look(ctx, seatURL, since) }); err != nil {
		return t, err
	}
	start := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(start) })
	if err := together(buyers, func(b *buyer) error {
		<-start
		b.claim(ctx, runURL, t.SeatID, t.RunID, since)
		return nil
	}); err != nil {
		return t, err
	}
	// Phase three: whoever holds the seat pays for it.
	if err := together(buyers, func(b *buyer) error { return b.buy(ctx, runURL, t.RunID, since) }); err != nil {
		return t, err
	}
	return t, finish(ctx, control, &t, buyers, runURL, seatURL, since)
}

func newClient() *http.Client { return local.Client(1, 9*time.Second) }

func together(buyers []*buyer, do func(*buyer) error) error {
	errs := make([]error, len(buyers))
	var wg sync.WaitGroup
	for i, b := range buyers {
		wg.Go(func() { errs[i] = do(b) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (b *buyer) step(kind string, at int64, s trace.Step) {
	s.Kind, s.BuyerID, s.Clock, s.AtUs = kind, b.BuyerID, "client", at
	b.steps = append(b.steps, s)
}

func (b *buyer) look(ctx context.Context, seatURL string, since func() int64) error {
	var seat struct {
		State   string `json:"state"`
		Version int64  `json:"version"`
	}
	b.step("read.sent", since(), trace.Step{})
	if _, err := call(ctx, b.client, "GET", seatURL, nil, nil, &seat, 200); err != nil {
		return err
	}
	b.step("read.returned", since(), trace.Step{SeatState: seat.State, SeatVersion: seat.Version})
	return nil
}

func (b *buyer) claim(ctx context.Context, runURL, seatID, runID string, since func() int64) {
	var got struct {
		RequestID   string    `json:"requestId"`
		HoldID      string    `json:"holdId"`
		Code        string    `json:"code"`
		SeatVersion int64     `json:"seatVersion"`
		DecidedAt   time.Time `json:"decidedAt"`
	}
	headers := map[string]string{"Authorization": "Bearer " + b.token, "Idempotency-Key": "race:" + runID + ":" + b.BuyerID}
	r := &b.reply
	b.sent = since()
	r.BuyerID, r.SentUs = b.BuyerID, b.sent
	b.step("request.sent", b.sent, trace.Step{})
	status, err := call(ctx, b.client, "POST", runURL+"/holds", headers, map[string]string{"seatId": seatID}, &got, 201, 409)
	b.told = since()
	r.ReceivedUs = b.told
	r.HTTPStatus, r.RequestID, r.Code, b.decide = status, got.RequestID, got.Code, got.DecidedAt
	switch {
	case err == nil && status == 201:
		r.Status, r.HoldID = trace.Held, got.HoldID // not a sale yet, see buy
	case err == nil && got.Code == "SEAT_UNAVAILABLE":
		r.Status = trace.Unavailable
	default:
		r.Status = trace.Unknown // an unclear answer is not a loss
	}
	b.step("reply.received", r.ReceivedUs, trace.Step{Outcome: r.Status, Ref: r.HoldID, SeatVersion: got.SeatVersion})
}

type checkout struct {
	RequestID  string `json:"requestId"`
	CheckoutID string `json:"checkoutId"`
	Status     string `json:"status"`
	Settlement string `json:"settlement"`
	OrderID    string `json:"orderId"`
	EffectID   string `json:"effectId"`
}

// buy takes a hold through checkout and follows it until the money is settled
// too. The buyer has the seat only once the service says "confirmed".
func (b *buyer) buy(ctx context.Context, runURL, runID string, since func() int64) error {
	r := &b.reply
	if r.Status != trace.Held {
		return nil
	}
	r.Status = trace.Unknown // until there is an outcome
	headers := map[string]string{"Authorization": "Bearer " + b.token, "Idempotency-Key": "pay:" + runID + ":" + b.BuyerID}
	var c checkout
	b.step("checkout.sent", since(), trace.Step{})
	status, err := call(ctx, b.client, "POST", runURL+"/holds/"+r.HoldID+"/checkout", headers, nil, &c, 202)
	r.HTTPStatus, r.RequestID, r.ReceivedUs = status, c.RequestID, since()
	if err != nil {
		return err
	}
	r.CheckoutID = c.CheckoutID
	b.step("checkout.accepted", r.ReceivedUs, trace.Step{Ref: c.CheckoutID})
	for {
		if _, err := call(ctx, b.client, "GET", runURL+"/checkouts/"+r.CheckoutID, nil, nil, &c, 200); err != nil {
			return fmt.Errorf("the outcome of %s is unknown: %w", r.CheckoutID, err)
		}
		if c.Status == "confirmed" && r.Ref == "" {
			r.Status, r.Ref, r.ReceivedUs = trace.Confirmed, c.OrderID, since()
			b.step("reply.received", r.ReceivedUs, trace.Step{Outcome: trace.Confirmed, Ref: c.OrderID})
		}
		if c.Status != "pending" && c.Settlement != "open" {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s is %s and its payment %s: %w", r.CheckoutID, c.Status, c.Settlement, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if c.Status != "confirmed" {
		r.Status, r.Code = trace.Unavailable, c.Status
		return nil
	}
	b.step("payment.captured", since(), trace.Step{Ref: c.EffectID})
	return nil
}

func finish(ctx context.Context, control *http.Client, t *trace.Trace, buyers []*buyer, runURL, seatURL string, since func() int64) error {
	var history struct {
		Events []struct {
			Kind        string    `json:"kind"`
			SeatVersion int64     `json:"seatVersion"`
			OccurredAt  time.Time `json:"occurredAt"`
		} `json:"events"`
		Receipts []struct {
			OrderID  string    `json:"orderId"`
			BuyerID  string    `json:"buyerId"`
			IssuedAt time.Time `json:"issuedAt"`
		} `json:"receipts"`
		Attempts []struct {
			BuyerID     string    `json:"buyerId"`
			Status      int       `json:"status"`
			DecidedAt   time.Time `json:"decidedAt"`
			RowWaitUs   int64     `json:"rowWaitUs"`
			BackendPID  int32     `json:"backendPid"`
			HoldID      string    `json:"holdId"`
			SeatVersion int64     `json:"seatVersion"`
			Operation   string    `json:"operation"`
		} `json:"attempts"`
	}
	if _, err := call(ctx, control, "GET", seatURL+"/history", nil, nil, &history, 200); err != nil {
		return err
	}
	offset, bound, err := align(buyers)
	if err != nil {
		return err
	}
	t.Timing.ClockErrorUs = bound
	byID := map[string]*buyer{}
	for _, b := range buyers {
		byID[b.BuyerID] = b
	}
	for _, a := range history.Attempts {
		b := byID[a.BuyerID]
		if b == nil {
			return fmt.Errorf("history names unknown buyer %s", a.BuyerID)
		}
		if a.Operation != "hold" {
			continue
		}
		b.reply.BackendPID = a.BackendPID
		outcome := trace.Unavailable
		if a.Status == 201 {
			outcome = trace.Held
		}
		at := min(max(a.DecidedAt.UnixMicro()-offset, b.sent), b.told)
		b.before("reply.received", trace.Step{Kind: "claim.decided", BuyerID: a.BuyerID, Clock: "database",
			AtUs: at, Outcome: outcome, Ref: a.HoldID, RowWaitUs: a.RowWaitUs, SeatVersion: a.SeatVersion})
	}
	sold := map[time.Time]int64{} // seat versions of the sales
	for _, e := range history.Events {
		if e.Kind == "seat.confirmed" {
			sold[e.OccurredAt] = e.SeatVersion
		}
	}
	for _, o := range history.Receipts {
		t.Issued = append(t.Issued, trace.Issue{Ref: o.OrderID, BuyerID: o.BuyerID, SeatID: t.SeatID, IssuedAt: o.IssuedAt})
		if b := byID[o.BuyerID]; b != nil && b.reply.Ref == o.OrderID {
			at := min(max(o.IssuedAt.UnixMicro()-offset, b.told), b.reply.ReceivedUs)
			b.before("reply.received", trace.Step{Kind: "seat.confirmed", BuyerID: o.BuyerID, Clock: "database", AtUs: at,
				Outcome: trace.Confirmed, Ref: o.OrderID, SeatVersion: sold[o.IssuedAt]})
		}
	}

	var seat struct {
		State         string `json:"state"`
		Version       int64  `json:"version"`
		OrderID       string `json:"orderId"`
		HolderBuyerID string `json:"holderBuyerId"`
	}
	if _, err := call(ctx, control, "GET", seatURL, nil, nil, &seat, 200); err != nil {
		return err
	}
	var run struct {
		Capacity       int `json:"capacity"`
		Held           int `json:"held"`
		PaymentPending int `json:"paymentPending"`
		Confirmed      int `json:"confirmed"`
	}
	if _, err := call(ctx, control, "GET", runURL, nil, nil, &run, 200); err != nil {
		return err
	}
	var ready struct {
		PostgreSQL string `json:"postgresql"`
	}
	if _, err := call(ctx, control, "GET", "http://"+hostOf(runURL)+"/health/ready", nil, nil, &ready, 200); err != nil {
		return err
	}
	t.Final = trace.FinalRead{SeatState: seat.State, HolderBuyerID: seat.HolderBuyerID, Ref: seat.OrderID,
		SeatVersion: seat.Version, OccupiedSeats: run.Held + run.PaymentPending + run.Confirmed, Capacity: run.Capacity}
	t.Environment = trace.Environment{OS: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(),
		Go: runtime.Version(), PostgreSQL: ready.PostgreSQL, Topology: "clients, API, payment worker, synthetic provider and database on one machine"}
	for _, b := range buyers {
		t.Replies = append(t.Replies, b.reply)
		t.Steps = append(t.Steps, b.steps...)
	}
	t.Steps = append(t.Steps, trace.Step{AtUs: since(), Clock: "client", Kind: "seat.final",
		SeatState: seat.State, SeatVersion: seat.Version, Ref: seat.OrderID})
	t.Order()
	return nil
}

// before puts a step the database reported in front of the buyer's last step of
// that kind, so equal readings still sort in causal order.
func (b *buyer) before(kind string, s trace.Step) {
	at := len(b.steps)
	for i := range b.steps {
		if b.steps[i].Kind == kind {
			at = i
			if s.Outcome != trace.Confirmed {
				break // the first one answers the claim, the last one is the receipt
			}
		}
	}
	b.steps = slices.Insert(b.steps, at, s)
}

func hostOf(raw string) string {
	u, _ := url.Parse(raw)
	return u.Host
}

// align finds the offset between the database clock and the client clock.
// Every decision happened between sending a request and receiving its reply,
// so each reply bounds the offset from both sides. The bounds are intersected.
// It returns the midpoint and how far wrong that can be.
func align(buyers []*buyer) (offset, bound int64, err error) {
	first := true
	var low, high int64
	for _, b := range buyers {
		if b.decide.IsZero() {
			continue
		}
		at := b.decide.UnixMicro()
		lo, hi := at-b.told, at-b.sent
		if first {
			low, high, first = lo, hi, false
		} else {
			low, high = max(low, lo), min(high, hi)
		}
	}
	if first {
		return 0, 0, errors.New("no buyer received a decision")
	}
	width := high - low
	if width < 0 {
		width = -width
	}
	return low + (high-low)/2, width/2 + 1, nil
}

func call(ctx context.Context, client *http.Client, method, url string, headers map[string]string, body, into any, accept ...int) (int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, err
	}
	for _, status := range accept {
		if res.StatusCode == status {
			if into == nil {
				return status, nil
			}
			return status, json.Unmarshal(raw, into)
		}
	}
	return res.StatusCode, fmt.Errorf("%s %s answered %d: %.200s", method, req.URL.Path, res.StatusCode, raw)
}
