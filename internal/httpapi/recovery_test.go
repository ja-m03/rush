package httpapi_test

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/payment"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"
	"rush/internal/worker"
)

// These tests end a worker's goroutine without a word, which is as close to a
// crash as one process gets. `rush gate p07` kills real worker processes.

const shortLease = 1200 * time.Millisecond

// employ runs a worker until the returned function is called.
func (x *till) employ(b *booking.Service, name string) (dismiss func()) {
	w := worker.New(b, x.client, name, 4, slog.New(slog.DiscardHandler))
	w.SetLease(shortLease)
	w.RetryCap = 5 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	return func() { stop(); <-done }
}

// abandon lets a worker get to one boundary with each operation and vanish there.
func (x *till) abandon(t *testing.T, s stack, at booking.Boundary, operations ...string) {
	t.Helper()
	gone := make(chan string, len(operations))
	var once sync.Map
	dismiss := x.employ(&booking.Service{Pool: s.booking.Pool, Reached: func(b booking.Boundary, op string) {
		if b != at || !slices.Contains(operations, op) {
			return
		}
		if _, before := once.LoadOrStore(op, true); !before {
			gone <- op
			runtime.Goexit()
		}
	}}, "wrk_first")
	defer dismiss()
	for range operations {
		select {
		case <-gone:
		case <-time.After(10 * time.Second):
			t.Fatalf("no worker got to %s", at)
		}
	}
}

// F12 and F13, and the two moments around the commit: wherever a worker stops,
// the next one finishes the same payment, with the same effect.
func TestAbandonedAttemptsAreFinishedByTheNextWorker(t *testing.T) {
	t.Parallel()
	for _, at := range []booking.Boundary{booking.Leased, booking.Answered, booking.Uncommitted, booking.Committed} {
		t.Run(string(at), func(t *testing.T) {
			t.Parallel()
			s, till := quietStack(t)
			ctx := context.Background()
			type sale struct{ run, checkout, operation string }
			var sales []sale
			for _, kind := range []payment.Kind{payment.Capture, payment.Authorize} {
				run, buyers := s.newRun(t, load(t, "duel"))
				paying := s.buy(t, run, buyers[0], "C-07")
				s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
				if kind == payment.Capture { // this one has its approval already
					till.deliver(t, till.perform(t, s.lease(t, payment.Authorize)), callbackSecret)
				}
				id := paying.str("checkoutId")
				sales = append(sales, sale{run, id, id + ":" + string(kind)})
			}
			till.abandon(t, s, at, sales[0].operation, sales[1].operation)

			before := map[string]payment.Result{}
			for _, x := range sales {
				r, err := till.service.Lookup(ctx, x.run, x.operation)
				if (err == nil) != (at != booking.Leased) {
					t.Fatalf("the provider's record of %s: %v", x.operation, err)
				}
				before[x.operation] = r
			}
			stored := s.outcome(t, sales[1].run, sales[1].checkout)
			if want := map[bool]string{true: "confirmed", false: "pending"}[at == booking.Committed]; stored.Status != want || (stored.OrderID != "") != (want == "confirmed") {
				t.Fatalf("half a sale is visible: %+v", stored)
			}

			defer till.employ(&booking.Service{Pool: s.booking.Pool}, "wrk_second")()
			reader := s.Connect(t, store.RoleVerify)
			for _, x := range sales {
				v := s.settled(t, x.run, x.checkout)
				if v.Status != "confirmed" || v.Settlement != "captured" || (stored.OrderID != "" && x == sales[1] && v.OrderID != stored.OrderID) {
					t.Fatalf("%+v", v)
				}
				after, err := till.service.Lookup(ctx, x.run, x.operation)
				if err != nil || (at != booking.Leased && after != before[x.operation]) {
					t.Errorf("the effect changed from %+v to %+v %v", before[x.operation], after, err)
				}
				var workers []string
				var waited bool
				if err := reader.QueryRow(ctx, `SELECT array_agg(worker_id ORDER BY attempt), max(leased_at) >= min(lease_expires_at)
					FROM job_attempts WHERE run_id = $1 AND operation_key = $2`, x.run, x.operation).Scan(&workers, &waited); err != nil {
					t.Fatal(err)
				}
				want := []string{"wrk_first", "wrk_second"}
				if at == booking.Committed {
					want = want[:1]
				}
				if !slices.Equal(workers, want) || waited != (len(want) == 2) {
					t.Errorf("%s was taken by %v, after the lease ran out: %v", x.operation, workers, waited)
				}
				if r := s.report(t, x.run); r.Verdict != verify.OneWinner || r.Payments.Captures != 1 || r.Payments.Authorizations != 1 {
					t.Errorf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
				}
			}
		})
	}
}

// F23: the first worker comes back after the second one has finished the sale.
func TestF23ReturningWorkerChangesNothing(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	ctx := context.Background()
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
	jobs, err := s.booking.Lease(ctx, "wrk_first", 1, 300*time.Millisecond)
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	old, answer := jobs[0], till.perform(t, jobs[0])
	comeBack := func(when string) {
		if _, err := s.booking.Settle(ctx, answer, "reply", old.Token); !errors.Is(err, booking.ErrStaleLease) {
			t.Errorf("%s, the old worker's answer: %v", when, err)
		}
		for _, giveUp := range []bool{false, true} {
			if err := s.booking.Postpone(ctx, old, 0, booking.ResultNoAnswer, "still here", giveUp); !errors.Is(err, booking.ErrStaleLease) {
				t.Errorf("%s, the old worker hands the job back: %v", when, err)
			}
		}
	}
	// The job is still open here, so only the lease token can tell the two apart.
	var second booking.Job
	for end := time.Now().Add(5 * time.Second); second.Token == 0; time.Sleep(10 * time.Millisecond) {
		if jobs, err = s.booking.Lease(ctx, "wrk_second", 1, time.Minute); err != nil || time.Now().After(end) {
			t.Fatal("the lease never ran out ", err)
		}
		if len(jobs) == 1 {
			second = jobs[0]
		}
	}
	comeBack("while another worker has the job")
	if effect, err := s.booking.Settle(ctx, till.perform(t, second), "reply", second.Token); err != nil || effect != booking.EffectConfirmed {
		t.Fatalf("the new worker's answer: %s %v", effect, err)
	}
	defer till.employ(&booking.Service{Pool: s.booking.Pool}, "wrk_second")()
	settled := s.settled(t, run, paying.str("checkoutId"))
	comeBack("after everything was finished")
	if now := s.outcome(t, run, settled.CheckoutID); now != settled {
		t.Errorf("changed from %+v to %+v", settled, now)
	}
	if r := s.report(t, run); r.Verdict != verify.OneWinner {
		t.Errorf("%s %+v", r.Verdict, r.Checks)
	}
}

// F24: the provider keeps failing until a real worker has used up its tries.
// The sale stands, the money is reported as unresolved, and one reconciliation
// collects it under the same key.
func TestF24OutageLeavesAnUnresolvedCaptureUntilReconciled(t *testing.T) {
	t.Parallel()
	s, till := quietStack(t)
	ctx := context.Background()
	run, buyers := s.newRun(t, load(t, "duel"))
	if err := till.service.SetScenario(ctx, run, buyers[0].BuyerID, "capture_outage"); err != nil {
		t.Fatal(err)
	}
	paying := s.buy(t, run, buyers[0], "C-07")
	s.hold(t, run, buyers[1].Token, "hold-second", "C-07")
	defer till.employ(&booking.Service{Pool: s.booking.Pool}, "wrk_only")()
	v := s.settled(t, run, paying.str("checkoutId"))
	if v.Status != "confirmed" || v.Settlement != "unresolved" || v.OrderID == "" {
		t.Fatalf("%+v", v)
	}
	if r := s.report(t, run); r.Verdict != verify.Incomplete || !failed(r, "I4") || failed(r, "I6") || r.Payments.Captures != 0 {
		t.Fatalf("%s %+v", r.Verdict, r.Checks)
	}
	if n, err := s.booking.Reconcile(ctx, run); err != nil || n != 1 {
		t.Fatalf("reopened %d %v", n, err)
	}
	after := s.settled(t, run, v.CheckoutID)
	if after.Settlement != "captured" || after.OrderID != v.OrderID || after.PaymentCalls != 14 {
		t.Fatalf("%+v", after)
	}
	if r := s.report(t, run); r.Verdict != verify.OneWinner || r.Payments.Captures != 1 || r.Payments.Requests != 14 {
		t.Fatalf("%s %+v %+v", r.Verdict, r.Payments, r.Checks)
	}
}

// A worker that dies on the last try cannot say that the tries are used up.
// Somebody else has to notice.
func TestDyingOnTheLastTryIsNoticed(t *testing.T) {
	t.Parallel()
	s, _ := quietStack(t)
	ctx := context.Background()
	run, buyers := s.newRun(t, load(t, "duel"))
	paying := s.buy(t, run, buyers[0], "C-07")
	if _, err := s.Connect(t, testdb.Superuser).Exec(ctx, `UPDATE jobs SET attempts_allowed = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.booking.Lease(ctx, "wrk_first", 1, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if v := s.outcome(t, run, paying.str("checkoutId")); v.Settlement != "open" {
		t.Fatalf("%+v", v)
	}
	time.Sleep(80 * time.Millisecond)
	if jobs, err := s.booking.Lease(ctx, "wrk_second", 1, time.Minute); err != nil || len(jobs) != 0 {
		t.Fatalf("%+v %v", jobs, err)
	}
	if v := s.outcome(t, run, paying.str("checkoutId")); v.Settlement != "unresolved" {
		t.Errorf("%+v", v)
	}
}
