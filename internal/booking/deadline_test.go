package booking

import (
	"context"
	"fmt"
	"testing"
	"time"

	"rush/internal/manifest"
	"rush/internal/payment"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

func TestExpiryWinsAtTheExactDeadline(t *testing.T) {
	deadline := time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC)
	for offset, want := range map[time.Duration]bool{-time.Nanosecond: false, 0: true, time.Nanosecond: true} {
		if got := overdue(deadline.Add(offset), deadline); got != want {
			t.Errorf("%v from the deadline: overdue %v, want %v", offset, got, want)
		}
	}
}

// The same rule through every path that ends a hold, on a real database with
// the clock pinned one microsecond before the deadline and then exactly on it.
// One microsecond is the smallest step PostgreSQL stores.
func TestDeadlineIsExactOnEveryPath(t *testing.T) {
	t.Parallel()
	database := testdb.Protected(t) // private, because Sweep looks at every run
	ctx := context.Background()
	pool, err := store.Open(ctx, database.URL(store.RoleApp), 4, "deadline")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	verifier := database.Connect(t, store.RoleVerify)
	m, err := manifest.Load("duel")
	if err != nil {
		t.Fatal(err)
	}
	granted := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond) // overdue by the real clock, so Sweep looks
	deadline := granted.Add(time.Duration(m.HoldTTLMs) * time.Millisecond)

	type answer struct {
		status  int
		code    string
		version int64
	}
	for name, c := range map[string]struct {
		try        func(s *Service, run, hold string) (answer, error)
		before, at answer
	}{
		"rival claims": {func(s *Service, run, hold string) (answer, error) {
			out, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-b"}, "C-07", "rival-key")
			return answer{out.Status, out.Code, out.SeatVersion}, err
		}, answer{409, CodeSeatUnavailable, 1}, answer{201, "", 3}},
		"owner claims again": {func(s *Service, run, hold string) (answer, error) {
			out, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, "C-07", "again-key")
			return answer{out.Status, out.Code, out.SeatVersion}, err
		}, answer{409, CodeBuyerHasHold, 1}, answer{201, "", 3}},
		"owner cancels": {func(s *Service, run, hold string) (answer, error) {
			out, err := s.Cancel(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, hold, "cancel-key")
			return answer{out.Status, out.Code, out.SeatVersion}, err
		}, answer{200, "", 2}, answer{410, CodeHoldExpired, 2}},
		"sweeper passes": {func(s *Service, run, hold string) (answer, error) {
			_, err := s.Sweep(ctx)
			if err != nil {
				return answer{}, err
			}
			seat, err := s.Seat(ctx, run, "C-07")
			return answer{version: seat.Version}, err
		}, answer{version: 1}, answer{version: 2}},
	} {
		for moment, want := range map[time.Duration]answer{-time.Microsecond: c.before, 0: c.at} {
			clock := granted
			s := &Service{Pool: pool, clock: func() time.Time { return clock }}
			run, _, err := s.CreateRun(ctx, m, "test")
			if err != nil {
				t.Fatal(err)
			}
			first, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, "C-07", "first-key")
			if err != nil || first.Status != 201 || !first.ExpiresAt.Equal(deadline) {
				t.Fatalf("%s: first hold: %+v %v", name, first, err)
			}
			clock = deadline.Add(moment)
			got, err := c.try(s, run, first.HoldID)
			if err != nil || got != want {
				t.Errorf("%s, %v from the deadline: got %+v %v, want %+v", name, moment, got, err, want)
			}
			sound(t, verifier, run, fmt.Sprintf("%s, %v from the deadline", name, moment))
		}
	}
}

// sound requires every check to pass that does not need all buyers or the
// provider's records, neither of which these tests have.
func sound(t *testing.T, verifier *pgx.Conn, run, what string) {
	t.Helper()
	tx, err := verifier.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	r, err := verify.RunIn(context.Background(), tx, nil, run)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range r.Checks {
		if !check.OK && check.ID != "I8" && check.ID != "I4" {
			t.Errorf("%s: %+v", what, check)
		}
	}
}

// Checkout replaces the hold's deadline with its own. The hold's deadline still
// decides whether checkout may start. The payment's decides whether an approval
// still buys the seat.
func TestPaymentDeadlineIsExactOnEveryPath(t *testing.T) {
	t.Parallel()
	database := testdb.Protected(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, database.URL(store.RoleApp), 4, "payment-deadline")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	verifier := database.Connect(t, store.RoleVerify)
	m, err := manifest.Load("duel")
	if err != nil {
		t.Fatal(err)
	}
	m.PaymentTTLMs = 2 * m.HoldTTLMs // so the hold's own deadline passes while payment is open
	granted := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	holdEnds := granted.Add(time.Duration(m.HoldTTLMs) * time.Millisecond)
	started := holdEnds.Add(-time.Microsecond)
	deadline := started.Add(time.Duration(m.PaymentTTLMs) * time.Millisecond)

	answer := func(run, checkout string, status payment.Status) payment.Result {
		r := payment.Result{RunID: run, OperationKey: checkout + ":authorize", Kind: payment.Authorize, Status: status,
			PaymentID: checkout, AmountMinor: m.PriceMinor, Currency: m.Currency}
		if status == payment.Approved {
			r.AuthorizationID = "auth_aaaaaaaaaaaaaaaa"
		}
		return r
	}
	for name, c := range map[string]struct {
		try        func(s *Service, run string, first Outcome) (string, error)
		before, at string // what happened, and the seat afterwards
	}{
		"approval arrives": {func(s *Service, run string, first Outcome) (string, error) {
			return s.Settle(ctx, answer(run, first.CheckoutID, payment.Approved), "callback", 0)
		}, "order_confirmed CONFIRMED 3", "void_queued AVAILABLE 3"},
		"decline arrives": {func(s *Service, run string, first Outcome) (string, error) {
			return s.Settle(ctx, answer(run, first.CheckoutID, payment.Declined), "callback", 0)
		}, "seat_released AVAILABLE 3", "none AVAILABLE 3"},
		"rival claims": {func(s *Service, run string, first Outcome) (string, error) {
			out, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-b"}, "C-07", "rival-key")
			return fmt.Sprint(out.Status, out.Code), err
		}, "409SEAT_UNAVAILABLE PAYMENT_PENDING 2", "201 HELD 4"},
		"owner cancels": {func(s *Service, run string, first Outcome) (string, error) {
			out, err := s.Cancel(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, first.HoldID, "cancel-key")
			return fmt.Sprint(out.Status, out.Code), err
		}, "409PAYMENT_IN_PROGRESS PAYMENT_PENDING 2", "410HOLD_EXPIRED AVAILABLE 3"},
		"sweeper passes": {func(s *Service, run string, first Outcome) (string, error) {
			_, err := s.Sweep(ctx)
			return "swept", err
		}, "swept PAYMENT_PENDING 2", "swept AVAILABLE 3"},
	} {
		for moment, want := range map[time.Duration]string{-time.Microsecond: c.before, 0: c.at} {
			clock := granted
			s := &Service{Pool: pool, clock: func() time.Time { return clock }}
			run, _, err := s.CreateRun(ctx, m, "test")
			if err != nil {
				t.Fatal(err)
			}
			first, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, "C-07", "first-key")
			if err != nil {
				t.Fatal(err)
			}
			clock = started
			paid, err := s.Checkout(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, first.HoldID, "checkout-key")
			if err != nil || paid.Status != 202 || !paid.PaymentDeadline.Equal(deadline) {
				t.Fatalf("%s: checkout: %+v %v", name, paid, err)
			}
			clock = deadline.Add(moment)
			did, err := c.try(s, run, paid)
			if err != nil {
				t.Fatalf("%s, %v from the deadline: %v", name, moment, err)
			}
			seat, err := s.Seat(ctx, run, "C-07")
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(did, " ", seat.State, " ", seat.Version); got != want {
				t.Errorf("%s, %v from the deadline: got %q, want %q", name, moment, got, want)
			}
			sound(t, verifier, run, fmt.Sprintf("%s, %v from the payment deadline", name, moment))
		}
	}

	// Starting checkout is judged by the hold's deadline.
	clock := granted
	s := &Service{Pool: pool, clock: func() time.Time { return clock }}
	run, _, err := s.CreateRun(ctx, m, "test")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Hold(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, "C-07", "first-key")
	if err != nil {
		t.Fatal(err)
	}
	clock = holdEnds
	if out, err := s.Checkout(ctx, Actor{RunID: run, BuyerID: "buyer-a"}, first.HoldID, "checkout-key"); err != nil || out.Status != 410 || out.Code != CodeHoldExpired {
		t.Errorf("checkout at the hold's deadline: %+v %v", out, err)
	}
	sound(t, verifier, run, "checkout at the hold's deadline")
}
