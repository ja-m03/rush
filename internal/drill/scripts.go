package drill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"rush/internal/events"
	"rush/internal/local"
	"rush/internal/mono"
	"rush/internal/trace"

	"github.com/coder/websocket"
)

// clicks is how often Mara presses Pay.
const clicks = 8

// scripts say what the buyers do. What the services do about it is never
// written here: that is read afterwards.
var scripts = map[string]func(*stage) error{
	"rivals":         (*stage).rivals,
	"double-click":   (*stage).doubleClick,
	"late-approval":  (*stage).lateApproval,
	"lost-reply":     (*stage).lostReply,
	"worker-restart": (*stage).workerRestart,
	"spectator":      (*stage).watched,
}

func together(n int, do func(i int) error) error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = do(i) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (s *stage) rivals() error {
	s.say("A hundred buyers look at C-07.")
	// Everybody looks first, which also opens all of the connections.
	if err := together(len(s.buyers), func(i int) error {
		status, _, err := send(s.acting, s.buyers[i].client, "GET", s.base+"/seats/"+s.seat, nil, nil, nil)
		if err == nil && status != 200 {
			err = fmt.Errorf("looking at the seat was answered %d", status)
		}
		return err
	}); err != nil {
		return err
	}
	s.say("All of them ask for it at once.")
	s.origin = mono.Now() // looking around is not part of the story
	s.mark(trace.DrillStep{By: trace.ByBuyers, Text: fmt.Sprintf("%d buyers ask for %s at once", len(s.buyers), s.seat), Mark: trace.MarkFault})
	start, answers := make(chan struct{}), make([]answer, len(s.buyers))
	time.AfterFunc(20*time.Millisecond, func() { close(start) })
	if err := together(len(s.buyers), func(i int) (err error) {
		<-start
		answers[i], err = s.hold(s.buyers[i])
		return err
	}); err != nil {
		return err
	}
	refused := 0
	for _, a := range answers {
		if a.Status == 409 && a.Code == "SEAT_UNAVAILABLE" {
			refused++
		}
	}
	s.mark(trace.DrillStep{By: trace.ByAPI, Text: fmt.Sprintf("%d buyers are told that the seat is taken", refused), Mark: trace.MarkRefused})
	if err := s.acting.Err(); err != nil {
		return err
	}
	s.say("The winner pays.")
	for i, a := range answers {
		if a.Status == 201 {
			if err := s.buys(s.buyers[i], a.HoldID); err != nil {
				return err
			}
		}
	}
	return nil
}

// buys pays for a hold and waits until that is over.
func (s *stage) buys(b *buyer, hold string) error {
	a, err := s.pay(b, hold)
	if err != nil {
		return err
	}
	_, err = s.settled(s.acting, a.CheckoutID)
	return err
}

func (s *stage) doubleClick() error {
	mara := s.buyers[0]
	s.say("Mara takes C-07.")
	hold, err := s.take(mara)
	if err != nil {
		return err
	}
	s.say("Mara presses Pay eight times.")
	s.mark(trace.DrillStep{By: trace.ByBuyers, Text: fmt.Sprintf("%s presses Pay %d times", mara.Name, clicks), Mark: trace.MarkFault})
	start, answers := make(chan struct{}), make([]answer, clicks)
	time.AfterFunc(20*time.Millisecond, func() { close(start) })
	if err := together(clicks, func(i int) (err error) {
		one := local.Client(1, 10*time.Second) // like eight tabs
		defer one.CloseIdleConnections()
		<-start
		answers[i], err = s.commandOver(one, mara, "checkout", "/holds/"+hold+"/checkout", "drill-pay-"+mara.BuyerID, nil)
		return err
	}); err != nil {
		return err
	}
	same := 0
	for _, a := range answers {
		if a.Status == 202 && a.CheckoutID == answers[0].CheckoutID {
			same++
		}
	}
	s.mark(trace.DrillStep{By: trace.ByAPI, Text: fmt.Sprintf("%d answers name the same checkout", same), Mark: trace.MarkGood, Ref: answers[0].CheckoutID})
	s.say("The payment is collected.")
	return s.rivalThen(answers[0].CheckoutID)
}

func (s *stage) lateApproval() error {
	mara, jonah := s.buyers[0], s.buyers[1]
	if err := s.treat(mara, "answer_late"); err != nil {
		return err
	}
	s.say("Mara takes C-07 and pays. The payment service takes its time.")
	hold, err := s.take(mara)
	if err != nil {
		return err
	}
	slow, err := s.pay(mara, hold)
	if err != nil {
		return err
	}
	if err := s.until(s.acting, "the time to pay is over", func() (bool, error) { return time.Now().After(slow.PaymentDeadline), nil }); err != nil {
		return err
	}
	s.say("Mara's time to pay is over. Jonah takes the seat.")
	next, err := s.take(jonah)
	if err != nil {
		return err
	}
	if err := s.buys(jonah, next); err != nil {
		return err
	}
	s.say("The approval for Mara arrives, too late.")
	_, err = s.settled(s.acting, slow.CheckoutID)
	return err
}

// lostReply sends the checkout over a bare connection, so it can hang up with
// the answer unread.
func (s *stage) lostReply() error {
	mara := s.buyers[0]
	s.say("Mara takes C-07.")
	hold, err := s.take(mara)
	if err != nil {
		return err
	}
	s.say("Mara pays, and the connection drops.")
	path, key := "/holds/"+hold+"/checkout", "drill-pay-"+mara.BuyerID
	host := strings.TrimPrefix(s.Service, "http://")
	conn, err := local.Dial(s.acting, "tcp", host)
	if err != nil {
		return err
	}
	defer conn.Close()
	lost := trace.DrillRequest{Buyer: mara.Name, Does: "checkout", Key: key, SentMs: s.now()}
	if _, err := fmt.Fprintf(conn, "POST /v1/runs/%s%s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nIdempotency-Key: %s\r\nContent-Length: 0\r\n\r\n", s.run, path, host, mara.token, key); err != nil {
		return err
	}
	// It has to be stored, or there would be nothing to lose. Stop does not end
	// this: the request is out, and somebody has to find out what became of it.
	stored, enough := context.WithTimeout(context.WithoutCancel(s.acting), 5*time.Second)
	defer enough()
	if err := s.until(stored, "the checkout is stored", func() (bool, error) {
		state, err := s.seatState(stored)
		return state != "HELD", err
	}); err != nil {
		return err
	}
	conn.Close()
	lost.EndedMs = s.now()
	s.mu.Lock()
	s.requests = append(s.requests, lost)
	s.mu.Unlock()
	s.mark(trace.DrillStep{By: trace.ByBuyers, Text: "Mara's connection drops before the answer arrives", Mark: trace.MarkFault})
	s.say("Mara asks again with the same key.")
	// Also after stop: only the answer says which payment has to be waited for.
	again, err := s.command(mara, "checkout", path, key, nil)
	if err != nil {
		return err
	}
	if again.Status != 202 {
		return fmt.Errorf("the second try was answered %d %s", again.Status, again.Code)
	}
	s.mark(trace.DrillStep{By: trace.ByAPI, Text: "Mara asks again with the same key and gets the stored answer", Mark: trace.MarkGood, Ref: again.CheckoutID, RequestID: again.RequestID})
	return s.rivalThen(again.CheckoutID)
}

// rivalThen lets Jonah try for the seat while Mara's payment is under way, and
// waits until that is over.
func (s *stage) rivalThen(checkout string) error {
	if err := s.acting.Err(); err != nil {
		return err
	}
	if err := s.refused(s.buyers[1]); err != nil {
		return err
	}
	_, err := s.settled(s.acting, checkout)
	return err
}

func (s *stage) refused(b *buyer) error {
	a, err := s.hold(b)
	if err == nil && a.Code == "SEAT_UNAVAILABLE" {
		s.mark(trace.DrillStep{By: trace.ByAPI, Text: b.Name + " asks for the seat and is told that it is taken", Mark: trace.MarkRefused, RequestID: a.RequestID})
	}
	return err
}

func (s *stage) workerRestart() error {
	mara, jonah := s.buyers[0], s.buyers[1]
	// The provider ignores the first request, so the worker is still waiting for
	// an answer when it is killed.
	if err := s.treat(mara, "timeout_first"); err != nil {
		return err
	}
	s.say("A worker for this sale only is started.")
	pid, err := s.spare("/worker")
	if err != nil {
		return err
	}
	s.worker = pid
	s.origin = mono.Now()
	s.mark(trace.DrillStep{By: trace.ByHarness, Text: "The harness starts a worker for this sale", PID: pid})
	if err := s.acting.Err(); err != nil {
		return err
	}
	hold, err := s.take(mara)
	if err != nil {
		return err
	}
	slow, err := s.pay(mara, hold)
	if err != nil {
		return err
	}
	s.say("Mara pays. The worker asks the payment service and waits.")
	if err := s.until(s.acting, "the worker waits for the payment service", func() (bool, error) {
		sent, err := s.moneyRequests(s.acting)
		return len(sent) > 0, err
	}); err != nil {
		return err
	}
	s.say("The worker is killed.")
	killed, err := s.spare("/worker/kill")
	if err != nil {
		return err
	}
	s.worker, s.killed = 0, killed
	s.mark(trace.DrillStep{By: trace.ByHarness, Text: "The harness ends the worker's process", PID: killed, Mark: trace.MarkFault})
	if err := s.acting.Err(); err != nil {
		return err
	}
	s.say("Nobody is working on the payment. Jonah tries to get the seat.")
	if err := s.refused(jonah); err != nil {
		return err
	}
	if pid, err = s.spare("/worker"); err != nil {
		return err
	}
	s.worker = pid
	s.mark(trace.DrillStep{By: trace.ByHarness, Text: "The harness starts another worker", PID: pid, Mark: trace.MarkStart})
	s.say("Another worker is there. It may take the payment once the dead one's claim on it has run out.")
	_, err = s.settled(s.acting, slow.CheckoutID)
	return err
}

// watched is about the spectator, who sees the sale only through the stream.
func (s *stage) watched() error {
	mara, jonah := s.buyers[0], s.buyers[1]
	if err := s.treat(mara, "decline"); err != nil {
		return err
	}
	var before events.Snapshot
	if err := s.ask(s.acting, "GET", s.base+"/snapshot", nil, &before, 200); err != nil {
		return err
	}
	eye := newEye(before)
	defer func() { s.delivered = eye.messages }()
	s.say("A spectator connects and sees a free seat.")
	first, err := s.watch(eye)
	if err != nil {
		return err
	}
	defer first.CloseNow()
	s.origin = mono.Now()
	s.mark(trace.DrillStep{By: trace.BySpectator, Text: "A spectator starts watching"})
	hold, err := s.take(mara)
	if err != nil {
		return err
	}
	if err := eye.read(s.acting, first, func() bool { return eye.cursor >= 1 }); err != nil {
		return err
	}
	s.mark(trace.DrillStep{By: trace.BySpectator, Text: "The spectator sees that the seat is held"})
	s.say("The spectator's connection is cut. The sale goes on.")
	first.CloseNow() // no goodbye
	s.spectator = &trace.Watching{CutAfter: int64(eye.cursor)}
	s.mark(trace.DrillStep{By: trace.BySpectator, Text: fmt.Sprintf("The spectator's connection is cut after change %d", eye.cursor), Mark: trace.MarkFault})
	if err := s.buys(mara, hold); err != nil {
		return err
	}
	next, err := s.take(jonah)
	if err != nil {
		return err
	}
	if err := s.buys(jonah, next); err != nil {
		return err
	}
	// The log is written a moment after the booking, so wait until it has the sale.
	var after events.Snapshot
	if err := s.until(s.acting, "the sale is in the spectators' log", func() (bool, error) {
		err := s.ask(s.acting, "GET", s.base+"/snapshot", nil, &after, 200)
		return after.Counts.Sold == 1, err
	}); err != nil {
		return err
	}
	s.say("The spectator comes back and asks for what they missed.")
	known := len(eye.seen)
	s.spectator.Missed = int(after.Cursor - eye.cursor)
	s.mark(trace.DrillStep{By: trace.BySpectator, Text: fmt.Sprintf("The spectator is back and asks for everything after change %d", eye.cursor), Mark: trace.MarkStart})
	second, err := s.watch(eye)
	if err != nil {
		return err
	}
	defer second.CloseNow()
	if err := eye.read(s.acting, second, func() bool { return eye.cursor >= after.Cursor }); err != nil {
		return err
	}
	w := s.spectator
	w.CaughtUp, w.Twice, w.EndsAt, w.Digest, w.SeatsDigest = len(eye.seen)-known, eye.twice, int64(eye.cursor), eye.digest(), after.Digest
	s.mark(trace.DrillStep{By: trace.BySpectator, Text: fmt.Sprintf("%d missed changes arrive. The spectator sees the sold seat", w.CaughtUp), Mark: trace.MarkGood})
	return nil
}

// watch opens the live stream right after the last change this spectator has.
func (s *stage) watch(e *eye) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(s.acting, fmt.Sprintf("%s/stream?after=%d", s.base, e.cursor), &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{DialContext: local.Dial}}})
	return conn, err
}

// eye is what one spectator knows. It follows the published rules: skip what is
// known, never step over a gap.
type eye struct {
	run      string
	cursor   events.Cursor
	seats    map[string]events.Seat
	seen     []string
	twice    int
	messages int
}

func newEye(v events.Snapshot) *eye {
	e := &eye{run: v.RunID, cursor: v.Cursor, seats: map[string]events.Seat{}}
	for _, seat := range v.Seats {
		e.seats[seat.SeatID] = seat
	}
	return e
}

func (e *eye) read(ctx context.Context, conn *websocket.Conn, enough func() bool) error {
	for !enough() {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var m events.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		e.messages++
		if err := e.apply(m); err != nil {
			return err
		}
	}
	return nil
}

func (e *eye) apply(m events.Message) error {
	if m.RunID != e.run || m.Schema != events.Schema || m.Type == "resync" {
		return fmt.Errorf("an unexpected message: %s for %s", m.Type, m.RunID)
	}
	for _, change := range m.Events {
		if slices.Contains(e.seen, change.EventID) {
			e.twice++
		}
		if change.Cursor <= e.cursor {
			continue
		}
		seat := e.seats[change.SeatID]
		if change.Cursor != e.cursor+1 || change.Version != seat.Version+1 || change.From != seat.State {
			return fmt.Errorf("change %d does not follow change %d", change.Cursor, e.cursor)
		}
		seat = events.Seat{SeatID: change.SeatID, State: change.To, Version: change.Version}
		if change.To != "AVAILABLE" {
			seat.HoldID, seat.Buyer = change.HoldID, change.Buyer
		}
		e.seats[change.SeatID], e.cursor, e.seen = seat, change.Cursor, append(e.seen, change.EventID)
	}
	return nil
}

func (e *eye) digest() string {
	all := []events.Seat{}
	for _, seat := range e.seats {
		all = append(all, seat)
	}
	slices.SortFunc(all, func(a, b events.Seat) int { return strings.Compare(a.SeatID, b.SeatID) })
	return events.Digest(all)
}
