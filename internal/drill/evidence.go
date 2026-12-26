package drill

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

// history is the part of a seat's published history that is needed here.
type history struct {
	Receipts []struct {
		OrderID  string    `json:"orderId"`
		BuyerID  string    `json:"buyerId"`
		IssuedAt time.Time `json:"issuedAt"`
	} `json:"receipts"`
	Events []struct {
		Kind       string    `json:"kind"`
		To         string    `json:"to"`
		BuyerID    string    `json:"buyerId"`
		HoldID     string    `json:"holdId"`
		CommandID  string    `json:"commandId"`
		OccurredAt time.Time `json:"occurredAt"`
	} `json:"events"`
	Attempts []command `json:"attempts"`
	Holds    []struct {
		HoldID  string `json:"holdId"`
		BuyerID string `json:"buyerId"`
	} `json:"holds"`
	Payments []struct {
		OperationKey string `json:"operationKey"`
		HoldID       string `json:"holdId"`
	} `json:"payments"`
}

type command struct {
	CommandID string    `json:"commandId"`
	Operation string    `json:"operation"`
	RequestID string    `json:"requestId"`
	Replays   int       `json:"replays"`
	DecidedAt time.Time `json:"decidedAt"`
}

func readHistory(seat any) (h history, err error) {
	raw, err := json.Marshal(seat)
	if err == nil {
		err = json.Unmarshal(raw, &h)
	}
	return h, err
}

func collect[T any](ctx context.Context, db interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}, run, sql string) (out []T, err error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	rows, err := tx.Query(ctx, sql, run)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]T{}, rows, pgx.RowToStructByPos[T])
}

// moneyRequests reads the payment service's own records. An outcome belongs to
// the first request that was not turned away or lost.
func (s *stage) moneyRequests(ctx context.Context) ([]trace.MoneyRequest, error) {
	return collect[trace.MoneyRequest](ctx, s.Payments, s.run, `SELECT a.operation_key, a.attempt, a.handling, a.received_at,
		coalesce(CASE WHEN a.attempt = f.first THEN o.outcome END, ''),
		coalesce(CASE WHEN a.attempt = f.first THEN coalesce(e.effect_id, o.authorization_id) END, ''),
		CASE WHEN a.attempt = f.first THEN o.available_at END
		FROM attempts a LEFT JOIN operations o USING (run_id, operation_key) LEFT JOIN settlements e USING (run_id, operation_key)
		LEFT JOIN LATERAL (SELECT min(attempt) AS first FROM attempts x WHERE x.run_id = a.run_id AND x.operation_key = a.operation_key
			AND x.handling NOT IN ('dropped_before_processing', 'unavailable')) f ON true
		WHERE a.run_id = $1 ORDER BY a.received_at, a.operation_key, a.attempt`)
}

// report reads what everybody wrote down and turns it into the story, the parts
// that were played and the promises.
func (s *stage) report(ctx context.Context, d *trace.Drill) (err error) {
	var raw map[string]any
	if err := s.ask(ctx, "GET", s.base+"/seats/"+s.seat+"/history", nil, &raw, 200); err != nil {
		return err
	}
	for _, a := range raw["attempts"].([]any) {
		delete(a.(map[string]any), "backendPid") // as in the published seat evidence
	}
	var h history
	if h, err = readHistory(raw); err != nil {
		return err
	}
	e := &d.Evidence
	e.Requests, e.Seat, e.Spectator, e.Ended = s.requests, raw, s.spectator, s.killed
	if e.Requests == nil {
		e.Requests = []trace.DrillRequest{}
	}
	slices.SortStableFunc(e.Requests, func(a, b trace.DrillRequest) int { return cmp.Compare(a.SentMs, b.SentMs) })
	if e.Attempts, err = collect[trace.JobAttempt](ctx, s.Bookings, s.run, `SELECT a.operation_key, a.attempt, a.worker_id, w.pid, w.crew, a.leased_at, a.lease_expires_at
		FROM job_attempts a JOIN workers w USING (worker_id) WHERE a.run_id = $1 ORDER BY a.leased_at, a.operation_key`); err != nil {
		return err
	}
	if e.Answers, err = collect[trace.MoneyAnswer](ctx, s.Bookings, s.run, `SELECT operation_key, status, source, effect, received_at
		FROM payment_answers WHERE run_id = $1 ORDER BY received_at, operation_key`); err != nil {
		return err
	}
	if e.Provider, err = s.moneyRequests(ctx); err != nil {
		return err
	}
	s.tell(d, h)
	d.Parts = s.parts(*d, h)
	if d.Stopped == "" {
		d.Promises, err = Judge(*d)
	}
	return err
}

// align finds what to subtract from a database time to get this drill's time.
// A decision lies between sending its request and hearing the answer, so every
// answered request limits the difference from both sides.
func (s *stage) align(h history) (toMs func(time.Time) float64, wrong float64) {
	at := func(t time.Time) float64 { return float64(t.UnixMicro()) / 1000 }
	low, high, known := 0.0, 0.0, false
	for _, a := range h.Attempts {
		for _, r := range s.requests {
			if r.RequestID != a.RequestID || r.Status == 0 || a.RequestID == "" {
				continue
			}
			lo, hi := at(a.DecidedAt)-r.EndedMs, at(a.DecidedAt)-r.SentMs
			if !known {
				low, high, known = lo, hi, true
			} else {
				low, high = max(low, lo), min(high, hi)
			}
		}
	}
	offset := (low + high) / 2
	if !known { // nobody booked anything
		offset = at(time.Now()) - s.now()
	}
	return func(t time.Time) float64 { return at(t) - offset }, float64(int(max(high-low, low-high)*500)+1) / 1000
}

func (s *stage) tell(d *trace.Drill, h history) {
	toMs, wrong := s.align(h)
	d.ClockErrorMs = wrong
	name, steps := names(d.Buyers), slices.Clone(s.marks)
	stored := func(at time.Time, x trace.DrillStep) *trace.DrillStep {
		x.AtMs, x.Clock = max(toMs(at), 0), "database"
		steps = append(steps, x)
		return &steps[len(steps)-1]
	}

	// What the buyers asked for, unless one line already says it for all of them.
	seen := map[string]bool{}
	for _, r := range d.Evidence.Requests {
		crowd := (d.Name == "rivals" && r.Does == "hold") || (d.Name == "double-click" && r.Does == "checkout") || (r.Does == "hold" && r.Code == "SEAT_UNAVAILABLE")
		if crowd || seen[r.Buyer+r.Does+r.Key] {
			continue
		}
		seen[r.Buyer+r.Does+r.Key] = true
		text := map[string]string{"hold": "%s asks for " + s.seat, "checkout": "%s pays", "cancel": "%s gives " + s.seat + " back"}[r.Does]
		steps = append(steps, trace.DrillStep{AtMs: r.SentMs, Clock: "client", By: trace.ByBuyers, Text: fmt.Sprintf(text, r.Buyer), RequestID: r.RequestID})
	}

	asked := map[string]trace.DrillRequest{} // the request behind a command
	for _, a := range h.Attempts {
		for _, r := range d.Evidence.Requests {
			if r.RequestID != "" && r.RequestID == a.RequestID {
				asked[a.CommandID] = r
			}
		}
	}
	expired := map[string]time.Time{}
	for _, e := range h.Events {
		who := name[e.BuyerID]
		x := trace.DrillStep{By: trace.ByDatabase, Seat: e.To}
		switch e.Kind {
		case "seat.held":
			x.Text = s.seat + " is held for " + who
		case "checkout.started":
			x.Text = who + "'s payment is saved as a job for a worker"
		case "seat.confirmed":
			x.Text, x.Mark = "Order, receipt and sold seat are saved together for "+who, trace.MarkGood
			for _, o := range h.Receipts {
				if o.BuyerID == e.BuyerID {
					x.Ref = o.OrderID
				}
			}
		case "payment.declined":
			x.Text = who + "'s payment was declined, the seat is free again"
		case "payment.expired":
			x.Text, expired[e.HoldID] = who+"'s time to pay is over, the seat is free again", e.OccurredAt
		case "hold.expired":
			x.Text = who + "'s hold has run out, the seat is free again"
		case "hold.cancelled":
			x.Text = who + "'s hold is given back, the seat is free again"
		}
		step := stored(e.OccurredAt, x)
		if r, ok := asked[e.CommandID]; ok { // it cannot have happened outside its request
			step.AtMs, step.RequestID = min(max(step.AtMs, r.SentMs), r.EndedMs), r.RequestID
		}
	}

	owner, holdOf := map[string]string{}, map[string]string{}
	for _, p := range h.Payments {
		holdOf[p.OperationKey] = p.HoldID
		for _, x := range h.Holds {
			if x.HoldID == p.HoldID {
				owner[p.OperationKey] = name[x.BuyerID]
			}
		}
	}
	work := map[string]string{"authorize": "ask for approval", "capture": "collect the money", "void": "cancel the approval"}
	last := map[string]int{}
	for _, a := range d.Evidence.Attempts {
		x := trace.DrillStep{By: trace.ByWorker, PID: a.PID, Attempt: a.Attempt}
		if a.Crew == "spare" {
			x.By = trace.BySpare
		}
		what := owner[a.Operation] + "'s payment, to " + work[kindOf(a.Operation)]
		switch before, again := last[a.Operation]; {
		case !again:
			x.Text = "A worker takes " + what
		case before == a.PID:
			x.Text = "The worker asks again about " + owner[a.Operation] + "'s payment"
		default:
			x.Text, x.Mark = "Another worker takes over "+what, trace.MarkGood
		}
		last[a.Operation] = a.PID
		stored(a.LeasedAt, x)
	}
	for _, p := range d.Evidence.Provider {
		x, who := trace.DrillStep{By: trace.ByProvider, Ref: p.Ref}, owner[p.Operation]
		at := p.ReceivedAt
		switch {
		case p.Handling == "dropped_before_processing":
			x.Text = "The payment service gets the request and does not react"
		case p.Handling == "unavailable":
			x.Text = "The payment service answers with an error"
		case p.Outcome == "":
			x.Text = "The payment service gives the same answer again"
		case p.Outcome == "approved":
			x.Text = "The payment service approves " + who + "'s payment"
			if p.AvailableAt != nil && p.AvailableAt.Sub(p.ReceivedAt) > 100*time.Millisecond {
				stored(p.ReceivedAt, trace.DrillStep{By: trace.ByProvider, Text: "The payment service is still thinking about " + who + "'s payment"})
				at = *p.AvailableAt
				if over, late := expired[holdOf[p.Operation]]; late && !at.Before(over) {
					x.Text, x.Mark = x.Text+", too late", trace.MarkFault
				}
			}
		case p.Outcome == "declined":
			x.Text = "The payment service declines " + who + "'s payment"
		case p.Outcome == "captured":
			x.Text = "The payment service collects the money from " + who
		case p.Outcome == "voided":
			x.Text, x.Mark = "The payment service cancels the approval for "+who, trace.MarkGood
		default:
			x.Text = "The payment service refuses"
		}
		stored(at, x)
	}
	for _, a := range d.Evidence.Answers {
		switch {
		case a.Effect == "void_queued":
			stored(a.ReceivedAt, trace.DrillStep{By: trace.ByDatabase, Text: "Booking notes that the approval is too late and leaves the seat alone", Mark: trace.MarkRefused})
		case a.Effect == "settled" && a.Status == "captured":
			stored(a.ReceivedAt, trace.DrillStep{By: trace.ByDatabase, Text: "Booking notes that the money is there"})
		case a.Effect == "settled":
			stored(a.ReceivedAt, trace.DrillStep{By: trace.ByDatabase, Text: "Booking notes that the approval is cancelled"})
		}
	}
	slices.SortStableFunc(steps, func(a, b trace.DrillStep) int { return cmp.Compare(a.AtMs, b.AtMs) })
	for i := range steps {
		steps[i].Seq, steps[i].AtMs = i+1, float64(int(steps[i].AtMs*10+0.5))/10
	}
	d.Steps = steps
	if d.Steps == nil {
		d.Steps = []trace.DrillStep{}
	}
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// parts counts how much each program had to do with this run. Nothing here is
// assumed: a program without a trace in the evidence took no part.
func (s *stage) parts(d trace.Drill, h history) []trace.DrillPart {
	e := d.Evidence
	answered, house, spare, told := 0, 0, 0, 0
	for _, r := range e.Requests {
		if r.Status != 0 {
			answered++
		}
	}
	for _, a := range e.Attempts {
		if a.Crew == "spare" {
			spare++
		} else {
			house++
		}
	}
	for _, a := range e.Answers {
		if a.Source == "callback" {
			told++
		}
	}
	ended, started := 0, 0
	for _, m := range s.marks {
		if m.By == trace.ByHarness {
			if m.Mark == trace.MarkFault {
				ended++
			} else {
				started++
			}
		}
	}
	part := func(id string, n int, did, idle string) trace.DrillPart {
		if n == 0 {
			did = idle
		}
		return trace.DrillPart{ID: id, Count: n, Did: did}
	}
	took := "Took up a payment " + many(house, "time", "times")
	if told > 0 {
		took += " and " + many(told, "message", "messages") + " from the payment service"
	}
	idle := "Nothing was paid for"
	if s.m.Crew == "spare" {
		idle = "May not touch this sale"
	}
	return []trace.DrillPart{
		part(trace.ByBuyers, len(e.Requests), "Sent "+many(len(e.Requests), "request", "requests"), "Nobody asked for anything"),
		part(trace.ByAPI, answered, "Answered "+many(answered, "request", "requests"), "Was not asked"),
		part(trace.ByDatabase, len(h.Events), "Saved "+many(len(h.Events), "change", "changes")+" of the seat", "Nothing changed"),
		part(trace.ByWorker, house+told, took, idle),
		part(trace.ByProvider, len(e.Provider), "Got "+many(len(e.Provider), "request", "requests"), "Was not asked"),
		part(trace.BySpare, spare, "Took up a payment "+many(spare, "time", "times"), "Only for the experiment with the killed worker"),
		part(trace.ByHarness, started+ended, "Started "+many(started, "worker", "workers")+", ended "+many(ended, "process", "processes"), "Only for the experiment with the killed worker"),
		part(trace.BySpectator, s.delivered, "Received "+many(s.delivered, "message", "messages"), "Nobody was watching"),
		part(trace.ByCache, 0, "", "Keeps places in a waiting line. This sale has none"),
	}
}
