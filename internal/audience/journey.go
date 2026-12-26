package audience

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"rush/internal/manifest"
	"rush/internal/trace"
)

// errStopped is how a buyer learns that the run is over.
var errStopped = errors.New("the run was stopped")

// tries is how often one request is sent before the buyer calls it a failure.
const tries = 6

type actor struct {
	manifest.Buyer
	run    *run
	token  string
	giveUp time.Time // end of their patience
	seen   trace.Actor
	holdID string // held right now
	inLine bool
	where  int // index into run.places
}

// Places a buyer can be, for the timeline.
const (
	outside = iota
	waiting
	shopping
	booked
	gone
	places
)

func (a *actor) goTo(place int) {
	a.run.place[a.where].Add(-1)
	a.where = place
	a.run.place[place].Add(1)
}

// pause waits like a person. It ends early only when the run does.
func (a *actor) pause(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-a.run.halt:
		return errStopped
	case <-t.C:
		return nil
	}
}

func (a *actor) header(key string) http.Header {
	h := http.Header{"Authorization": {"Bearer " + a.token}}
	if key != "" {
		h["Idempotency-Key"] = []string{key + ":" + a.BuyerID}
	}
	return h
}

// ask sends a request until there is an answer about the matter itself. Silence
// and overload are neither yes nor no, so the same request goes out again with
// the same key.
func (a *actor) ask(name, method, path, key string, body, into any) (answer, error) {
	wait := 100 * time.Millisecond
	for try := 1; ; try++ {
		select {
		case <-a.run.halt:
			return answer{}, errStopped
		default:
		}
		got, err := a.run.wire.send(a.run.ctx, request{name, method, a.run.at + path, a.header(key), body}, into)
		if err == nil && got.Status < 500 && got.Code != "INTAKE_BUSY" {
			return got, nil
		}
		if try == tries {
			return got, fmt.Errorf("%s: no usable answer after %d tries: %d %s %v", name, try, got.Status, got.Code, err)
		}
		a.seen.Retries++
		if err := a.pause(max(wait, got.RetryAfter)); err != nil {
			return got, err
		}
		wait = min(2*wait, time.Second)
	}
}

// command is ask for a buyer who may lose the first reply. The second answer
// has to be the first one again.
func (a *actor) command(name, path, key string, body any, into *reply) (answer, error) {
	if a.Loses != name || a.seen.Lost != "" {
		return a.ask(name, "POST", path, key, body, into)
	}
	var lost reply
	first, err := a.ask(name, "POST", path, key, body, &lost)
	if err != nil {
		return first, err
	}
	a.seen.Lost = name
	a.run.lost.Add(1)
	if err := a.pause(150 * time.Millisecond); err != nil {
		return first, err
	}
	again, err := a.ask(name, "POST", path, key, body, into)
	if err == nil && (again.Status != first.Status || again.Code != first.Code || into.HoldID != lost.HoldID || into.CheckoutID != lost.CheckoutID || !again.Replayed) {
		err = fmt.Errorf("%s: sent twice with one key, answered %d %s %s and then %d %s %s", name,
			first.Status, first.Code, lost.HoldID+lost.CheckoutID, again.Status, again.Code, into.HoldID+into.CheckoutID)
	}
	return again, err
}

type reply struct {
	HoldID     string    `json:"holdId"`
	CheckoutID string    `json:"checkoutId"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

func unexpected(name string, got answer) (string, error) {
	return trace.Failed, fmt.Errorf("%s: unexpected answer %d %s", name, got.Status, got.Code)
}

// visit is one buyer's whole evening. It returns how it ended.
func (a *actor) visit() (string, error) {
	wishes := append([]string{a.TargetSeat}, a.AlsoWants...)
	for _, seat := range wishes[:min(2, len(wishes))] {
		if got, err := a.ask("look", "GET", "/seats/"+seat, "", nil, nil); err != nil || got.Status != 200 {
			return orUnexpected("look", got, err)
		}
	}
	if a.Plan == PlanBrowse {
		return trace.Browsed, nil
	}
	if ended, err := a.queue(); ended != "" || err != nil {
		return ended, err
	}
	if err := a.pause(time.Duration(a.ThinksMs) * time.Millisecond); err != nil {
		return "", err
	}
	ended, err := a.shop(wishes)
	if err == nil && ended != trace.Booked && ended != trace.SoldOut && ended != trace.TurnRanOut {
		err = a.leave() // so that the next one is called sooner
	}
	return ended, err
}

func orUnexpected(name string, got answer, err error) (string, error) {
	if err != nil {
		return trace.Failed, err
	}
	return unexpected(name, got)
}

// queue joins the line and waits. An empty outcome means it is this buyer's turn.
func (a *actor) queue() (string, error) {
	var t struct {
		Ticket int64  `json:"ticket"`
		State  string `json:"state"`
		Ahead  int64  `json:"ahead"`
	}
	for {
		got, err := a.ask("join", "POST", "/admissions", "join", nil, &t)
		if err != nil {
			return trace.Failed, err
		}
		if got.Status == 201 || got.Status == 200 {
			break
		}
		if got.Status == 409 && got.Code == "SOLD_OUT" {
			return trace.SoldOut, nil
		}
		if got.Code != "QUEUE_FULL" {
			return unexpected("join", got)
		}
		if time.Now().Add(got.RetryAfter).After(a.giveUp) {
			return trace.TurnedAway, nil
		}
		if err := a.pause(got.RetryAfter); err != nil {
			return "", err
		}
	}
	a.seen.Ticket, a.inLine = t.Ticket, true
	a.goTo(waiting)
	for t.State != "ADMITTED" {
		if t.State == "SOLD_OUT" {
			a.inLine = false
			return trace.SoldOut, nil
		}
		if t.State == "LAPSED" { // called and over between two questions
			a.inLine = false
			return trace.TurnRanOut, nil
		}
		if t.State != "WAITING" {
			return trace.Failed, fmt.Errorf("ticket %d is %s without having been called", t.Ticket, t.State)
		}
		if time.Now().After(a.giveUp) {
			return trace.GaveUp, a.leave()
		}
		// The further back, the less often it is worth asking.
		if err := a.pause(min(150*time.Millisecond+time.Duration(t.Ahead)*5*time.Millisecond, 2*time.Second)); err != nil {
			return "", err
		}
		if got, err := a.ask("ask", "GET", "/admissions/me", "", nil, &t); err != nil || got.Status != 200 {
			return orUnexpected("ask", got, err)
		}
	}
	a.run.called.Add(1)
	a.goTo(shopping)
	return "", nil
}

func (a *actor) leave() error {
	got, err := a.ask("leave", "DELETE", "/admissions/me", "", nil, nil)
	if err == nil && got.Status != 200 {
		_, err = unexpected("leave", got)
	}
	if err == nil {
		a.inLine = false
	}
	return err
}

func (a *actor) shop(wishes []string) (string, error) {
	reconsiders := a.Plan == PlanReconsider
	for _, seat := range wishes {
		var held reply
		got, err := a.command("hold", "/holds", "hold:"+seat, map[string]string{"seatId": seat}, &held)
		if err != nil {
			return trace.Failed, err
		}
		switch {
		case got.Status == 201:
		case got.Code == "SEAT_UNAVAILABLE":
			a.seen.Refused++
			continue
		case got.Code == "SOLD_OUT":
			a.inLine = false
			return trace.SoldOut, nil
		case got.Code == "ADMISSION_EXPIRED" || got.Code == "ADMISSION_REQUIRED": // their turn is over
			a.inLine = false
			return trace.TurnRanOut, nil
		default:
			return unexpected("hold", got)
		}
		a.seen.Holds++
		a.holdID = held.HoldID
		if a.Plan == PlanForget {
			if err := a.pause(time.Until(held.ExpiresAt) + 20*time.Millisecond); err != nil {
				return "", err
			}
		} else if err := a.pause(time.Duration(a.DecidesMs) * time.Millisecond); err != nil {
			return "", err
		}
		if reconsiders {
			reconsiders = false
			got, err := a.ask("cancel", "POST", "/holds/"+held.HoldID+"/cancel", "cancel", nil, nil)
			if err != nil {
				return trace.Failed, err
			}
			if got.Status != 200 && got.Code != "HOLD_EXPIRED" {
				return unexpected("cancel", got)
			}
			if got.Status == 200 {
				a.seen.GivenBack++
			}
			a.holdID = ""
			continue
		}
		return a.pay(seat, held.HoldID)
	}
	return trace.SeatsGone, nil
}

func (a *actor) pay(seat, holdID string) (string, error) {
	var started reply
	got, err := a.command("checkout", "/holds/"+holdID+"/checkout", "pay", nil, &started)
	if err != nil {
		return trace.Failed, err
	}
	if got.Code == "HOLD_EXPIRED" {
		a.holdID = ""
		return trace.HoldRanOut, nil
	}
	if got.Status != 202 {
		return unexpected("checkout", got)
	}
	var c struct {
		Status     string `json:"status"`
		Settlement string `json:"settlement"`
		OrderID    string `json:"orderId"`
		SeatID     string `json:"seatId"`
	}
	for c.Status = "pending"; c.Status == "pending" || c.Settlement == "open"; {
		if err := a.pause(60 * time.Millisecond); err != nil {
			return "", err
		}
		if got, err := a.ask("follow", "GET", "/checkouts/"+started.CheckoutID, "", nil, &c); err != nil || got.Status != 200 {
			return orUnexpected("follow", got, err)
		}
	}
	a.holdID = ""
	switch c.Status {
	case "confirmed":
	case "declined":
		return trace.Declined, nil
	case "expired":
		return trace.PaymentRanOut, nil
	default:
		return trace.Failed, fmt.Errorf("checkout %s ended as %s, %s", started.CheckoutID, c.Status, c.Settlement)
	}
	var mine struct {
		OrderID string `json:"orderId"`
		SeatID  string `json:"seatId"`
	}
	if got, err := a.ask("receipt", "GET", "/orders/mine", "", nil, &mine); err != nil || got.Status != 200 {
		return orUnexpected("receipt", got, err)
	}
	if mine.OrderID != c.OrderID || mine.SeatID != seat || c.SeatID != seat {
		return trace.Failed, fmt.Errorf("bought %s as %s, but the receipt says %s as %s", seat, c.OrderID, mine.SeatID, mine.OrderID)
	}
	a.seen.OrderID, a.seen.SeatID, a.inLine = mine.OrderID, mine.SeatID, false
	return trace.Booked, nil
}

// tidy gives back what a stopped buyer still holds, so nothing of theirs keeps
// others out. It is not part of the journey and not measured with it.
func (a *actor) tidy(ctx context.Context) (n int) {
	if a.holdID != "" {
		if got, err := a.run.sweep.send(ctx, request{"tidy", "POST", a.run.at + "/holds/" + a.holdID + "/cancel", a.header("tidy"), nil}, nil); err == nil && got.Status == 200 {
			n++
		}
	}
	if a.inLine || a.seen.Ticket == 0 { // a ticket may exist whose reply never came
		if got, err := a.run.sweep.send(ctx, request{"tidy", "DELETE", a.run.at + "/admissions/me", a.header(""), nil}, nil); err == nil && got.Status == 200 {
			n++
		}
	}
	return n
}
