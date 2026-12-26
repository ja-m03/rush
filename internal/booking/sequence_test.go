package booking

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rush/db"
	"rush/internal/id"
	"rush/internal/manifest"
	"rush/internal/model"
	"rush/internal/provider"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// shop is this package, a real database and a real payment provider, offered to
// the model one step at a time. Only the clock is a test's.
type shop struct {
	*Service
	payments *provider.Service
	verifier *pgxpool.Pool
	books    *pgxpool.Pool
	start    time.Time

	now    atomic.Int64 // since start, in nanoseconds. Every look at the clock moves it a microsecond
	run    string
	seats  []string
	buyers []string
	mu     sync.Mutex
	taken  map[string]Job // by operation and lease, as the worker was given it
}

func newShop(t *testing.T) *shop {
	t.Helper()
	bookings := testdb.New(t, store.RoleOwner, db.Migrations, store.RoleApp, store.RoleVerify)
	payments := testdb.New(t, store.RoleOwner, provider.Migrations, store.RoleProvider, store.RoleVerify)
	open := func(d testdb.DB, role string) *pgxpool.Pool {
		pool, err := store.Open(context.Background(), d.URL(role), 4, "sequences")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	s := &shop{verifier: open(bookings, store.RoleVerify), books: open(payments, store.RoleVerify),
		payments: &provider.Service{Pool: open(payments, store.RoleProvider)},
		// Far enough back that the database's own clock is past every deadline. Sweep
		// looks for candidates with that one, and decides with this one.
		start: time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Microsecond)}
	s.Service = &Service{Pool: open(bookings, store.RoleApp), clock: func() time.Time { return s.start.Add(time.Duration(s.now.Add(int64(time.Microsecond)))) }}
	return s
}

// open starts a fresh sale for one sequence.
func (s *shop) open(c model.Case) error {
	m, err := manifest.Load("duel")
	if err != nil {
		return err
	}
	m.HoldTTLMs, m.PaymentTTLMs = int(model.HoldTTL.Milliseconds()), int(model.PaymentTTL.Milliseconds())
	m.Seats, m.Buyers, s.seats, s.buyers, s.taken = nil, nil, nil, nil, map[string]Job{}
	for i := range c.Seats {
		m.Seats = append(m.Seats, fmt.Sprintf("C-%02d", i+1))
	}
	for i := range c.Buyers {
		m.Buyers = append(m.Buyers, manifest.Buyer{BuyerID: fmt.Sprintf("buyer-%d", i+1), Alias: string(rune('A' + i)), Name: fmt.Sprintf("Buyer %d", i+1), TargetSeat: m.Seats[0]})
	}
	s.seats = m.Seats
	for _, b := range m.Buyers {
		s.buyers = append(s.buyers, b.BuyerID)
	}
	s.start = s.start.Add(time.Duration(s.now.Swap(0)) + time.Second) // one sale after the other
	if s.run, _, err = s.CreateRun(context.Background(), m, "sequence"); err != nil {
		return err
	}
	for _, b := range c.Declines {
		if b < c.Buyers {
			if err := s.payments.SetScenario(context.Background(), s.run, s.buyers[b], provider.Decline); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *shop) Do(c model.Call, now time.Duration) (model.Got, error) {
	if s.now.Load() < int64(now) { // two calls at once share the moment
		s.now.Store(int64(now))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	who := Actor{RunID: s.run}
	if c.Op == model.OpHold || c.Op == model.OpCancel || c.Op == model.OpCheckout {
		who.BuyerID = s.buyers[c.Buyer]
	}
	told := func(out Outcome, err error) (model.Got, error) {
		if errors.Is(err, ErrKeyReused) {
			return model.Got{Answer: model.Answer{Refused: "KEY_REUSED"}}, nil
		}
		return model.Got{HoldID: out.HoldID, CheckoutID: out.CheckoutID,
			Answer: model.Answer{Status: out.Status, Code: out.Code, Version: out.SeatVersion, Replayed: out.Replayed}}, err
	}
	switch c.Op {
	case model.OpHold:
		return told(s.Hold(ctx, who, s.seats[c.Seat], c.Key))
	case model.OpCancel:
		return told(s.Cancel(ctx, who, c.HoldID, c.Key))
	case model.OpCheckout:
		return told(s.Checkout(ctx, who, c.HoldID, c.Key))
	case model.OpSweep:
		_, err := s.Sweep(ctx)
		return model.Got{}, err
	case model.OpReopen:
		_, err := s.Reconcile(ctx, s.run)
		return model.Got{}, err
	case model.OpTake:
		jobs, err := s.Lease(ctx, "wrk_sequences", 1, model.LeaseTTL)
		if err != nil || len(jobs) == 0 {
			return model.Got{}, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.taken[leaseOf(jobs[0].OperationKey, jobs[0].Token)] = jobs[0]
		return model.Got{Operation: jobs[0].OperationKey, Answer: model.Answer{Token: jobs[0].Token}}, nil
	}
	s.mu.Lock()
	job := s.taken[leaseOf(c.Operation, c.Token)]
	s.mu.Unlock()
	if c.Op == model.OpGiveBack {
		err := s.Postpone(ctx, job, 0, ResultNoAnswer, "nobody answered", false)
		return stale(model.Got{}, err)
	}
	// The rest needs the provider, which does the work at most once and then
	// says the same every time.
	did, err := s.payments.Perform(ctx, s.run, c.Operation, job.Request())
	if err != nil || c.Op == model.OpEffect {
		return model.Got{}, err
	}
	source, token := "reply", c.Token
	if c.Op == model.OpCallback {
		source, token = "callback", 0
	}
	effect, err := s.Settle(ctx, did.Result, source, token)
	return stale(model.Got{Answer: model.Answer{Effect: effect}}, err)
}

func leaseOf(operation string, token int64) string { return fmt.Sprint(operation, " ", token) }

func stale(g model.Got, err error) (model.Got, error) {
	if errors.Is(err, ErrStaleLease) {
		return model.Got{Answer: model.Answer{Refused: "STALE_LEASE"}}, nil
	}
	return g, err
}

func (s *shop) Seats() ([]model.GotSeat, error) {
	rows, err := s.verifier.Query(context.Background(), `SELECT state, version, coalesce(active_reservation_id, '') FROM seats WHERE run_id = $1 ORDER BY seat_id`, s.run)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.GotSeat])
}

// play compares one sequence with the model, and then has the separate verifier
// look at what is left of it in both databases.
func (s *shop) play(c model.Case) (map[string]int, error) {
	if err := s.open(c); err != nil {
		return nil, err
	}
	seen, diff, err := model.Run(c, s)
	if err != nil {
		return seen, err
	}
	if diff != nil {
		return seen, diff
	}
	r, err := verify.Run(context.Background(), s.verifier, s.books, s.run)
	if err != nil {
		return seen, err
	}
	if r.Verdict != verify.OneWinner {
		return seen, fmt.Errorf("both sides agree, but the verifier says %s: %+v", r.Verdict, r.Checks)
	}
	return seen, nil
}

// Every sequence that ever showed a mistake, on the real thing.
func TestStoredSequencesAreRight(t *testing.T) {
	t.Parallel()
	cases, err := model.Corpus()
	if err != nil || len(cases) < len(model.Flaws) {
		t.Fatalf("%d stored sequences, %v", len(cases), err)
	}
	s := newShop(t)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if _, err := s.play(c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Sequences nobody thought of. The first ones are always the same. RUSH_SEED
// starts somewhere else, and RUSH_SEQUENCES says how many. One that fails is
// made small and kept, so that TestStoredSequencesAreRight plays it from then on.
func TestSequencesAgreeWithTheModel(t *testing.T) {
	t.Parallel()
	first, count := uint64(1), 240
	if v, err := strconv.ParseUint(os.Getenv("RUSH_SEED"), 10, 64); err == nil {
		first = v
	}
	if v, err := strconv.Atoi(os.Getenv("RUSH_SEQUENCES")); err == nil {
		count = v
	}
	var next atomic.Int64
	var mu sync.Mutex
	seen, steps := map[string]int{}, 0
	var wg sync.WaitGroup
	for range 4 { // each with databases of its own, so nobody takes another's jobs
		s := newShop(t)
		wg.Go(func() {
			for {
				i := next.Add(1) - 1
				if i >= int64(count) || t.Failed() {
					return
				}
				c := model.Generate(first + uint64(i))
				did, err := s.play(c)
				if err != nil {
					keepFailure(t, s, c, err)
					return
				}
				mu.Lock()
				for k, n := range did {
					seen[k] += n
				}
				steps += len(c.Steps)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	t.Logf("%d sequences from seed %d, %d steps, reached: %v", count, first, steps, seen)
	if count >= 200 {
		for _, must := range reached { // a search that never gets anywhere finds nothing
			if seen[must] == 0 {
				t.Errorf("no sequence ever reached %q", must)
			}
		}
	}
}

var reached = []string{
	"hold: done", "hold: SEAT_UNAVAILABLE", "hold: BUYER_HAS_ACTIVE_HOLD", "hold: BUYER_ALREADY_BOOKED", "hold: the same answer again", "hold: KEY_REUSED",
	"cancel: done", "cancel: NOT_HOLD_OWNER", "cancel: HOLD_EXPIRED", "cancel: HOLD_ALREADY_CANCELLED", "cancel: PAYMENT_IN_PROGRESS", "cancel: BOOKING_CONFIRMED",
	"checkout: done", "checkout: HOLD_EXPIRED", "checkout: CHECKOUT_ALREADY_STARTED", "checkout: the same answer again",
	"take: done", "take: over from another worker", "reply: order_confirmed", "reply: seat_released", "reply: void_queued", "reply: settled", "reply: repeated", "reply: STALE_LEASE",
	"callback: order_confirmed", "callback: repeated", "two at once",
}

func keepFailure(t *testing.T, s *shop, c model.Case, why error) {
	small, tries := model.Shrink(c, 300, func(c model.Case) bool { _, err := s.play(c); return err != nil })
	_, after := s.play(small)
	if after == nil { // it needs luck as well, so keep what was seen
		small, after = c, why
	}
	small.Name = fmt.Sprintf("seed %d", c.Seed)
	small.Found = &model.Found{By: "the booking service on PostgreSQL", Steps: len(c.Steps), Tries: tries, Difference: after.Error()}
	dir := os.Getenv("RUSH_KEEP_SEQUENCES")
	if dir == "" {
		dir = filepath.Join("..", "model", "testdata", "sequences")
	}
	path, err := model.Keep(dir, fmt.Sprintf("seed-%d-%s", c.Seed, id.New("x")[2:8]), small)
	t.Errorf("seed %d: %v\nmade smaller: %d steps instead of %d: %v\nkept in %s %v", c.Seed, why, len(small.Steps), len(c.Steps), after, path, err)
}
