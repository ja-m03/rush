package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/admission"
	"rush/internal/booking"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
)

// crowd is a run with a waiting room for n buyers. Nobody dispatches unless
// the test does.
func crowd(t *testing.T, n int, q manifest.Queue, seats ...string) manifest.Manifest {
	t.Helper()
	m := load(t, "waiting-room")
	m.Queue, m.Seats, m.Buyers = &q, seats, nil
	for i := range n {
		m.Buyers = append(m.Buyers, manifest.Buyer{BuyerID: fmt.Sprintf("buyer-%04d", i+1), Alias: fmt.Sprint(i + 1), Name: fmt.Sprint("Buyer ", i+1), TargetSeat: seats[0]})
	}
	return m
}

var roomy = manifest.Queue{Slots: 3, WaitingLimit: 1000, GrantTTLMs: 60_000, AdmitPerSecond: 1000}

func (s stack) join(t *testing.T, run, token, key string) reply {
	t.Helper()
	return s.send(t, "POST", "/v1/runs/"+run+"/admissions", map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": key}, "")
}

func (s stack) place(t *testing.T, method, run, token string) reply {
	t.Helper()
	return s.send(t, method, "/v1/runs/"+run+"/admissions/me", map[string]string{"Authorization": "Bearer " + token}, "")
}

func (r reply) num(key string) int { v, _ := r.body[key].(float64); return int(v) }

func (s stack) dispatch(t *testing.T, run string) admission.Moved {
	t.Helper()
	moved, err := s.lines.Dispatch(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	return moved
}

// inLine lets buyers join one after another, so buyer i has ticket i+1.
func (s stack) inLine(t *testing.T, run string, buyers []booking.Session) {
	t.Helper()
	for i, b := range buyers {
		if r := s.join(t, run, b.Token, "join-"+b.BuyerID); r.status != 201 || r.num("ticket") != i+1 {
			t.Fatalf("%s: %+v", b.BuyerID, r)
		}
	}
}

// fair asks the verifier about the line only. The run may still be going on.
func (s stack) fair(t *testing.T, run string) {
	t.Helper()
	r := s.report(t, run)
	for _, id := range []string{"LINE", "I1", "I2", "I3", "I5"} {
		if failed(r, id) {
			t.Errorf("%s: %+v", id, r.Checks)
		}
	}
	if !slices.ContainsFunc(r.Checks, func(c verify.Check) bool { return c.ID == "LINE" }) {
		t.Error("the line was not checked")
	}
}

func (s stack) room(t *testing.T, run string) admission.Room {
	t.Helper()
	r, err := s.lines.Room(context.Background(), run, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func states(r admission.Room) (out []string) {
	for _, e := range r.Tickets {
		out = append(out, e.State)
	}
	return out
}

func wantStates(t *testing.T, r admission.Room, want ...string) {
	t.Helper()
	if got := states(r); !slices.Equal(got, want) {
		t.Errorf("tickets are %v, want %v", got, want)
	}
}

// Everybody arrives at once and four dispatchers compete. Tickets have no gaps,
// people are called in ticket order, and nobody is called twice.
func TestLineIsServedInTicketOrder(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots = 5
	run, buyers := s.newRun(t, crowd(t, 60, q, "C-07"))
	ctx, stop := context.WithCancel(context.Background())
	var dispatchers, wg sync.WaitGroup
	for range 4 {
		dispatchers.Go(func() {
			for ctx.Err() == nil {
				if _, err := s.lines.Dispatch(context.Background(), run); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for _, b := range buyers {
		wg.Go(func() {
			if r := s.join(t, run, b.Token, "join-once"); r.status != 201 {
				t.Errorf("%s: %+v", b.BuyerID, r)
				return
			}
			for range 2000 { // gives the place back as soon as it has it
				if r := s.place(t, "GET", run, b.Token); r.str("state") == admission.Admitted {
					s.place(t, "DELETE", run, b.Token)
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
			t.Errorf("%s was never called", b.BuyerID)
		})
	}
	wg.Wait()
	stop()
	dispatchers.Wait()
	s.fair(t, run)
	rows, err := s.Connect(t, store.RoleVerify).Query(context.Background(), `SELECT ticket FROM admission_grants WHERE run_id = $1 ORDER BY grant_no`, run)
	if err != nil {
		t.Fatal(err)
	}
	called, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil || len(called) != len(buyers) {
		t.Fatalf("%d called %v", len(called), err)
	}
	for i, ticket := range called {
		if ticket != i+1 {
			t.Fatalf("call %d went to ticket %d: %v", i+1, ticket, called)
		}
	}
}

// Retries, impatience, leaving and coming back: a place is kept, and never
// doubled or moved up.
func TestJoiningTwiceKeepsThePlace(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots = 1
	run, buyers := s.newRun(t, crowd(t, 3, q, "C-07"))
	a, b, c := buyers[0], buyers[1], buyers[2]

	var wg sync.WaitGroup
	replies := make([]reply, 12)
	for i := range replies { // half with one key, half with keys of their own
		key := "same-key"
		if i%2 == 1 {
			key = fmt.Sprint("other-key-", i)
		}
		wg.Go(func() { replies[i] = s.join(t, run, a.Token, key) })
	}
	wg.Wait()
	created := 0
	for _, r := range replies {
		if r.status == 201 {
			created++
		} else if r.status != 200 || !r.replayed {
			t.Errorf("%+v", r)
		}
		if r.num("ticket") != 1 {
			t.Errorf("ticket %v, want 1", r.body["ticket"])
		}
	}
	if created != 1 {
		t.Errorf("%d tickets created, want 1", created)
	}

	s.join(t, run, b.Token, "join-b-1")
	s.join(t, run, c.Token, "join-c-1")
	if r := s.place(t, "GET", run, c.Token); r.str("state") != admission.Waiting || r.num("ahead") != 2 || r.str("aheadFrom") != "database" {
		t.Errorf("C before anybody was called: %+v", r)
	}
	if r := s.place(t, "DELETE", run, b.Token); r.status != 200 || r.str("state") != admission.Left {
		t.Errorf("leaving: %+v", r)
	}
	if r := s.place(t, "DELETE", run, b.Token); r.status != 200 || r.str("state") != admission.Left || r.num("ticket") != 2 {
		t.Errorf("leaving twice: %+v", r)
	}
	if r := s.place(t, "GET", run, c.Token); r.num("ahead") != 1 {
		t.Errorf("C after B left: %+v", r)
	}
	if r := s.join(t, run, b.Token, "join-b-1"); r.status != 200 || r.str("state") != admission.Left || r.num("ticket") != 2 {
		t.Errorf("a late retry must report the old ticket, not make a new one: %+v", r)
	}
	if r := s.join(t, run, b.Token, "join-b-2"); r.status != 201 || r.num("ticket") != 4 || r.num("ahead") != 2 {
		t.Errorf("coming back goes to the end: %+v", r)
	}
	s.fair(t, run)
}

// A new ticket is told how many are in front without counting them. Whatever
// happens to the line at the same time, the number must be what a count gives.
func TestNewcomerKnowsHowManyAreAhead(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, crowd(t, 60, roomy, "C-07"))
	s.inLine(t, run, buyers[:20])
	told := make([]reply, 40)
	var wg sync.WaitGroup
	for i := range told {
		wg.Go(func() { told[i] = s.join(t, run, buyers[20+i].Token, "join-late") })
		if i%4 == 0 {
			wg.Go(func() { s.place(t, "DELETE", run, buyers[i/4].Token) })
		}
	}
	wg.Wait()
	conn := s.Connect(t, testdb.Superuser)
	for _, r := range told {
		// The ticket and every ending carry the number of the change that made them,
		// so the line can be counted as it was right after this one joined.
		var ahead int
		if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM queue_entries e, (SELECT revision FROM queue_entries WHERE run_id = $1 AND ticket = $2) mine
			WHERE e.run_id = $1 AND e.ticket < $2 AND (e.closed_at IS NULL OR e.revision > mine.revision)`, run, r.num("ticket")).Scan(&ahead); err != nil {
			t.Fatal(err)
		}
		if r.status != 201 || r.str("state") != admission.Waiting || r.str("aheadFrom") != "database" || r.num("ahead") != ahead || r.str("enqueuedAt") == "" {
			t.Errorf("%+v, want %d ahead", r, ahead)
		}
	}
	s.fair(t, run)
}

func TestNobodyClaimsBeforeTheirTurn(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots = 1
	run, buyers := s.newRun(t, crowd(t, 3, q, "C-07", "C-08"))
	refused := func(name string, r reply, status int, code string) {
		t.Helper()
		if r.status != status || r.str("code") != code {
			t.Errorf("%s: %+v, want %d %s", name, r, status, code)
		}
	}
	refused("no ticket", s.hold(t, run, buyers[0].Token, "too-early", "C-07"), 403, booking.CodeNotAdmitted)
	refused("not in line", s.place(t, "GET", run, buyers[0].Token), 404, "NOT_IN_LINE")
	refused("nothing to leave", s.place(t, "DELETE", run, buyers[0].Token), 404, "NOT_IN_LINE")
	refused("a stranger", s.join(t, run, "sess_"+strings.Repeat("a", 32), "join-strange"), 403, "UNKNOWN_SESSION")
	s.inLine(t, run, buyers)
	s.dispatch(t, run)
	refused("still waiting", s.hold(t, run, buyers[1].Token, "jump-line", "C-08"), 403, booking.CodeNotAdmitted)

	// Naming somebody else's ticket does nothing.
	auth := map[string]string{"Authorization": "Bearer " + buyers[2].Token, "Idempotency-Key": "join-again", "X-Ticket": "1"}
	if r := s.send(t, "POST", "/v1/runs/"+run+"/admissions?ticket=1&position=0", auth, `{"ticket":1}`); r.num("ticket") != 3 && r.status != 400 {
		t.Errorf("asked for ticket 1: %+v", r)
	}
	if r := s.send(t, "GET", "/v1/runs/"+run+"/admissions/me?ticket=1", auth, ""); r.num("ticket") != 3 || r.str("state") != admission.Waiting {
		t.Errorf("asked about ticket 1: %+v", r)
	}

	if r := s.hold(t, run, buyers[0].Token, "my-turn-now", "C-07"); r.status != 201 {
		t.Fatalf("the first in line: %+v", r)
	}
	if r := s.hold(t, run, buyers[0].Token, "too-early", "C-07"); r.status != 403 || !r.replayed {
		t.Errorf("an old answer must not change: %+v", r)
	}
	s.place(t, "DELETE", run, buyers[0].Token)
	s.dispatch(t, run)
	// A lost seat is not a lost turn.
	refused("the seat is taken", s.hold(t, run, buyers[1].Token, "want-C-07", "C-07"), 409, booking.CodeSeatUnavailable)
	if r := s.hold(t, run, buyers[1].Token, "want-C-08", "C-08"); r.status != 201 {
		t.Errorf("another seat with the same grant: %+v", r)
	}
	s.fair(t, run)

	open, others := s.newRun(t, load(t, "duel"))
	if r := s.join(t, open, others[0].Token, "join-open"); r.status != 200 || r.str("state") != admission.Open {
		t.Errorf("a run without a waiting room: %+v", r)
	}
	if r := s.send(t, "GET", "/v1/runs/"+open+"/admissions", nil, ""); r.status != 404 || r.str("code") != "NO_WAITING_ROOM" {
		t.Errorf("a run without a waiting room: %+v", r)
	}
}

// Abandonment: a grant nobody uses ends at its deadline and the next in line is
// called. What the late buyer already has stays theirs.
func TestGrantEndsOnTimeAndTakesNothingAway(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := manifest.Queue{Slots: 2, WaitingLimit: 10, GrantTTLMs: 900, AdmitPerSecond: 1000}
	run, buyers := s.newRun(t, crowd(t, 4, q, "C-07", "C-08"))
	reader := s.Connect(t, testdb.Superuser)
	s.inLine(t, run, buyers)
	if moved := s.dispatch(t, run); moved.Admitted != 2 {
		t.Fatalf("%+v", moved)
	}
	mine := s.place(t, "GET", run, buyers[0].Token)
	ends, err := time.Parse(time.RFC3339Nano, mine.str("grantExpiresAt"))
	if err != nil {
		t.Fatalf("%+v", mine)
	}
	held := s.hold(t, run, buyers[0].Token, "in-good-time", "C-07")
	if held.status != 201 {
		t.Fatalf("%+v", held)
	}
	// The second buyer asks in time but gets the seat's row only after the
	// grant has run out. That is too late.
	release := s.blockSeats(t, run)
	late := make(chan reply)
	go func() { late <- s.hold(t, run, buyers[1].Token, "too-late", "C-08") }()
	s.waitBlocked(t, reader, 1)
	if now := databaseTime(t, reader); !now.Before(ends) {
		t.Fatalf("the request was only sent at %v, the grant ended at %v", now, ends)
	}
	waitUntil(t, reader, ends)
	// Its place is kept while the claim is undecided, but the other one is not.
	if moved := s.dispatch(t, run); moved != (admission.Moved{Admitted: 1, Closed: 1}) {
		t.Errorf("one place free, one still claiming: %+v", moved)
	}
	release()
	if r := <-late; r.status != 410 || r.str("code") != booking.CodeGrantExpired {
		t.Errorf("decided after the deadline: %+v", r)
	}
	if r := s.place(t, "GET", run, buyers[1].Token); r.str("state") != admission.Lapsed {
		t.Errorf("a grant is over at its deadline, before anybody cleans up: %+v", r)
	}
	if moved := s.dispatch(t, run); moved != (admission.Moved{Admitted: 1, Closed: 1}) {
		t.Errorf("%+v", moved)
	}
	wantStates(t, s.room(t, run), "LAPSED", "LAPSED", "ADMITTED", "ADMITTED")

	paying := s.checkout(t, run, buyers[0].Token, "pay-later", held.str("holdId"))
	if paying.status != 202 {
		t.Fatalf("paying needs no grant: %+v", paying)
	}
	if v := s.settled(t, run, paying.str("checkoutId")); v.Status != "confirmed" {
		t.Errorf("%+v", v)
	}
	if r := s.join(t, run, buyers[1].Token, "come-back"); r.status != 201 || r.num("ticket") != 5 {
		t.Errorf("a new ticket at the end: %+v", r)
	}
	if r := s.join(t, run, buyers[0].Token, "come-back"); r.status != 409 || r.str("code") != booking.CodeBuyerHasOrder {
		t.Errorf("somebody with an order has no reason to queue: %+v", r)
	}
	s.fair(t, run)
}

func TestSelloutEndsTheLine(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots = 2
	run, buyers := s.newRun(t, crowd(t, 6, q, "C-07"))
	s.inLine(t, run, buyers[:5])
	s.dispatch(t, run)
	paying := s.buy(t, run, buyers[0], "C-07")
	s.dispatch(t, run) // a seat that is only being paid for may still come back
	wantStates(t, s.room(t, run), "ADMITTED", "ADMITTED", "WAITING", "WAITING", "WAITING")
	if v := s.settled(t, run, paying.str("checkoutId")); v.Status != "confirmed" {
		t.Fatalf("%+v", v)
	}
	if moved := s.dispatch(t, run); moved != (admission.Moved{Closed: 5}) {
		t.Errorf("%+v", moved)
	}
	r := s.room(t, run)
	wantStates(t, r, "SERVED", "SOLD_OUT", "SOLD_OUT", "SOLD_OUT", "SOLD_OUT")
	if r.SoldOutAt == nil || r.Waiting+r.Admitted != 0 {
		t.Errorf("%+v", r)
	}
	for name, got := range map[string]reply{
		"joining":                    s.join(t, run, buyers[5].Token, "join-late"),
		"claiming after the sellout": s.hold(t, run, buyers[2].Token, "hold-late", "C-07"),
	} {
		if got.status != 409 || got.str("code") != booking.CodeSoldOut {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := s.join(t, run, buyers[2].Token, "join-"+buyers[2].BuyerID); got.status != 200 || got.str("state") != admission.SoldOut {
		t.Errorf("the old ticket says how it ended: %+v", got)
	}
	s.verified(t, run)
}

// F18: the line has a hard end. Those who do not fit are told so, in a way that
// cannot be mistaken for a sold seat, and can come back.
func TestF18FullLineRefusesTheRest(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := manifest.Queue{Slots: 2, WaitingLimit: 5, GrantTTLMs: 60_000, AdmitPerSecond: 1000}
	run, buyers := s.newRun(t, crowd(t, 40, q, "C-07", "C-08"))
	replies := make([]reply, len(buyers))
	var wg sync.WaitGroup
	for i, b := range buyers {
		wg.Go(func() { replies[i] = s.join(t, run, b.Token, "join-once") })
	}
	wg.Wait()
	counts := map[int]int{}
	var outside, first booking.Session
	for i, r := range replies {
		counts[r.status]++
		switch {
		case r.num("ticket") == 1:
			first = buyers[i]
		case r.status == 429:
			outside = buyers[i]
			if r.str("code") != "QUEUE_FULL" || r.after != "1" || r.body["retryable"] != true {
				t.Errorf("%+v", r)
			}
		}
	}
	if counts[201] != 5 || counts[429] != 35 {
		t.Errorf("answers: %v, want 5 in line and 35 refused", counts)
	}
	s.dispatch(t, run)
	if r := s.join(t, run, outside.Token, "join-once"); r.status != 201 || r.num("ticket") != 6 {
		t.Errorf("the same key after a refusal: %+v", r)
	}
	if r := s.hold(t, run, first.Token, "first-hold", "C-07"); r.status != 201 {
		t.Errorf("%+v", r)
	}
	s.fair(t, run)
}

// F18 again, one level lower: with the line itself stuck, requests pile up only
// to a limit. Everybody else is answered at once, and buyers who are in go on.
func TestF18StuckLineDoesNotStopTheSale(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, crowd(t, atTheDoor+22, roomy, "C-07"))
	s.inLine(t, run, buyers[:2])
	s.dispatch(t, run)
	lock, err := s.Connect(t, testdb.Superuser).Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(context.Background(), `SELECT FROM queues WHERE run_id = $1 FOR UPDATE`, run); err != nil {
		t.Fatal(err)
	}
	answers := make(chan reply, len(buyers))
	for _, b := range buyers[2:] {
		go func() { answers <- s.join(t, run, b.Token, "join-once") }()
	}
	next := func() reply {
		t.Helper()
		select {
		case r := <-answers:
			return r
		case <-time.After(3 * time.Second):
			t.Fatal("nobody was answered for three seconds")
			return reply{}
		}
	}
	for range len(buyers) - 2 - atTheDoor { // the others may wait
		if r := next(); r.status != 429 || r.str("code") != "INTAKE_BUSY" || r.after != "1" {
			t.Errorf("%+v", r)
		}
	}
	paying := s.buy(t, run, buyers[0], "C-07")
	if v := s.settled(t, run, paying.str("checkoutId")); v.Status != "confirmed" {
		t.Errorf("%+v", v)
	}
	if r := s.place(t, "GET", run, buyers[1].Token); r.str("state") != admission.Admitted {
		t.Errorf("asking still works: %+v", r)
	}
	if len(answers) > 0 {
		t.Errorf("somebody got past a locked line: %+v", <-answers)
	}
	if err := lock.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	joined := 0
	for range atTheDoor {
		if r := next(); r.status == 201 {
			joined++
		} else {
			t.Errorf("%+v", r)
		}
	}
	if joined != atTheDoor {
		t.Errorf("%d of %d joined", joined, atTheDoor)
	}
	s.fair(t, run)
}

func TestAdmissionRateIsBounded(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := manifest.Queue{Slots: 50, WaitingLimit: 100, GrantTTLMs: 60_000, AdmitPerSecond: 4}
	run, buyers := s.newRun(t, crowd(t, 10, q, "C-07"))
	s.inLine(t, run, buyers)
	if a, b := s.dispatch(t, run), s.dispatch(t, run); a.Admitted != 4 || b.Admitted != 0 {
		t.Errorf("called %d and then %d at once, want 4 and 0", a.Admitted, b.Admitted)
	}
	reader := s.Connect(t, store.RoleVerify)
	waitUntil(t, reader, databaseTime(t, reader).Add(time.Second))
	if a := s.dispatch(t, run); a.Admitted != 4 {
		t.Errorf("called %d a second later, want 4", a.Admitted)
	}
	s.fair(t, run)
}

// A dispatcher that dies in the middle leaves nothing half done, and the next
// one needs nothing from it.
func TestDispatcherRestart(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	q := roomy
	q.Slots = 4
	run, buyers := s.newRun(t, crowd(t, 40, q, "C-07"))
	s.inLine(t, run, buyers)
	watcher, dispatcher := s.Connect(t, testdb.Superuser), stack{app: s.app + "-dispatcher"}
	cut := 0
	for round := range 10 {
		// Each round is a new process with its own connections, cut off while
		// it is busy. Between them, those who were called leave again.
		pool, err := store.Open(context.Background(), s.DB.URL(store.RoleApp), 2, dispatcher.app)
		if err != nil {
			t.Fatal(err)
		}
		ctx, die := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			(&admission.Service{Pool: pool}).KeepDispatching(ctx, time.Millisecond, slog.New(slog.DiscardHandler))
		}()
		release := func() {}
		if round%2 == 0 { // stop it with the queue row in its hands
			lock, err := s.Connect(t, testdb.Superuser).Begin(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := lock.Exec(context.Background(), `SELECT FROM queue_entries WHERE run_id = $1 AND state = 'WAITING' FOR UPDATE`, run); err != nil {
				t.Fatal(err)
			}
			release = func() { lock.Rollback(context.Background()) }
			for _, b := range buyers {
				if st, err := s.lines.Status(context.Background(), run, b.BuyerID); err == nil && st.State == admission.Admitted {
					go s.lines.Leave(context.Background(), run, b.BuyerID)
				}
			}
			dispatcher.waitBlocked(t, watcher, 1)
			cut++
		} else {
			time.Sleep(time.Duration(5+rand.IntN(20)) * time.Millisecond)
		}
		die()
		<-done
		pool.Close()
		release()
		s.fair(t, run)
	}
	for deadline := time.Now().Add(20 * time.Second); ; {
		s.dispatch(t, run)
		r := s.room(t, run)
		if r.Waiting+r.Admitted == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still %d waiting and %d admitted", r.Waiting, r.Admitted)
		}
		for _, e := range r.Tickets {
			if e.State == admission.Admitted {
				if _, err := s.lines.Leave(context.Background(), run, e.BuyerID); err != nil {
					t.Error(err)
				}
			}
		}
	}
	s.fair(t, run)
	if cut != 5 {
		t.Errorf("%d dispatchers were cut off while working, want 5", cut)
	}
}

// F19 for the line: the same buyers, keys and seats in two runs at once.
func TestF19LinesOfDifferentRunsStayApart(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots = 1
	m := crowd(t, 8, q, "C-07")
	var runs [2]string
	var people [2][]booking.Session
	var wg sync.WaitGroup
	for i := range runs {
		runs[i], people[i] = s.newRun(t, m)
	}
	for i := range runs {
		for _, b := range people[i] {
			wg.Go(func() { s.join(t, runs[i], b.Token, "same-key") })
		}
	}
	wg.Wait()
	if r := s.join(t, runs[1], people[0][0].Token, "same-key"); r.status != 403 {
		t.Errorf("a session of the other run: %+v", r)
	}
	s.dispatch(t, runs[0])
	if a, b := s.room(t, runs[0]), s.room(t, runs[1]); a.LastTicket != 8 || b.LastTicket != 8 || a.Admitted != 1 || b.Admitted != 0 {
		t.Errorf("run 1: %+v\nrun 2: %+v", a, b)
	}
	for i := range runs {
		s.fair(t, runs[i])
	}
}

// These run as the booking role with no application code in the way.
func TestDatabaseRefusesWhatTheLineShouldNeverTry(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	q := roomy
	q.Slots, q.WaitingLimit = 1, 3
	run, buyers := s.newRun(t, crowd(t, 4, q, "C-07", "C-08"))
	s.inLine(t, run, buyers[:3])
	s.dispatch(t, run)
	conn := s.Connect(t, store.RoleApp)
	const hold = `INSERT INTO reservations (run_id, reservation_id, seat_id, buyer_id, state, created_at, expires_at, ticket) `
	for name, c := range map[string]struct{ code, constraint, sql string }{
		"a second grant for a ticket":    {"23505", "one_grant_per_ticket", `INSERT INTO admission_grants SELECT run_id, 2, ticket, buyer_id, now(), now() + interval '1 minute' FROM admission_grants WHERE run_id = $1`},
		"a grant for another's ticket":   {"23503", "", `INSERT INTO admission_grants SELECT run_id, 2, 2, buyer_id, now(), now() + interval '1 minute' FROM admission_grants WHERE run_id = $1`},
		"two live tickets for one buyer": {"23505", "one_live_ticket_per_buyer", `INSERT INTO queue_entries SELECT run_id, 9, buyer_id, 'another-key', now(), 'WAITING', NULL, 9 FROM queue_entries WHERE run_id = $1 AND ticket = 2`},
		"a ticket back in line":          {"23514", "tickets_only_move_forward", `UPDATE queue_entries SET state = 'WAITING' WHERE run_id = $1 AND ticket = 1`},
		"another number on a ticket":     {"42501", "", `UPDATE queue_entries SET ticket = 0 WHERE run_id = $1 AND ticket = 3`},
		"more shoppers than places":      {"23514", "admitted_within_slots", `UPDATE queues SET admitted = 2 WHERE run_id = $1`},
		"a line over its limit":          {"23514", "line_within_limit", `UPDATE queues SET waiting = 4 WHERE run_id = $1`},
		"a claim without a ticket":       {"23514", "claim_needs_admission", hold + `SELECT run_id, 'hold_zzzzzzzzzzzzzzzz', 'C-07', 'buyer-0004', 'HELD', now(), now() + interval '1 minute', NULL FROM runs WHERE run_id = $1`},
		"a claim before the turn":        {"23514", "claim_needs_admission", hold + `SELECT run_id, 'hold_zzzzzzzzzzzzzzzz', 'C-07', 'buyer-0002', 'HELD', now(), now() + interval '1 minute', 2 FROM runs WHERE run_id = $1`},
		"a claim with another's ticket":  {"23514", "claim_needs_admission", hold + `SELECT run_id, 'hold_zzzzzzzzzzzzzzzz', 'C-07', 'buyer-0002', 'HELD', now(), now() + interval '1 minute', 1 FROM runs WHERE run_id = $1`},
		"a claim after the grant":        {"23514", "claim_needs_admission", hold + `SELECT run_id, 'hold_zzzzzzzzzzzzzzzz', 'C-07', buyer_id, 'HELD', expires_at, expires_at + interval '1 minute', 1 FROM admission_grants WHERE run_id = $1`},
		"rewriting a grant":              {"42501", "", `UPDATE admission_grants SET expires_at = expires_at + interval '1 day' WHERE run_id = $1`},
	} {
		_, err := conn.Exec(context.Background(), c.sql, run)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != c.code || (c.constraint != "" && pg.ConstraintName != c.constraint) {
			t.Errorf("%s: %v, want %s %s", name, err, c.code, c.constraint)
		}
	}
}

// The verifier must not take the service's word for it.
func TestVerifierNoticesDamagedLines(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	q := roomy
	q.Slots, q.AdmitPerSecond = 2, 3
	run, buyers := s.newRun(t, crowd(t, 5, q, "C-07", "C-08"))
	s.inLine(t, run, buyers[:4])
	s.dispatch(t, run)
	if r := s.hold(t, run, buyers[0].Token, "first-hold", "C-07"); r.status != 201 {
		t.Fatalf("%+v", r)
	}
	s.hold(t, run, buyers[2].Token, "too-early", "C-08")
	s.fair(t, run)
	conn, books := s.Connect(t, testdb.Superuser), s.payments.Connect(t, testdb.Superuser)
	if _, err := conn.Exec(context.Background(), `SET session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"a missing number":          {"LINE", `UPDATE queue_entries SET ticket = 9 WHERE ticket = 4`},
		"numbers against the clock": {"LINE", `UPDATE queue_entries SET enqueued_at = enqueued_at - interval '1 minute' WHERE ticket = 4`},
		"somebody was passed over": {"LINE", `UPDATE admission_grants SET ticket = 3, buyer_id = 'buyer-0003' WHERE ticket = 2;
			UPDATE queue_entries SET state = 'WAITING' WHERE ticket = 2; UPDATE queue_entries SET state = 'ADMITTED' WHERE ticket = 3`},
		"called in the wrong order":   {"LINE", `UPDATE admission_grants SET grant_no = 3 - grant_no + 10; UPDATE admission_grants SET grant_no = grant_no - 10`},
		"too many shoppers":           {"LINE", `ALTER TABLE queues DROP CONSTRAINT admitted_within_slots; UPDATE queues SET slots = 1`},
		"called too fast":             {"LINE", `UPDATE queues SET admit_per_second = 1`},
		"claimed before the grant":    {"LINE", `UPDATE admission_grants SET issued_at = issued_at + interval '10 seconds'`},
		"claimed with no ticket":      {"LINE", `UPDATE reservations SET ticket = NULL`},
		"claimed after leaving":       {"LINE", `UPDATE queue_entries e SET state = 'LEFT', closed_at = r.created_at FROM reservations r WHERE e.ticket = 1; UPDATE queues SET admitted = 1`},
		"a grant that disappeared":    {"LINE", `DELETE FROM admission_grants WHERE ticket = 2`},
		"a wrong counter":             {"LINE", `UPDATE queues SET waiting = waiting + 1`},
		"refused although it is time": {"I5", `INSERT INTO admission_grants SELECT run_id, 3, 3, 'buyer-0003', issued_at, expires_at FROM admission_grants WHERE ticket = 1; UPDATE queue_entries SET state = 'ADMITTED' WHERE ticket = 3`},
		"somebody is still waiting":   {"I8", `SELECT 1`},
	} {
		tx, err := conn.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ptx, err := books.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, sql := range strings.Split(c[1], ";") {
			if _, err := tx.Exec(context.Background(), sql); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		r, err := verify.RunIn(context.Background(), tx, ptx, run)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if r.Verdict != verify.Incomplete || !failed(r, c[0]) {
			t.Errorf("%s: verdict %s, want %s failing: %+v", name, r.Verdict, c[0], r.Checks)
		}
		tx.Rollback(context.Background())
		ptx.Rollback(context.Background())
	}
}

// cached connects a stack to the test Redis under a name of its own.
func (s stack) cached(t *testing.T, name string) (*admission.Line, *redis.Client) {
	t.Helper()
	url := os.Getenv("RUSH_TEST_REDIS_URL")
	if url == "" {
		t.Skip("no Redis here")
	}
	line, err := admission.NewLine(url, name, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	options, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(options)
	t.Cleanup(func() { forget(t, client, name); client.Close(); line.Close() })
	return line, client
}

// copyLine brings the copies up to date the way the service does: a round that
// Redis was too slow for is given up, and the next one makes up for it.
func (s stack) copyLine(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		err := s.lines.ProjectAll(context.Background())
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

// forget deletes one instance's keys and nothing else.
func forget(t *testing.T, client *redis.Client, name string) (deleted int64) {
	t.Helper()
	keys, err := client.Keys(context.Background(), "rush:"+name+":*").Result()
	if err == nil && len(keys) > 0 {
		deleted, err = client.Del(context.Background(), keys...).Result()
	}
	if err != nil {
		t.Error(err)
	}
	return deleted
}

// F15: the copy in Redis gives the same positions as the database through
// joining, leaving and being called, and after it is lost.
func TestF15PositionsSurviveLosingTheCache(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	name := "test-" + s.Name
	line, client := s.cached(t, name)
	s.lines.Line = line
	ctx := context.Background()
	q := roomy
	q.Slots = 4
	run, buyers := s.newRun(t, crowd(t, 50, q, "C-07"))
	other, strangers := s.newRun(t, crowd(t, 5, q, "C-07"))
	s.inLine(t, other, strangers)
	var project func()
	// A wrong position is an error at once. On a busy machine Redis can miss its
	// 200 ms, and then the database rightly answers until the next update.
	compare := func(stage, from string) {
		t.Helper()
		ahead, slow := 0, 0
		for try := 1; try == 1 || slow > 0; try++ {
			if try > 3 {
				t.Errorf("%s: %d positions still came from the database after three updates", stage, slow)
				return
			}
			if try > 1 {
				project()
			}
			ahead, slow = 0, 0
			for _, e := range s.room(t, run).Tickets {
				st, err := s.lines.Status(ctx, run, e.BuyerID)
				if err != nil {
					t.Fatal(err)
				}
				if e.State != admission.Waiting || st.Number != e.Ticket {
					continue
				}
				if from == "cache" && st.AheadFrom == "database" && *st.Ahead == int64(ahead) {
					slow++
				} else if st.AheadFrom != from || *st.Ahead != int64(ahead) {
					t.Errorf("%s: ticket %d has %d ahead from the %s, want %d from the %s", stage, e.Ticket, *st.Ahead, st.AheadFrom, ahead, from)
				}
				ahead++
			}
		}
		if ahead == 0 {
			t.Errorf("%s: nobody was waiting", stage)
		}
	}
	project = func() {
		t.Helper()
		var wg sync.WaitGroup
		for range 3 { // several processes keep the same copy
			wg.Go(func() {
				if err := s.lines.ProjectAll(ctx); err != nil {
					t.Log(err) // compare decides whether it mattered
				}
			})
		}
		wg.Wait()
		// A slower one may have arrived late with older changes. They are refused.
		if err := s.lines.ProjectAll(ctx); err != nil {
			t.Log(err) // compare decides whether it mattered
		}
	}
	s.inLine(t, run, buyers)
	compare("before the first copy", "database")
	project()
	compare("first copy", "cache")
	for round := range 6 {
		s.dispatch(t, run)
		for _, i := range rand.Perm(len(buyers))[:8] {
			b := buyers[i]
			if _, err := s.lines.Leave(ctx, run, b.BuyerID); err != nil {
				t.Fatal(err)
			}
			if i%2 == 0 {
				if _, _, err := s.lines.Join(ctx, run, b.BuyerID, fmt.Sprint("come-back-", round)); err != nil {
					t.Fatal(err)
				}
			}
		}
		project()
		compare(fmt.Sprint("round ", round), "cache")
	}

	before := s.room(t, run)
	_, built := line.Condition()
	if forget(t, client, name) == 0 {
		t.Fatal("there was no copy to lose")
	}
	compare("lost", "database")
	project()
	compare("rebuilt", "cache")
	if _, now := line.Condition(); now <= built {
		t.Error("the rebuild was not counted")
	}
	if after := s.room(t, run); !slices.Equal(states(before), states(after)) || before.LastTicket != after.LastTicket {
		t.Error("losing the cache changed the line")
	}
	s.fair(t, run)
	s.fair(t, other)
}

// Two services on one Redis server never read each other's copies, even for a
// run with the same name.
func TestF19CachesOfDifferentInstancesStayApart(t *testing.T) {
	t.Parallel()
	a, b := privateStack(t), privateStack(t)
	line, client := a.cached(t, "test-"+a.Name)
	a.lines.Line = line
	b.lines.Line, _ = b.cached(t, "test-"+b.Name)
	ctx := context.Background()
	for i, s := range []stack{a, b} {
		run, buyers := s.newRun(t, crowd(t, 4+i, roomy, "C-07"))
		s.inLine(t, run, buyers)
		s.copyLine(t)
	}
	forget(t, client, "test-"+a.Name)
	if keys, err := client.Keys(ctx, "rush:test-"+b.Name+":*").Result(); err != nil || len(keys) != 2 {
		t.Errorf("the other instance has %v %v, want its 2 keys untouched", keys, err)
	}
}

// Redis that does not answer costs a moment and nothing else.
func TestF15UnreachableCacheIsReportedAndIgnored(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	line, err := admission.NewLine("redis://127.0.0.1:1/0", "nobody", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer line.Close()
	lines := &admission.Service{Pool: s.lines.Pool, Line: line}
	run, buyers := s.newRun(t, crowd(t, 2, roomy, "C-07"))
	s.inLine(t, run, buyers)
	if err := lines.ProjectAll(context.Background()); err == nil {
		t.Error("there is no Redis on port 1")
	}
	if c, _ := line.Condition(); c != admission.CacheUnavailable {
		t.Errorf("condition %s", c)
	}
	if st, err := lines.Status(context.Background(), run, buyers[1].BuyerID); err != nil || *st.Ahead != 1 || st.AheadFrom != "database" {
		t.Errorf("%+v %v", st, err)
	}
	if r := s.send(t, "GET", "/health/ready", nil, ""); r.status != http.StatusOK {
		t.Errorf("%+v", r)
	}
}
