package httpapi_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"rush/internal/booking"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

// shortLived is the duel with the shortest hold the schema allows.
func shortLived(t *testing.T, seats ...string) manifest.Manifest {
	t.Helper()
	m := load(t, "duel")
	m.HoldTTLMs = 1000
	if len(seats) > 0 {
		m.Seats = seats
	}
	return m
}

func (s stack) cancel(t *testing.T, run, token, key, hold string) reply {
	t.Helper()
	return s.send(t, "POST", "/v1/runs/"+run+"/holds/"+hold+"/cancel",
		map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": key}, "")
}

func (s stack) history(t *testing.T, run, seat string) booking.History {
	t.Helper()
	h, err := s.booking.History(context.Background(), run, seat)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func kinds(h booking.History) (out []string) {
	for i, e := range h.Events {
		if e.SeatVersion != int64(i+1) {
			return append(out, fmt.Sprintf("gap at version %d", e.SeatVersion))
		}
		out = append(out, e.Kind)
	}
	return out
}

func (s stack) verified(t *testing.T, run string) {
	t.Helper()
	r, err := verify.Run(context.Background(), s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify), run)
	if err != nil || r.Verdict != verify.OneWinner {
		t.Fatalf("%s: %s %v %+v", run, r.Verdict, err, r.Checks)
	}
}

func databaseTime(t *testing.T, conn *pgx.Conn) (now time.Time) {
	t.Helper()
	if err := conn.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now.UTC()
}

func waitUntil(t *testing.T, conn *pgx.Conn, moment time.Time) time.Time {
	t.Helper()
	for {
		now := databaseTime(t, conn)
		if now.After(moment) {
			return now
		}
		time.Sleep(min(moment.Sub(now)+time.Millisecond, 50*time.Millisecond))
	}
}

// waitBlocked returns once this test's service has n sessions waiting for a
// lock inside PostgreSQL.
func (s stack) waitBlocked(t *testing.T, observer *pgx.Conn, n int) {
	t.Helper()
	blocked := 0
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if err := observer.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1 AND wait_event_type = 'Lock'`, s.app).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked == n {
			return
		}
	}
	t.Fatalf("%d requests were waiting in the database, want %d", blocked, n)
}

// blockSeats locks every seat of the runs from outside the service.
func (s stack) blockSeats(t *testing.T, runs ...string) (release func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT FROM seats WHERE run_id = ANY($1) FOR UPDATE`, runs); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// F07: two requests start while Mara's hold is live and wait for the seat row
// until it is not. Judged by when they started, Mara's cancellation would
// succeed and Jonah would be refused. Judged by when they got the row, the
// hold is over for both.
func TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := shortLived(t)
	m.HoldTTLMs = 3000 // both requests must arrive before the deadline, even on a busy machine
	run, buyers := s.newRun(t, m)
	observer := s.Connect(t, testdb.Superuser)
	first := s.hold(t, run, buyers[0].Token, "first-hold", "C-07")
	release := s.blockSeats(t, run)
	blockedAt := databaseTime(t, observer)

	var cancelled, claimed reply
	var wg sync.WaitGroup
	wg.Go(func() { cancelled = s.cancel(t, run, buyers[0].Token, "late-cancel", first.str("holdId")) })
	wg.Go(func() { claimed = s.hold(t, run, buyers[1].Token, "early-claim", "C-07") })
	s.waitBlocked(t, observer, 2)
	deadline, err := time.Parse(time.RFC3339Nano, first.str("expiresAt"))
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, observer, deadline.Add(100*time.Millisecond))
	releasedAt := databaseTime(t, observer)
	release()
	wg.Wait()

	if cancelled.status != 410 || cancelled.str("code") != booking.CodeHoldExpired {
		t.Errorf("late cancellation: %+v", cancelled)
	}
	if claimed.status != 201 || claimed.str("holdId") == first.str("holdId") {
		t.Errorf("claim after the deadline: %+v", claimed)
	}
	h := s.history(t, run, "C-07")
	if got := kinds(h); !slices.Equal(got, []string{"seat.held", "hold.expired", "seat.held"}) {
		t.Fatalf("history %v", got)
	}
	for _, a := range h.Attempts[1:] {
		if !a.ArrivedAt.Before(deadline) || a.DecidedAt.Before(releasedAt) {
			t.Errorf("%s did not span the deadline: arrived %v, deadline %v, decided %v", a.Operation, a.ArrivedAt, deadline, a.DecidedAt)
		}
	}
	s.verified(t, run)
	s.recordTimeline(t, run, deadline, blockedAt, releasedAt, h)
}

// recordTimeline writes the measured expiry race when a gate asks for it.
func (s stack) recordTimeline(t *testing.T, run string, deadline, blockedAt, releasedAt time.Time, h booking.History) {
	file := os.Getenv("RUSH_TIMELINE_OUT")
	if file == "" || t.Failed() {
		return
	}
	type moment struct {
		AtMs float64 `json:"atMs"` // relative to the deadline
		What string  `json:"what"`
	}
	names := map[string]string{"buyer-a": "Mara", "buyer-b": "Jonah"}
	verbs := map[string]string{"hold": "claim C-07", "cancel": "cancel the hold"}
	at := func(when time.Time, format string, args ...any) moment {
		return moment{float64(when.Sub(deadline).Microseconds()) / 1000, fmt.Sprintf(format, args...)}
	}
	moments := []moment{at(deadline, "The deadline passes. Both requests are still waiting"),
		at(blockedAt, "The test locks the seat row from outside"), at(releasedAt, "The test lets the row go")}
	for i, a := range h.Attempts {
		if i > 0 {
			moments = append(moments, at(a.ArrivedAt, "%s asks to %s and waits for the row", names[a.BuyerID], verbs[a.Operation]))
		}
		moments = append(moments, at(a.DecidedAt, "%s's request to %s is decided: %d %s", names[a.BuyerID], verbs[a.Operation], a.Status, a.Code))
	}
	for _, e := range h.Events {
		moments = append(moments, at(e.OccurredAt, "Seat version %d: %s, %s to %s, %s", e.SeatVersion, e.Kind, e.From, e.To, names[e.BuyerID]))
	}
	slices.SortStableFunc(moments, func(a, b moment) int { return cmp.Compare(a.AtMs, b.AtMs) })
	raw, err := json.MarshalIndent(map[string]any{"source": "measured", "scenario": "F07", "runId": run,
		"clock": "PostgreSQL clock_timestamp()", "deadline": deadline, "moments": moments}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// F08: for each of six overdue holds, two sweepers, a new buyer and the old
// owner's late cancellation all wait on the seat row together. Whoever gets it
// first, the old hold ends once and the new one survives.
func TestF08SweepersAndNewBuyerRaceForAnExpiredHold(t *testing.T) {
	t.Parallel()
	s := privateStack(t) // private, because a sweep covers every run
	ctx := context.Background()
	observer := s.Connect(t, testdb.Superuser)
	const rounds = 6
	m := shortLived(t)
	var runs [rounds]string
	var buyers [rounds][]booking.Session
	var old [rounds]reply
	for i := range rounds {
		runs[i], buyers[i] = s.newRun(t, m)
		old[i] = s.hold(t, runs[i], buyers[i][0].Token, "old-hold-1", "C-07")
	}
	waitUntil(t, observer, databaseTime(t, observer).Add(time.Second))
	release := s.blockSeats(t, runs[:]...)

	var swept [2]int
	var claims, cancels [rounds]reply
	var wg sync.WaitGroup
	for i := range swept {
		wg.Go(func() {
			n, err := s.booking.Sweep(ctx)
			if err != nil {
				t.Error(err)
			}
			swept[i] = n
		})
	}
	s.waitBlocked(t, observer, 2) // both already chose their six seats
	for i := range rounds {
		wg.Go(func() { claims[i] = s.hold(t, runs[i], buyers[i][1].Token, "new-buyer", "C-07") })
		wg.Go(func() { cancels[i] = s.cancel(t, runs[i], buyers[i][0].Token, "late-cancel", old[i].str("holdId")) })
	}
	s.waitBlocked(t, observer, 2+2*rounds)
	release()
	wg.Wait()

	bySweeper := 0
	for i := range rounds {
		if claims[i].status != 201 || cancels[i].status != 410 {
			t.Errorf("round %d: claim %+v, cancellation %+v", i, claims[i], cancels[i])
		}
		h := s.history(t, runs[i], "C-07")
		if got := kinds(h); !slices.Equal(got, []string{"seat.held", "hold.expired", "seat.held"}) {
			t.Fatalf("round %d: history %v", i, got)
		}
		if h.Events[1].CommandID == "" {
			bySweeper++
		}
		if seat, err := s.booking.Seat(ctx, runs[i], "C-07"); err != nil || seat.HoldID != claims[i].str("holdId") || seat.HolderBuyerID != "buyer-b" {
			t.Errorf("round %d: the new owner lost the seat: %+v %v", i, seat, err)
		}
		s.verified(t, runs[i])
	}
	if swept[0]+swept[1] != bySweeper {
		t.Errorf("sweepers report %d and %d closed, history shows %d", swept[0], swept[1], bySweeper)
	}
	t.Logf("%d expired holds, each closed once: %d by a sweeper, %d by a buyer's request that got there first", rounds, bySweeper, rounds-bySweeper)
}

func TestSweeperFreesASeatNobodyAsksFor(t *testing.T) {
	t.Parallel()
	s := privateStack(t)
	run, buyers := s.newRun(t, shortLived(t))
	s.hold(t, run, buyers[0].Token, "abandoned", "C-07")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.booking.KeepSweeping(ctx, 50*time.Millisecond, slog.New(slog.DiscardHandler))
	}()
	seat := booking.Seat{State: "HELD"}
	for deadline := time.Now().Add(4 * time.Second); seat.State == "HELD" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		seat, _ = s.booking.Seat(context.Background(), run, "C-07")
	}
	stop()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the sweeper did not stop")
	}
	h := s.history(t, run, "C-07")
	if seat.State != "AVAILABLE" || seat.Version != 2 || len(h.Events) != 2 || h.Events[1].Kind != "hold.expired" || h.Events[1].CommandID != "" {
		t.Fatalf("%+v %+v", seat, h.Events)
	}
}

// An old success is a record of the past. Repeating it takes nothing.
func TestOldKeyAfterExpiryReplaysAndTakesNothing(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, shortLived(t))
	mara, jonah := buyers[0].Token, buyers[1].Token
	first := s.hold(t, run, mara, "original-key", "C-07")
	waitUntil(t, s.Connect(t, testdb.Superuser), databaseTime(t, s.Connect(t, testdb.Superuser)).Add(time.Second))
	same := func(when string) {
		t.Helper()
		again := s.hold(t, run, mara, "original-key", "C-07")
		if again.status != 201 || !again.replayed || again.str("holdId") != first.str("holdId") ||
			again.str("expiresAt") != first.str("expiresAt") || again.str("commandId") != first.str("commandId") {
			t.Fatalf("%s: %+v, first %+v", when, again, first)
		}
	}
	same("expired, seat still unclaimed")
	if h := s.history(t, run, "C-07"); len(h.Events) != 1 {
		t.Fatalf("a replay changed the seat: %v", kinds(h))
	}
	second := s.hold(t, run, jonah, "jonahs-key", "C-07")
	if second.status != 201 {
		t.Fatalf("%+v", second)
	}
	same("expired, seat now Jonah's")
	if seat, err := s.booking.Seat(context.Background(), run, "C-07"); err != nil || seat.HoldID != second.str("holdId") || seat.Version != 3 {
		t.Fatalf("Jonah lost the seat: %+v %v", seat, err)
	}
	if fresh := s.hold(t, run, mara, "another-key", "C-07"); fresh.status != 409 || fresh.str("code") != booking.CodeSeatUnavailable {
		t.Fatalf("a new request must be judged now: %+v", fresh)
	}
	s.verified(t, run)
}

func TestOnlyTheOwnerCancels(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	run, buyers := s.newRun(t, load(t, "duel"))
	elsewhere, others := s.newRun(t, load(t, "duel"))
	mara, jonah := buyers[0].Token, buyers[1].Token
	hold := s.hold(t, run, mara, "maras-hold", "C-07").str("holdId")

	want := func(what string, r reply, status int, code string, replayed bool) {
		t.Helper()
		if r.status != status || r.str("code") != code || r.replayed != replayed || r.str("requestId") == "" {
			t.Errorf("%s: %+v, want %d %s", what, r, status, code)
		}
	}
	for i, replayed := range []bool{false, true} {
		want("another buyer", s.cancel(t, run, jonah, "not-yours", hold), 403, booking.CodeNotHoldOwner, replayed)
		if seat, err := s.booking.Seat(context.Background(), run, "C-07"); err != nil || seat.HoldID != hold || seat.Version != 1 {
			t.Fatalf("attempt %d changed the seat: %+v %v", i, seat, err)
		}
	}
	want("same label in another run", s.cancel(t, elsewhere, others[0].Token, "other-run-1", hold), 404, booking.CodeHoldNotFound, false)
	want("session from another run", s.cancel(t, run, others[0].Token, "other-run-2", hold), 403, "UNKNOWN_SESSION", false)
	want("no such hold", s.cancel(t, run, mara, "no-such-hold", "hold_2222222222222222"), 404, booking.CodeHoldNotFound, false)
	want("malformed hold", s.cancel(t, run, mara, "malformed-1", "nonsense"), 404, booking.CodeHoldNotFound, false)
	want("no key", s.cancel(t, run, mara, "", hold), 400, "IDEMPOTENCY_KEY_REQUIRED", false)
	want("no session", s.cancel(t, run, "", "no-session", hold), 401, "SESSION_REQUIRED", false)

	want("the owner", s.cancel(t, run, mara, "maras-cancel", hold), 200, "", false)
	want("the owner, repeated", s.cancel(t, run, mara, "maras-cancel", hold), 200, "", true)
	want("the owner, new key", s.cancel(t, run, mara, "maras-second", hold), 409, booking.CodeHoldCancelled, false)
	// The seat is Jonah's now. Repeating Mara's old commands must not touch it.
	won := s.hold(t, run, jonah, "jonahs-turn", "C-07")
	want("the next buyer", won, 201, "", false)
	want("old cancellation", s.cancel(t, run, mara, "maras-cancel", hold), 200, "", true)
	want("old hold", s.hold(t, run, mara, "maras-hold", "C-07"), 201, "", true)
	if seat, err := s.booking.Seat(context.Background(), run, "C-07"); err != nil || seat.HoldID != won.str("holdId") || seat.Version != 3 {
		t.Fatalf("%+v %v", seat, err)
	}
	s.verified(t, run)
}

// F04 and F05 for the second command.
func TestCancellationIsIdempotent(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	m := load(t, "duel")
	m.Seats = []string{"C-07", "C-08"}
	run, buyers := s.newRun(t, m)
	mara := buyers[0].Token
	first := s.hold(t, run, mara, "first-seat", "C-07").str("holdId")
	replies := make([]reply, 20)
	var wg sync.WaitGroup
	for i := range replies {
		wg.Go(func() { replies[i] = s.cancel(t, run, mara, "same-cancel", first) })
	}
	wg.Wait()
	fresh := 0
	for _, r := range replies {
		if r.status != 200 || r.str("commandId") != replies[0].str("commandId") || r.str("decidedAt") != replies[0].str("decidedAt") {
			t.Fatalf("answers differ: %+v and %+v", r, replies[0])
		}
		if !r.replayed {
			fresh++
		}
	}
	if h := s.history(t, run, "C-07"); fresh != 1 || !slices.Equal(kinds(h), []string{"seat.held", "hold.cancelled"}) {
		t.Fatalf("%d originals, history %v", fresh, kinds(h))
	}
	second := s.hold(t, run, mara, "second-seat", "C-08")
	if r := s.cancel(t, run, mara, "same-cancel", second.str("holdId")); r.status != 409 || r.str("code") != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("key reused for another hold: %+v", r)
	}
	if seat, err := s.booking.Seat(context.Background(), run, "C-08"); err != nil || seat.HoldID != second.str("holdId") {
		t.Fatalf("the second hold was touched: %+v %v", seat, err)
	}
}

// F21 with a hold that ran out: the old hold must not block its owner, and
// must not let them take two seats either.
func TestF21ExpiredHoldFreesItsBuyerForExactlyOneSeat(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	seats := []string{"C-06", "C-07", "C-08"}
	run, buyers := s.newRun(t, shortLived(t, seats...))
	mara := buyers[0].Token
	if first := s.hold(t, run, mara, "ran-out-1", "C-07"); first.status != 201 {
		t.Fatalf("%+v", first)
	}
	observer := s.Connect(t, testdb.Superuser)
	waitUntil(t, observer, databaseTime(t, observer).Add(time.Second))
	replies := make([]reply, len(seats))
	var wg sync.WaitGroup
	for i, seat := range seats {
		wg.Go(func() { replies[i] = s.hold(t, run, mara, "again-"+seat, seat) })
	}
	wg.Wait()
	won, refused := 0, 0
	for _, r := range replies {
		switch {
		case r.status == 201:
			won++
		case r.status == 409 && r.str("code") == booking.CodeBuyerHasHold:
			refused++
		}
	}
	if won != 1 || refused != len(seats)-1 {
		t.Fatalf("%d won, %d refused: %+v", won, refused, replies)
	}
}

// Mara's overdue hold is on the seat Jonah wants, and the other way round, so
// each claim needs both rows. Taken in different orders they would deadlock.
func TestSwappingExpiredSeatsDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	const rounds = 5
	var runs [rounds]string
	var buyers [rounds][]booking.Session
	for i := range rounds {
		runs[i], buyers[i] = s.newRun(t, shortLived(t, "C-07", "C-08"))
		s.hold(t, runs[i], buyers[i][0].Token, "maras-first", "C-07")
		s.hold(t, runs[i], buyers[i][1].Token, "jonahs-first", "C-08")
	}
	observer := s.Connect(t, testdb.Superuser)
	waitUntil(t, observer, databaseTime(t, observer).Add(time.Second))
	// One transaction per seat. The seats are let go one after the other, so two
	// requests that lock them in opposite orders meet every time, not by luck.
	block := func(seat string) (release func()) {
		tx, err := s.Connect(t, store.RoleOwner).Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(context.Background(), `SELECT FROM seats WHERE run_id = ANY($1) AND seat_id = $2 FOR UPDATE`, runs[:], seat); err != nil {
			t.Fatal(err)
		}
		return func() { tx.Rollback(context.Background()) }
	}
	releaseFirst, releaseSecond := block("C-07"), block("C-08")
	var replies [2 * rounds]reply
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Go(func() { replies[2*i] = s.hold(t, runs[i], buyers[i][0].Token, "mara-swaps", "C-08") })
		wg.Go(func() { replies[2*i+1] = s.hold(t, runs[i], buyers[i][1].Token, "jonah-swaps", "C-07") })
	}
	s.waitBlocked(t, observer, 2*rounds)
	releaseSecond()
	time.Sleep(250 * time.Millisecond) // somebody who took C-08 first now waits for C-07 with it
	releaseFirst()
	wg.Wait()
	for i, r := range replies {
		if r.status != 201 {
			t.Errorf("request %d: %+v", i, r)
		}
	}
	for _, run := range runs {
		s.verified(t, run)
	}
}

// A cancellation and a rival claim, released together. Either order is fine
// as long as the claim's answer matches it.
func TestCancellationRacesARivalClaim(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	tally := map[int]int{}
	for range 15 {
		run, buyers := s.newRun(t, load(t, "duel"))
		hold := s.hold(t, run, buyers[0].Token, "to-give-up", "C-07").str("holdId")
		var cancelled, claimed reply
		var wg sync.WaitGroup
		wg.Go(func() { cancelled = s.cancel(t, run, buyers[0].Token, "giving-up", hold) })
		wg.Go(func() { claimed = s.hold(t, run, buyers[1].Token, "waiting-1", "C-07") })
		wg.Wait()
		want := []string{"seat.held", "hold.cancelled"}
		if claimed.status == 201 {
			want = append(want, "seat.held")
		}
		if h := s.history(t, run, "C-07"); cancelled.status != 200 || (claimed.status != 201 && claimed.status != 409) || !slices.Equal(kinds(h), want) {
			t.Fatalf("cancel %+v, claim %+v, history %v", cancelled, claimed, kinds(h))
		}
		tally[claimed.status]++
		s.verified(t, run)
	}
	t.Logf("claims that found the seat free: %d, still held: %d", tally[201], tally[409])
}
