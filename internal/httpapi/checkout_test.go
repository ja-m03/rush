package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/payment"
	"rush/internal/provider"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s stack) checkout(t *testing.T, run, token, key, hold string) reply {
	t.Helper()
	return s.send(t, "POST", "/v1/runs/"+run+"/holds/"+hold+"/checkout",
		map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": key}, "")
}

func (s stack) outcome(t *testing.T, run, checkout string) (v booking.CheckoutView) {
	t.Helper()
	v, err := s.booking.CheckoutByID(context.Background(), run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (s stack) myOrder(t *testing.T, run, token string) reply {
	t.Helper()
	return s.send(t, "GET", "/v1/runs/"+run+"/orders/mine", map[string]string{"Authorization": "Bearer " + token}, "")
}

// settled waits until seat and money have both reached their end.
func (s stack) settled(t *testing.T, run, checkout string) booking.CheckoutView {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		v := s.outcome(t, run, checkout)
		if v.Status != "pending" && v.Settlement != "open" {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("still open: %+v", v)
		}
	}
}

// buy is one buyer's whole way to a started payment.
func (s stack) buy(t *testing.T, run string, b booking.Session, seat string) reply {
	t.Helper()
	held := s.hold(t, run, b.Token, "hold-"+b.BuyerID, seat)
	if held.status != 201 {
		t.Fatalf("%s could not hold %s: %+v", b.BuyerID, seat, held)
	}
	paying := s.checkout(t, run, b.Token, "pay-"+b.BuyerID, held.str("holdId"))
	if paying.status != 202 {
		t.Fatalf("%s could not check out: %+v", b.BuyerID, paying)
	}
	return paying
}

func (s stack) scenario(t *testing.T, run, buyer, name string) {
	t.Helper()
	if err := (&provider.Service{Pool: s.pool(t, s.payments, store.RoleProvider).Pool}).SetScenario(context.Background(), run, buyer, name); err != nil {
		t.Fatal(err)
	}
}

func (s stack) pool(t *testing.T, d testdb.DB, role string) *booking.Service {
	t.Helper()
	pool, err := store.Open(context.Background(), d.URL(role), 2, "test-helper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &booking.Service{Pool: pool}
}

// report is the independent verdict, with the provider's records included.
func (s stack) report(t *testing.T, run string) verify.Report {
	t.Helper()
	r, err := verify.Run(context.Background(), s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify), run)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// F09: a decline makes no order and moves no money, and the seat can be bought
// by the next buyer.
func TestF09DeclinedSeatIsSoldToSomebodyElse(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, load(t, "payments"))
	mara, jonah := buyers[0], buyers[1]
	s.scenario(t, run, mara.BuyerID, provider.Decline)
	paying := s.buy(t, run, mara, "C-07")
	first := s.settled(t, run, paying.str("checkoutId"))
	if first.Status != "declined" || first.OrderID != "" || first.Settlement != "nothing_owed" || first.EffectID != "" {
		t.Fatalf("declined checkout: %+v", first)
	}
	if r := s.myOrder(t, run, mara.Token); r.status != 404 || r.str("code") != "NO_ORDER" {
		t.Fatalf("a declined buyer has an order: %+v", r)
	}
	if r := s.checkout(t, run, mara.Token, "again-mara", paying.str("holdId")); r.status != 409 || r.str("checkoutId") != first.CheckoutID {
		t.Fatalf("second checkout of a declined hold: %+v", r)
	}
	second := s.settled(t, run, s.buy(t, run, jonah, "C-07").str("checkoutId"))
	if second.Status != "confirmed" || second.OrderID == "" || second.Settlement != "captured" {
		t.Fatalf("the next buyer: %+v", second)
	}
	if got := kinds(s.history(t, run, "C-07")); !slices.Equal(got, []string{"seat.held", "checkout.started", "payment.declined", "seat.held", "checkout.started", "seat.confirmed"}) {
		t.Fatalf("history: %v", got)
	}
	if r := s.report(t, run); r.Verdict != verify.OneWinner || *r.Payments != (verify.PaymentCounts{Requests: 3, Authorizations: 1, Captures: 1, Declines: 1}) {
		t.Fatalf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
	}
}

// The inspector of a seat gets every link of its story from one answer: who
// asked, by which request, until when, what was paid and what was repeated.
func TestSeatHistoryIsTheWholeChain(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "payments")
	m.Seats = []string{"C-07", "C-08"}
	run, buyers := s.newRun(t, m)
	mara, jonah := buyers[0], buyers[1]
	s.scenario(t, run, mara.BuyerID, provider.Decline)
	s.settled(t, run, s.buy(t, run, mara, "C-07").str("checkoutId"))
	first := s.hold(t, run, jonah.Token, "hold-"+jonah.BuyerID, "C-07")
	again := s.hold(t, run, jonah.Token, "hold-"+jonah.BuyerID, "C-07")
	if again.str("holdId") != first.str("holdId") || again.str("requestId") == first.str("requestId") {
		t.Fatalf("the repeat: %+v after %+v", again, first)
	}
	if r := s.hold(t, run, mara.Token, "too-late-1", "C-07"); r.status != 409 {
		t.Fatalf("the declined buyer got %+v", r)
	}
	sale := s.settled(t, run, s.checkout(t, run, jonah.Token, "pay-"+jonah.BuyerID, first.str("holdId")).str("checkoutId"))

	h := s.history(t, run, "C-07")
	if len(h.Holds) != 2 || h.Holds[0].BuyerID != mara.BuyerID || h.Holds[0].State != "DECLINED" || h.Holds[0].OrderID != "" ||
		h.Holds[1].BuyerID != jonah.BuyerID || h.Holds[1].State != "CONFIRMED" || h.Holds[1].OrderID != sale.OrderID {
		t.Fatalf("holds: %+v", h.Holds)
	}
	for _, x := range h.Holds {
		if x.CreatedAt.Location() != time.UTC || x.ClosedAt == nil || x.ClosedAt.Location() != time.UTC {
			t.Fatalf("times of this computer's zone: %+v", x)
		}
		if !x.ExpiresAt.After(x.CreatedAt) || x.PaymentDeadline == nil || !x.ClosedAt.Before(*x.PaymentDeadline) {
			t.Fatalf("deadlines: %+v", x)
		}
	}
	var told []string
	for _, p := range h.Payments {
		told = append(told, p.Kind+" "+p.Status)
		if p.Deliveries < 1 || p.AnsweredAt == nil || p.OperationKey == "" {
			t.Fatalf("payment: %+v", p)
		}
	}
	if !slices.Equal(told, []string{"authorize declined", "authorize approved", "capture captured"}) || h.Payments[2].EffectID != sale.EffectID || h.Payments[2].HoldID != h.Holds[1].HoldID {
		t.Fatalf("payments: %+v", h.Payments)
	}
	repeated := 0
	for _, a := range h.Attempts {
		if a.RequestID == "" {
			t.Fatalf("nobody knows which request this was: %+v", a)
		}
		if a.Replays > 0 {
			repeated++
			if a.Replays != 1 || a.RepeatedAt == nil || !a.RepeatedAt.After(a.DecidedAt) || a.RequestID != first.str("requestId") || a.HoldID != first.str("holdId") {
				t.Fatalf("the repeated command: %+v", a)
			}
		}
	}
	if repeated != 1 || len(h.Attempts) != 5 || len(h.Receipts) != 1 || h.Receipts[0].OrderID != sale.OrderID {
		t.Fatalf("%d repeated, attempts %+v, receipts %+v", repeated, h.Attempts, h.Receipts)
	}
	if other := s.history(t, run, "C-08"); len(other.Holds)+len(other.Payments)+len(other.Attempts)+len(other.Events) != 0 || other.Holds == nil || other.Payments == nil {
		t.Fatalf("a seat nobody asked for: %+v", other)
	}
}

// F06: the service commits, and the buyer never hears about it. The bytes of
// the answer are thrown away with the connection.
func TestF06LostReplyLeadsToTheSameOrder(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, load(t, "duel"))
	held := s.hold(t, run, buyers[0].Token, "hold-first", "C-07")

	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "POST /v1/runs/%s/holds/%s/checkout HTTP/1.1\r\nHost: 127.0.0.1\r\nAuthorization: Bearer %s\r\nIdempotency-Key: pay-once-1\r\nContent-Length: 0\r\n\r\n",
		run, held.str("holdId"), buyers[0].Token)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		seat, err := s.booking.Seat(context.Background(), run, "C-07")
		if err != nil {
			t.Fatal(err)
		}
		if seat.State != "HELD" {
			break // the command is durable, and nobody has read its answer
		}
		if time.Now().After(deadline) {
			t.Fatal("the command never arrived")
		}
	}
	conn.Close()

	replies := make([]reply, 20)
	var wg sync.WaitGroup
	for i := range replies {
		wg.Go(func() { replies[i] = s.checkout(t, run, buyers[0].Token, "pay-once-1", held.str("holdId")) })
	}
	wg.Wait()
	checkout := replies[0].str("checkoutId")
	for _, r := range replies {
		if r.status != 202 || !r.replayed || r.str("checkoutId") != checkout || checkout == "" {
			t.Fatalf("retries disagree: %+v and %+v", r, replies[0])
		}
	}
	v := s.settled(t, run, checkout)
	// A buyer who lost even that can ask with nothing but the session.
	order := s.myOrder(t, run, buyers[0].Token)
	if v.Status != "confirmed" || order.status != 200 || order.str("orderId") != v.OrderID || v.OrderID == "" {
		t.Fatalf("%+v and %+v", v, order)
	}
	// After the sale the same key still gets the original answer.
	if late := s.checkout(t, run, buyers[0].Token, "pay-once-1", held.str("holdId")); !late.replayed || late.str("checkoutId") != checkout {
		t.Fatalf("late retry: %+v", late)
	}
	s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
	if r := s.report(t, run); r.Verdict != verify.OneWinner || r.DistinctRefs != 1 || r.Payments.Captures != 1 || r.Payments.Authorizations != 1 {
		t.Fatalf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
	}
}

// F10 with the real worker and provider: A's approval arrives after B has
// bought the seat.
func TestF10LateApprovalIsVoidedAndLeavesTheNewOwnerAlone(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	till, err := openTill(s.DB, s.payments)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(till.close)
	// B has to finish in time, even on a busy machine, and A must not.
	m := load(t, "late-approval")
	m.PaymentTTLMs, till.service.Delay = 3000, 4500*time.Millisecond
	run, buyers := s.newRun(t, m)
	a, b := buyers[0], buyers[1]
	s.scenario(t, run, a.BuyerID, provider.AnswerLate)
	slow := s.buy(t, run, a, "C-07")
	due, err := time.Parse(time.RFC3339Nano, slow.str("paymentDeadline"))
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, s.Connect(t, store.RoleVerify), due)
	won := s.settled(t, run, s.buy(t, run, b, "C-07").str("checkoutId"))
	lost := s.settled(t, run, slow.str("checkoutId"))
	if won.Status != "confirmed" || won.Settlement != "captured" {
		t.Fatalf("B: %+v", won)
	}
	if lost.Status != "expired" || lost.Settlement != "voided" || lost.OrderID != "" {
		t.Fatalf("A: %+v", lost)
	}
	seat, err := s.booking.Seat(context.Background(), run, "C-07")
	if err != nil || seat.State != "CONFIRMED" || seat.HolderBuyerID != b.BuyerID || seat.OrderID != won.OrderID {
		t.Fatalf("seat: %+v %v", seat, err)
	}
	if r := s.checkout(t, run, a.Token, "a-tries-again", slow.str("holdId")); r.status != 409 || r.str("code") != booking.CodeCheckoutStarted {
		t.Fatalf("A checks out again: %+v", r)
	}
	if r := s.report(t, run); r.Verdict != verify.OneWinner || r.Payments.Captures != 1 || r.Payments.Voids != 1 || r.Payments.Authorizations != 2 {
		t.Fatalf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
	}
}

// The provider ignores the first request, or performs it and drops the reply.
// The buyer gets one order either way, and pays once.
func TestProviderFaultsEndInOneCapture(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{provider.TimeoutFirst, provider.LoseFirstReply, provider.AnswerLate, provider.ShuffledCallbacks} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			s := newStack(t)
			run, buyers := s.newRun(t, load(t, "payments"))
			s.scenario(t, run, buyers[0].BuyerID, fault)
			v := s.settled(t, run, s.buy(t, run, buyers[0], "C-07").str("checkoutId"))
			if v.Status != "confirmed" || v.Settlement != "captured" {
				t.Fatalf("%+v", v)
			}
			s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
			if fault == provider.ShuffledCallbacks { // eight announcements, for two operations
				var delivered int
				books := s.payments.Connect(t, store.RoleVerify)
				for deadline := time.Now().Add(15 * time.Second); delivered < 8; time.Sleep(20 * time.Millisecond) {
					if err := books.QueryRow(context.Background(), `SELECT count(*) FROM deliveries WHERE run_id = $1 AND outcome = 'acknowledged'`, run).Scan(&delivered); err != nil {
						t.Fatal(err)
					}
					if time.Now().After(deadline) {
						t.Fatalf("%d of 8 callbacks delivered", delivered)
					}
				}
			}
			r := s.report(t, run)
			if r.Verdict != verify.OneWinner || r.Payments.Captures != 1 || r.Payments.Authorizations != 1 {
				t.Fatalf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
			}
			if got := kinds(s.history(t, run, "C-07")); !slices.Equal(got, []string{"seat.held", "checkout.started", "seat.confirmed"}) {
				t.Fatalf("history: %v", got)
			}
			t.Logf("worker attempts: %d, requests at the provider: %d, captures: %d", v.PaymentCalls, r.Payments.Requests, r.Payments.Captures)
		})
	}
}

// lease takes exactly one job of the wanted kind.
func (s stack) lease(t *testing.T, kind payment.Kind) booking.Job {
	t.Helper()
	jobs, err := s.booking.Lease(context.Background(), "by-hand", 1, time.Minute)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != kind {
		t.Fatalf("wanted one %s job, got %+v %v", kind, jobs, err)
	}
	return jobs[0]
}

func (x *till) perform(t *testing.T, j booking.Job) payment.Result {
	t.Helper()
	r, err := x.client.Send(context.Background(), j.RunID, j.OperationKey, j.Request())
	if err != nil || !r.Final() {
		t.Fatalf("%+v %v", r, err)
	}
	return r
}

// deliver posts a callback exactly as the provider would.
func (x *till) deliver(t *testing.T, r payment.Result, secret string) (int, string) {
	t.Helper()
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", x.inbox.URL+"/payments/callbacks", bytes.NewReader(body))
	req.Header.Set(payment.SignatureHeader, payment.Sign(secret, body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer res.Body.Close()
	var out struct{ Effect, Code string }
	raw, _ := io.ReadAll(res.Body)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Errorf("%s", raw)
	}
	return res.StatusCode, out.Effect + out.Code
}

func pending(r payment.Result) payment.Result {
	r.Status, r.Reason, r.AuthorizationID, r.EffectID = payment.Pending, "", "", ""
	return r
}

// F11: the same news many times at once, and old news after new. Only the
// first final answer does anything.
func TestF11RepeatedAndOutOfOrderCallbacks(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
	version := func() int64 {
		seat, err := s.booking.Seat(context.Background(), run, "C-07")
		if err != nil {
			t.Fatal(err)
		}
		return seat.Version
	}
	storm := func(news ...payment.Result) (effects map[string]int) {
		effects = map[string]int{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 8 {
			for _, r := range news {
				wg.Go(func() {
					status, effect := till.deliver(t, r, callbackSecret)
					mu.Lock()
					defer mu.Unlock()
					effects[fmt.Sprint(status, " ", effect)]++
				})
			}
		}
		wg.Wait()
		return effects
	}

	approval := till.perform(t, s.lease(t, payment.Authorize))
	got := storm(approval, pending(approval))
	if got["200 order_confirmed"] != 1 || got["200 order_confirmed"]+got["200 repeated"]+got["200 none"] != 16 || got["200 none"] > 1 {
		t.Fatalf("approval: %v", got)
	}
	if v := s.outcome(t, run, paying.str("checkoutId")); v.Status != "confirmed" || v.Settlement != "open" || version() != 3 {
		t.Fatalf("after the approval: %+v, version %d", v, version())
	}
	capture := till.perform(t, s.lease(t, payment.Capture))
	got = storm(capture, pending(capture), approval, pending(approval))
	if got["200 settled"] != 1 || got["200 settled"]+got["200 repeated"]+got["200 none"] != 32 || got["200 none"] > 1 {
		t.Fatalf("capture: %v", got)
	}

	// News that cannot be true, or does not come from the provider.
	contradiction := approval
	contradiction.Status, contradiction.AuthorizationID = payment.Declined, ""
	cheaper := approval
	cheaper.AmountMinor = 1
	unasked := approval
	unasked.OperationKey = "chk_nobody:authorize"
	garbled := approval
	garbled.Status = "sold"
	for name, c := range map[string]struct {
		news   payment.Result
		secret string
		want   string
	}{
		"a decline after the approval": {contradiction, callbackSecret, "409 CONTRADICTION"},
		"another price":                {cheaper, callbackSecret, "409 CONTRADICTION"},
		"an operation nobody asked":    {unasked, callbackSecret, "404 UNKNOWN_OPERATION"},
		"an unknown status":            {garbled, callbackSecret, "422 INVALID_CALLBACK"},
		"a forged signature":           {approval, "somebody-elses-secret", "401 BAD_SIGNATURE"},
	} {
		status, code := till.deliver(t, c.news, c.secret)
		if fmt.Sprint(status, " ", code) != c.want {
			t.Errorf("%s: %d %s, want %s", name, status, code, c.want)
		}
	}
	if v := s.outcome(t, run, paying.str("checkoutId")); v.Status != "confirmed" || v.Settlement != "captured" || version() != 3 {
		t.Fatalf("in the end: %+v, version %d", v, version())
	}
	if r := s.report(t, run); r.Verdict != verify.OneWinner || r.Payments.Captures != 1 {
		t.Fatalf("%s %+v", r.Verdict, r.Checks)
	}
}

// F10 without any luck in timing: A's approval is delivered at every stage of
// B's purchase, and B never notices.
func TestF10LateApprovalAtEveryStageOfTheNextSale(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	m := load(t, "late-approval")
	m.PaymentTTLMs = 3000 // B has to finish in time, even on a busy machine
	for _, stage := range []string{"free", "held", "paying", "confirmed"} {
		run, buyers := s.newRun(t, m)
		s.buy(t, run, buyers[0], "C-07")
		late := till.perform(t, s.lease(t, payment.Authorize))
		waitUntil(t, s.Connect(t, store.RoleVerify), databaseTime(t, s.Connect(t, store.RoleVerify)).Add(time.Duration(m.PaymentTTLMs)*time.Millisecond))
		var hold reply
		if stage != "free" {
			hold = s.hold(t, run, buyers[1].Token, "b-holds-it", "C-07")
		}
		if stage == "paying" || stage == "confirmed" {
			if r := s.checkout(t, run, buyers[1].Token, "b-pays-for-it", hold.str("holdId")); r.status != 202 {
				t.Fatalf("%s: %+v", stage, r)
			}
		}
		if stage == "confirmed" {
			till.deliver(t, till.perform(t, s.lease(t, payment.Authorize)), callbackSecret)
		}
		before, err := s.booking.Seat(context.Background(), run, "C-07")
		if err != nil {
			t.Fatal(err)
		}
		if status, effect := till.deliver(t, late, callbackSecret); status != 200 || effect != booking.EffectVoidQueued {
			t.Fatalf("%s: the late approval got %d %s", stage, status, effect)
		}
		after, err := s.booking.Seat(context.Background(), run, "C-07")
		if err != nil {
			t.Fatal(err)
		}
		// With nobody on the seat, the late answer is what closes A's reservation.
		same := after.HoldID == before.HoldID && after.State == before.State && after.Version == before.Version
		if stage == "free" {
			same = after.State == "AVAILABLE"
		}
		if !same {
			t.Errorf("%s: the seat went from %+v to %+v", stage, before, after)
		}
		// Finish the rest: the void, and whatever B still has open.
		for {
			jobs, err := s.booking.Lease(context.Background(), "by-hand", 8, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) == 0 {
				break
			}
			for _, j := range jobs {
				till.deliver(t, till.perform(t, j), callbackSecret)
			}
		}
		if stage == "confirmed" {
			s.verified(t, run)
		}
		if r := s.report(t, run); r.Payments.Voids != 1 {
			t.Errorf("%s: %d voids", stage, r.Payments.Voids)
		}
	}
}

// F07 again, for checkout: it was sent in time and got the seat row too late.
func TestF07CheckoutIsJudgedWhenItGetsTheRow(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	observer := s.Connect(t, testdb.Superuser)
	m := shortLived(t)
	m.HoldTTLMs = 3000
	run, buyers := s.newRun(t, m)
	held := s.hold(t, run, buyers[0].Token, "hold-first", "C-07")
	expires, _ := time.Parse(time.RFC3339Nano, held.str("expiresAt"))
	release := s.blockSeats(t, run)
	var late reply
	var wg sync.WaitGroup
	wg.Go(func() { late = s.checkout(t, run, buyers[0].Token, "pay-late-1", held.str("holdId")) })
	s.waitBlocked(t, observer, 1)
	if now := databaseTime(t, observer); !now.Before(expires) {
		t.Fatal("the machine was too slow to send the checkout before the deadline")
	}
	waitUntil(t, observer, expires)
	release()
	wg.Wait()
	if late.status != 410 || late.str("code") != booking.CodeHoldExpired {
		t.Fatalf("%+v", late)
	}
	s.settled(t, run, s.buy(t, run, buyers[1], "C-07").str("checkoutId"))
	s.verified(t, run)
}

// Who may check out, what a second try gets, and what ends when payment starts.
func TestCheckoutRules(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	m := load(t, "duel")
	m.Seats = []string{"C-07", "C-08"}
	run, buyers := s.newRun(t, m)
	mara, jonah := buyers[0], buyers[1]
	held := s.hold(t, run, mara.Token, "hold-first", "C-07").str("holdId")
	expect := func(what string, r reply, status int, code string) {
		t.Helper()
		if r.status != status || r.str("code") != code {
			t.Errorf("%s: got %d %v, want %d %s", what, r.status, r.body, status, code)
		}
	}
	expect("somebody else's hold", s.checkout(t, run, jonah.Token, "jonah-pays", held), 403, booking.CodeNotHoldOwner)
	expect("no such hold", s.checkout(t, run, mara.Token, "mara-pays-0", "hold_2222222222222222"), 404, booking.CodeHoldNotFound)
	expect("malformed hold", s.checkout(t, run, mara.Token, "mara-pays-0", "x"), 404, booking.CodeHoldNotFound)
	expect("no key", s.send(t, "POST", "/v1/runs/"+run+"/holds/"+held+"/checkout", map[string]string{"Authorization": "Bearer " + mara.Token}, ""), 400, "IDEMPOTENCY_KEY_REQUIRED")
	expect("no session", s.send(t, "GET", "/v1/runs/"+run+"/orders/mine", nil, ""), 401, "SESSION_REQUIRED")

	paying := s.checkout(t, run, mara.Token, "mara-pays-1", held)
	expect("the first checkout", paying, 202, "")
	if paying.body["amountMinor"] != float64(m.PriceMinor) || paying.str("statusUrl") != "/v1/runs/"+run+"/checkouts/"+paying.str("checkoutId") {
		t.Errorf("answer: %+v", paying.body)
	}
	again := s.checkout(t, run, mara.Token, "mara-pays-2", held)
	expect("a second checkout under a new key", again, 409, booking.CodeCheckoutStarted)
	if again.str("checkoutId") != paying.str("checkoutId") {
		t.Errorf("the refusal names %s", again.str("checkoutId"))
	}
	expect("cancelling during payment", s.cancel(t, run, mara.Token, "cancel-1", held), 409, booking.CodePaymentStarted)
	expect("a rival during payment", s.hold(t, run, jonah.Token, "jonah-asks-1", "C-07"), 409, booking.CodeSeatUnavailable)
	expect("another seat during payment", s.hold(t, run, mara.Token, "mara-more-1", "C-08"), 409, booking.CodeBuyerHasHold)
	expect("order before the approval", s.myOrder(t, run, mara.Token), 404, "NO_ORDER")
	if status := s.send(t, "GET", paying.str("statusUrl"), nil, ""); status.status != 200 || status.str("status") != "pending" || status.str("orderId") != "" {
		t.Errorf("while pending: %+v", status)
	}

	till.deliver(t, till.perform(t, s.lease(t, payment.Authorize)), callbackSecret)
	till.deliver(t, till.perform(t, s.lease(t, payment.Capture)), callbackSecret)
	expect("cancelling a sale", s.cancel(t, run, mara.Token, "cancel-2", held), 409, booking.CodeBookingFinal)
	expect("a rival after the sale", s.hold(t, run, jonah.Token, "jonah-asks-2", "C-07"), 409, booking.CodeSeatUnavailable)
	expect("another seat after the sale", s.hold(t, run, mara.Token, "mara-more-2", "C-08"), 409, booking.CodeBuyerHasOrder)
	if r := s.report(t, run); r.Verdict != verify.OneWinner {
		t.Errorf("%s %+v", r.Verdict, r.Checks)
	}
}

// A buyer cancels and checks out at the same moment. One of them happens.
func TestCheckoutRacesCancellation(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	ended := map[int]int{}
	for range 15 {
		run, buyers := s.newRun(t, load(t, "duel"))
		held := s.hold(t, run, buyers[0].Token, "hold-first", "C-07").str("holdId")
		var paid, cancelled reply
		var wg sync.WaitGroup
		wg.Go(func() { paid = s.checkout(t, run, buyers[0].Token, "pay-now-1", held) })
		wg.Go(func() { cancelled = s.cancel(t, run, buyers[0].Token, "cancel-now", held) })
		wg.Wait()
		switch {
		case paid.status == 202 && cancelled.status == 409:
			if v := s.settled(t, run, paid.str("checkoutId")); v.Status != "confirmed" {
				t.Fatalf("%+v", v)
			}
			s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
		case paid.status == 409 && paid.str("code") == booking.CodeHoldCancelled && cancelled.status == 200:
			s.settled(t, run, s.buy(t, run, buyers[1], "C-07").str("checkoutId"))
		default:
			t.Fatalf("%+v and %+v", paid, cancelled)
		}
		ended[paid.status]++
		s.verified(t, run)
	}
	t.Logf("checkout came first %d times, cancellation %d times", ended[202], ended[409])
}

// F19 again, for payments: same labels, same keys, different runs.
func TestF19PaymentsOfDifferentRunsStayApart(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "duel")
	one, first := s.newRun(t, m)
	two, second := s.newRun(t, m)
	a, b := s.buy(t, one, first[0], "C-07"), s.buy(t, two, second[0], "C-07")
	x, y := s.settled(t, one, a.str("checkoutId")), s.settled(t, two, b.str("checkoutId"))
	if x.Status != "confirmed" || y.Status != "confirmed" || x.OrderID == y.OrderID || x.EffectID == y.EffectID {
		t.Fatalf("%+v and %+v", x, y)
	}
	if r := s.send(t, "GET", "/v1/runs/"+two+"/checkouts/"+x.CheckoutID, nil, ""); r.status != 404 {
		t.Fatalf("a checkout is visible in another run: %+v", r)
	}
	if r := s.myOrder(t, two, first[0].Token); r.status != 403 {
		t.Fatalf("a session reads another run's order: %+v", r)
	}
}

// Two workers never have the same job, and one that was overtaken is refused.
func TestJobLeases(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	ctx := context.Background()
	m := load(t, "collision")
	m.Seats = nil
	for i := range 40 {
		m.Seats = append(m.Seats, fmt.Sprintf("A-%02d", i+1))
	}
	run, buyers := s.newRun(t, m)
	for i, seat := range m.Seats {
		s.buy(t, run, buyers[i], seat)
	}
	// Somebody is busy with one job. The others must not wait for it.
	busy, err := s.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback(ctx)
	if _, err := busy.Exec(ctx, `SELECT FROM jobs ORDER BY available_at LIMIT 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	patient, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var mu sync.Mutex
	owner := map[string]string{}
	var jobs []booking.Job
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for {
				got, err := s.booking.Lease(patient, fmt.Sprint("worker-", i), 3, time.Minute)
				if err != nil || len(got) == 0 {
					if err != nil {
						t.Error(err)
					}
					return
				}
				mu.Lock()
				for _, j := range got {
					if owner[j.OperationKey] != "" {
						t.Errorf("%s was given to two workers", j.OperationKey)
					}
					owner[j.OperationKey] = fmt.Sprint("worker-", i)
				}
				jobs = append(jobs, got...)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(jobs) != 39 {
		t.Fatalf("%d jobs taken, want all but the busy one of 40", len(jobs))
	}
	if err := busy.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	s.lease(t, payment.Authorize)

	// The first worker goes silent, its lease runs out and a second one takes over.
	old := jobs[0]
	super := s.Connect(t, testdb.Superuser)
	if _, err := super.Exec(ctx, `UPDATE jobs SET lease_expires_at = now() WHERE operation_key = $1`, old.OperationKey); err != nil {
		t.Fatal(err)
	}
	taken := s.lease(t, payment.Authorize)
	if taken.OperationKey != old.OperationKey || taken.Token <= old.Token || taken.Attempt != 2 {
		t.Fatalf("%+v after %+v", taken, old)
	}
	answer := till.perform(t, old)
	if _, err := s.booking.Settle(ctx, answer, "reply", old.Token); !errors.Is(err, booking.ErrStaleLease) {
		t.Fatalf("the old worker's answer: %v", err)
	}
	if err := s.booking.Postpone(ctx, old, 0, booking.ResultNoAnswer, "still here", true); !errors.Is(err, booking.ErrStaleLease) {
		t.Fatalf("the old worker gives up: %v", err)
	}
	if v := s.outcome(t, run, old.CheckoutID); v.Status != "pending" {
		t.Fatalf("a stale answer had an effect: %+v", v)
	}
	if effect, err := s.booking.Settle(ctx, answer, "reply", taken.Token); err != nil || effect != booking.EffectConfirmed {
		t.Fatalf("%s %v", effect, err)
	}
}

// When the attempts run out the payment is reported as unresolved. It is not
// called a decline, the run does not pass, and reconciling it later finishes it.
func TestExhaustedPaymentsStayVisibleAndCanBeReconciled(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	ctx := context.Background()
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
	till.deliver(t, till.perform(t, s.lease(t, payment.Authorize)), callbackSecret)
	attempts := 0
	for {
		jobs, err := s.booking.Lease(ctx, "by-hand", 1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) == 0 {
			break
		}
		attempts++
		if err := s.booking.Postpone(ctx, jobs[0], 0, booking.ResultNoAnswer, "no clear answer", false); err != nil {
			t.Fatal(err)
		}
	}
	v := s.outcome(t, run, paying.str("checkoutId"))
	if attempts != 12 || v.Status != "confirmed" || v.Settlement != "unresolved" {
		t.Fatalf("after %d attempts: %+v", attempts, v)
	}
	// The seat stays sold. Only the clean verdict is gone.
	if r := s.report(t, run); r.Verdict != verify.Incomplete || !failed(r, "I4") {
		t.Fatalf("%s %+v", r.Verdict, r.Checks)
	}
	if n, err := s.booking.Reconcile(ctx, run); err != nil || n != 1 {
		t.Fatalf("reopened %d %v", n, err)
	}
	till.deliver(t, till.perform(t, s.lease(t, payment.Capture)), callbackSecret)
	if r := s.report(t, run); r.Verdict != verify.OneWinner || r.Payments.Captures != 1 {
		t.Fatalf("after reconciling: %s %+v", r.Verdict, r.Checks)
	}
}

func failed(r verify.Report, id string) bool {
	return slices.ContainsFunc(r.Checks, func(c verify.Check) bool { return c.ID == id && !c.OK })
}

// The verifier compares two databases. Damage either one and it must notice.
func TestVerifierNoticesDamagedSalesAndPayments(t *testing.T) {
	t.Parallel()
	s := newQuietSale(t)
	ctx := context.Background()
	if r := s.report(t, s.run); r.Verdict != verify.OneWinner || r.Payments.Voids != 1 || r.Payments.Captures != 1 {
		t.Fatalf("clean run: %s %+v %+v", r.Verdict, r.Payments, r.Checks)
	}
	bookings, books := s.Connect(t, testdb.Superuser), s.payments.Connect(t, testdb.Superuser)
	for _, conn := range []*pgx.Conn{bookings, books} {
		if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
			t.Fatal(err)
		}
	}
	const secondReceipt = `INSERT INTO receipt_ledger SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', seat_id, 'buyer-a', issued_at FROM receipt_ledger`
	for name, c := range map[string]struct {
		verdict, check  string
		booking, paying string
	}{
		"a second receipt for the seat":     {verify.Oversold, "I2", secondReceipt, ""},
		"an order without a receipt":        {verify.Incomplete, "I3", `DELETE FROM receipt_ledger`, ""},
		"an order for another buyer":        {verify.Incomplete, "I3", `UPDATE orders SET buyer_id = 'buyer-a'`, ""},
		"a sold seat without an order":      {verify.Incomplete, "I3", `DELETE FROM orders`, ""},
		"a checkout nobody asked for":       {verify.Incomplete, "I3", `DELETE FROM commands WHERE status = 202`, ""},
		"a seat back on sale after payment": {verify.Oversold, "I1", `UPDATE seats SET state = 'AVAILABLE', active_reservation_id = NULL`, ""},
		"confirmed after the deadline": {verify.Incomplete, "I5", `ALTER TABLE reservations DROP CONSTRAINT payment_settled_before_deadline;
			UPDATE reservations SET payment_deadline = closed_at WHERE state = 'CONFIRMED'`, ""},
		"a payment still open":           {verify.Incomplete, "I4", `UPDATE jobs SET state = 'OPEN', finished_at = NULL WHERE kind = 'capture'`, ""},
		"a price changed afterwards":     {verify.Incomplete, "I4", `UPDATE checkouts SET amount_minor = amount_minor + 1`, ""},
		"an order that was never paid":   {verify.Incomplete, "I4", "", `DELETE FROM settlements WHERE kind = 'capture'`},
		"an unpaid order nobody noticed": {verify.Incomplete, "I4", `DELETE FROM payment_answers WHERE status = 'captured'`, `DELETE FROM settlements WHERE kind = 'capture'`},
		"an approval nobody gave back":   {verify.Incomplete, "I4", "", `DELETE FROM settlements WHERE kind = 'void'`},
		"a captured payment, no order":   {verify.Incomplete, "I4", "", `UPDATE settlements SET kind = 'capture'`},
		"charged twice":                  {verify.Incomplete, "I4", "", `ALTER TABLE settlements DROP CONSTRAINT one_ending_per_authorization; INSERT INTO settlements SELECT run_id, 'eff_zzzzzzzzzzzzzzzz', authorization_id, kind, 'chk_zzzz:capture', created_at FROM settlements WHERE kind = 'capture'`},
		"a charge for nothing":           {verify.Incomplete, "I4", `DELETE FROM checkouts c USING reservations r WHERE r.reservation_id = c.reservation_id AND r.state = 'EXPIRED'`, ""},
		"an effect without approval":     {verify.Incomplete, "I4", "", `DELETE FROM authorizations`},
		"an attempt nobody recorded":     {verify.Incomplete, "I6", `DELETE FROM job_attempts WHERE operation_key LIKE '%:void'`, ""},
		"a replaced worker was believed": {verify.Incomplete, "I6", `UPDATE payment_answers SET lease_token = 1, source = 'reply' WHERE status = 'captured';
			INSERT INTO job_attempts SELECT run_id, operation_key, 2, 2, 'wrk_new', leased_at, lease_expires_at FROM job_attempts WHERE operation_key LIKE '%:capture';
			UPDATE jobs SET attempts = 2 WHERE kind = 'capture'`, ""},
		"the provider has lost its run": {verify.Incomplete, "I4", "", `DELETE FROM settlements; DELETE FROM authorizations; DELETE FROM operations`},
	} {
		tx, err := bookings.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ptx, err := books.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for db, script := range map[pgx.Tx]string{tx: c.booking, ptx: c.paying} {
			for _, sql := range strings.Split(script, ";") {
				if strings.TrimSpace(sql) == "" {
					continue
				}
				if _, err := db.Exec(ctx, sql); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
		r, err := verify.RunIn(ctx, tx, ptx, s.run)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if r.Verdict != c.verdict || !failed(r, c.check) {
			t.Errorf("%s: verdict %s, want %s with %s failing: %+v", name, r.Verdict, c.verdict, c.check, r.Checks)
		}
		tx.Rollback(ctx)
		ptx.Rollback(ctx)
	}
	// Not reading the provider at all is not a pass either.
	tx, err := bookings.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if r, err := verify.RunIn(ctx, tx, nil, s.run); err != nil || r.Verdict != verify.Incomplete || !failed(r, "I4") {
		t.Errorf("without the provider: %s %v", r.Verdict, err)
	}
}

type quietSale struct {
	stack
	run string
}

// newQuietSale is a finished run with one expired and voided payment and one
// order, in databases of its own.
func newQuietSale(t *testing.T) quietSale {
	t.Helper()
	s, till := quietStack(t)
	m := load(t, "late-approval")
	m.PaymentTTLMs = 3000 // the second buyer has to finish in time, even on a busy machine
	run, buyers := s.newRun(t, m)
	s.buy(t, run, buyers[0], "C-07")
	late := till.perform(t, s.lease(t, payment.Authorize))
	reader := s.Connect(t, store.RoleVerify)
	waitUntil(t, reader, databaseTime(t, reader).Add(time.Duration(m.PaymentTTLMs)*time.Millisecond))
	s.buy(t, run, buyers[1], "C-07")
	till.deliver(t, late, callbackSecret)
	for range 3 { // B's approval, A's void, B's capture
		jobs, err := s.booking.Lease(context.Background(), "by-hand", 1, time.Minute)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("%+v %v", jobs, err)
		}
		till.deliver(t, till.perform(t, jobs[0]), callbackSecret)
	}
	if v, err := s.booking.Seat(context.Background(), run, "C-07"); err != nil || v.State != "CONFIRMED" {
		t.Fatalf("the sale this test needs did not happen: %+v %v", v, err)
	}
	return quietSale{s, run}
}

// These run as the booking role with no application code in the way.
func TestDatabaseRefusesWhatCheckoutShouldNeverTry(t *testing.T) {
	t.Parallel()
	s := newQuietSale(t)
	pending, buyers := s.newRun(t, load(t, "duel"))
	s.buy(t, pending, buyers[0], "C-07")
	conn := s.Connect(t, store.RoleApp)
	for name, c := range map[string]struct{ code, constraint, sql, run string }{
		"a second order for the seat": {"23505", "one_order_per_seat", `INSERT INTO orders SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', seat_id, buyer_id, reservation_id, checkout_id, 'auth_x', now()
			FROM checkouts c WHERE run_id = $1 AND NOT EXISTS (SELECT FROM orders o WHERE o.checkout_id = c.checkout_id)`, s.run},
		"a second order for the buyer": {"23505", "one_order_per_buyer", `INSERT INTO orders SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', 'C-08', buyer_id, 'hold_x', checkout_id, 'auth_x', now() FROM orders WHERE run_id = $1`, s.run},
		"an order without a checkout":  {"23503", "", `INSERT INTO orders SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', seat_id, buyer_id, 'hold_x', checkout_id, 'auth_x', now() FROM checkouts WHERE run_id = $1`, pending},
		"a sale taken back":            {"23514", "reservations_only_move_forward", `UPDATE reservations SET state = 'EXPIRED' WHERE run_id = $1 AND state = 'CONFIRMED'`, s.run},
		"an expired payment confirmed": {"23514", "reservations_only_move_forward", `UPDATE reservations SET state = 'CONFIRMED' WHERE run_id = $1 AND state = 'EXPIRED'`, s.run},
		"a payment deadline extended":  {"23514", "reservations_only_move_forward", `UPDATE reservations SET payment_deadline = payment_deadline + interval '1 hour' WHERE run_id = $1`, pending},
		"confirmed at the deadline":    {"23514", "payment_settled_before_deadline", `UPDATE reservations SET state = 'CONFIRMED', closed_at = payment_deadline WHERE run_id = $1`, pending},
		"both a capture and a void": {"23505", "one_ending_per_checkout", `INSERT INTO jobs (run_id, operation_key, kind, checkout_id, authorization_id, created_at, available_at)
			SELECT run_id, 'another-key', 'void', checkout_id, authorization_id, now(), now() FROM jobs WHERE run_id = $1 AND kind = 'capture'`, s.run},
		"a second authorization": {"23505", "one_job_per_checkout_and_kind", `INSERT INTO jobs (run_id, operation_key, kind, checkout_id, created_at, available_at)
			SELECT run_id, 'another-key', 'authorize', checkout_id, now(), now() FROM jobs WHERE run_id = $1`, pending},
		"a second final answer": {"23505", "one_final_answer_per_operation", `INSERT INTO payment_answers SELECT run_id, operation_key, 'declined', 'X', NULL, NULL, 'callback', 'none', now()
			FROM payment_answers WHERE run_id = $1 AND status = 'approved'`, s.run},
		"changing the agreed price": {"42501", "", `UPDATE checkouts SET amount_minor = 1 WHERE run_id = $1`, s.run},
		"changing a payment key":    {"42501", "", `UPDATE jobs SET operation_key = 'another-key' WHERE run_id = $1`, s.run},
		"rewriting a receipt":       {"42501", "", `UPDATE receipt_ledger SET buyer_id = 'buyer-a' WHERE run_id = $1`, s.run},
		"erasing an order":          {"42501", "", `DELETE FROM orders WHERE run_id = $1`, s.run},
	} {
		_, err := conn.Exec(context.Background(), c.sql, c.run)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != c.code || (c.constraint != "" && pg.ConstraintName != c.constraint) {
			t.Errorf("%s: got %v, want %s %s", name, err, c.code, c.constraint)
		}
	}
}
