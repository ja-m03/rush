package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rush/internal/events"
	"rush/internal/store"
	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

var observedRuns atomic.Int64

// observedRows bounds what is written per table. The totals are always there.
const observedRows = 40

// observe writes down what a run left in the database when its test is over: the
// requests, the changes, the payment answers and the separate check, whatever it
// says. It does so only when RUSH_OBSERVE names a folder. `rush scenario` does.
func (s stack) observe(t *testing.T, run string, crowd ...trace.Audience) {
	dir := os.Getenv("RUSH_OBSERVE")
	if dir == "" {
		return
	}
	n := observedRuns.Add(1)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		conn := s.Connect(t, store.RoleVerify)
		table := func(sql string) map[string]any {
			var total int
			var rows json.RawMessage
			if err := conn.QueryRow(ctx, fmt.Sprintf(`SELECT count(*), coalesce(json_agg(t) FILTER (WHERE n <= %d), '[]') FROM (SELECT row_number() OVER () AS n, x.* FROM (%s) x) t`, observedRows, sql), run).Scan(&total, &rows); err != nil {
				t.Error("observing: ", err)
			}
			return map[string]any{"total": total, "first": rows}
		}
		// What the worker does all the time, and many tests do not need: show
		// spectators what has happened.
		if _, err := (&events.Projector{Pool: s.options.Pool}).Project(ctx, run); err != nil {
			t.Log("observing: ", err)
		}
		var o verify.Options
		if len(crowd) > 0 {
			o.Journal = &crowd[0]
		}
		r, err := verify.Complete(ctx, conn, s.payments.Connect(t, store.RoleVerify), run, o)
		if err != nil {
			t.Error("observing: ", err)
		}
		raw, err := json.MarshalIndent(map[string]any{
			"schema": 1, "source": "measured", "test": t.Name(), "passed": !t.Failed(), "runId": run,
			"requests": table(`SELECT buyer_id AS buyer, operation, idempotency_key AS key, seat_id AS seat, status, response->>'code' AS code, decided_at AS at,
				(SELECT count(*) FROM command_replays r WHERE r.run_id = c.run_id AND r.command_id = c.command_id) AS repeated FROM commands c WHERE run_id = $1 ORDER BY decided_at, command_id`),
			"changes": table(`SELECT seat_id AS seat, seat_version AS version, kind, buyer_id AS buyer, reservation_id AS hold, occurred_at AS at FROM domain_events WHERE run_id = $1 ORDER BY occurred_at, seat_id, seat_version`),
			"payments": table(`SELECT j.operation_key AS operation, j.state, j.attempts, a.status, a.source, a.effect, coalesce(a.effect_id, a.authorization_id) AS id, a.received_at AS at
				FROM jobs j LEFT JOIN payment_answers a USING (run_id, operation_key) WHERE j.run_id = $1 ORDER BY j.created_at, j.operation_key, a.received_at`),
			"check": r,
		}, "", " ")
		if err != nil {
			t.Error("observing: ", err)
		}
		name := strings.Map(func(r rune) rune {
			if strings.ContainsRune(`/\:*?"<>| `, r) {
				return '_'
			}
			return r
		}, t.Name())
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s.%d.json", name, n)), append(raw, '\n'), 0o644); err != nil {
			t.Error("observing: ", err)
		}
	})
}

// The complete check on a finished sale, on the same sale damaged in one place,
// and on what was there before. Nothing damaged is ever committed.
func TestCompleteCheckNoticesEveryKindOfDamage(t *testing.T) {
	t.Parallel()
	s := newQuietSale(t)
	s.project(t, s.run)
	ctx := context.Background()
	verifier, reader := s.Connect(t, store.RoleVerify), s.payments.Connect(t, store.RoleVerify)
	before, err := verify.Keep(ctx, verifier, reader, s.run)
	if err != nil || len(before.Orders) != 1 || len(before.Effects) != 2 {
		t.Fatalf("%+v %v", before, err)
	}
	clean, err := verify.Complete(ctx, verifier, reader, s.run, verify.Options{Before: &before})
	if err != nil || clean.Verdict != verify.OneWinner || clean.ExitCode() != 0 || len(clean.Invariants) != 8 || len(clean.Unresolved) != 0 {
		t.Fatalf("a clean sale: %+v %v", clean, err)
	}
	for _, v := range clean.Invariants {
		if v.Status != verify.Holds || len(v.Checks) == 0 {
			t.Fatalf("%s: %+v", v.ID, v)
		}
	}
	if _, err := verify.Complete(ctx, verifier, reader, "run_aaaaaaaaaaaaaaaa", verify.Options{}); err == nil || !strings.Contains(err.Error(), "no such run") {
		t.Fatalf("a run that does not exist: %v", err)
	}
	if _, err := verify.Keep(ctx, verifier, reader, "run_aaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("something was written down about a run that does not exist")
	}
	other := before
	other.RunID = "run_aaaaaaaaaaaaaaaa"
	if _, err := verify.Complete(ctx, verifier, reader, s.run, verify.Options{Before: &other}); err == nil {
		t.Fatal("the notes of another run were accepted")
	}

	bookings, books := s.Connect(t, "postgres"), s.payments.Connect(t, "postgres")
	for _, conn := range []*pgx.Conn{bookings, books} {
		if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		verdict, invariant, check string
		booking, paying           string
		unresolved                int
	}{
		"a second receipt for the seat":     {verify.Oversold, "I2", "I2", `INSERT INTO receipt_ledger SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', seat_id, 'buyer-a', issued_at FROM receipt_ledger`, "", 0},
		"an owner nobody sold to":           {verify.Incomplete, "I3", "I3", `UPDATE orders SET buyer_id = 'buyer-a'`, "", 0},
		"a change that is missing":          {verify.Incomplete, "I1", "STEPS", `DELETE FROM domain_events WHERE seat_version = 2`, "", 0},
		"a gap in the version numbers":      {verify.Incomplete, "I1", "STEPS", `UPDATE domain_events SET seat_version = seat_version + 1 WHERE seat_version = 6`, "", 0},
		"a change that is not allowed":      {verify.Incomplete, "I1", "STEPS", `ALTER TABLE domain_events DROP CONSTRAINT event_transition; UPDATE domain_events SET kind = 'hold.expired' WHERE kind = 'payment.expired'`, "", 0},
		"a payment that is missing":         {verify.Incomplete, "I4", "I4", "", `DELETE FROM settlements WHERE kind = 'capture'`, 0},
		"a refusal that was not true":       {verify.Incomplete, "I5", "I5", `INSERT INTO commands SELECT run_id, buyer_id, 'hold', 'made-up-key', 'cmd_zzzzzzzzzzzzzzzz', fingerprint, 409, '{"code": "SEAT_UNAVAILABLE"}', seat_id, NULL, now() + interval '1 hour', now() + interval '1 hour', 1 FROM commands WHERE operation = 'hold' AND buyer_id = 'buyer-b'`, "", 0},
		"an order that was replaced":        {verify.Incomplete, "I6", "KEPT", `UPDATE orders SET order_id = 'ord_zzzzzzzzzzzzzzzz'; UPDATE receipt_ledger SET order_id = 'ord_zzzzzzzzzzzzzzzz'`, "", 0},
		"another effect than before":        {verify.Incomplete, "I6", "KEPT", `UPDATE payment_answers SET effect_id = 'eff_zzzzzzzzzzzzzzzz' WHERE status = 'captured'`, `UPDATE settlements SET effect_id = 'eff_zzzzzzzzzzzzzzzz' WHERE kind = 'capture'`, 0},
		"the end of the log cut off":        {verify.Incomplete, "I7", "REPLAY", `DELETE FROM stream_events WHERE cursor = (SELECT max(cursor) FROM stream_events)`, "", 0},
		"an entry filed under another seat": {verify.Incomplete, "I7", "SEEKS", `UPDATE stream_events SET seat_id = 'C-08' WHERE cursor = 3`, "", 0},
		"a buyer nobody heard from":         {verify.Incomplete, "I8", "I8", `INSERT INTO buyers SELECT run_id, 'buyer-z', 'Z', 'Nobody', repeat('0', 64) FROM buyers LIMIT 1`, "", 0},
		"a payment that was given up":       {verify.Incomplete, "I4", "I4", `UPDATE jobs SET state = 'EXHAUSTED', last_error = 'no answer' WHERE kind = 'capture'`, "", 1},
	} {
		tx, err := bookings.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ptx, err := books.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for db, sql := range map[pgx.Tx]string{tx: c.booking, ptx: c.paying} {
			if _, err := db.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		r, err := verify.Complete(ctx, savepoints{tx}, savepoints{ptx}, s.run, verify.Options{Before: &before})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		found := false
		for _, v := range r.Invariants {
			for _, x := range v.Checks {
				found = found || v.ID == c.invariant && x.ID == c.check && !x.OK && v.Status == verify.Broken
			}
		}
		if r.Verdict != c.verdict || !found || len(r.Unresolved) != c.unresolved {
			t.Errorf("%s: %s, %d unresolved, %+v", name, r.Verdict, len(r.Unresolved), r.Invariants)
		}
		tx.Rollback(ctx)
		ptx.Rollback(ctx)
	}

	// Many runs are never averaged: one that is not clean is named, and decides.
	unfinished, _ := s.newRun(t, load(t, "duel"))
	all, err := verify.Every(ctx, verifier, reader, 10, nil)
	if err != nil || all.Clean != 1 || len(all.Others) != 1 || all.Others[0].RunID != unfinished || len(all.Others[0].Broken) == 0 || all.ExitCode() != 2 {
		t.Fatalf("%+v %v", all, err)
	}
	if one, err := verify.Every(ctx, verifier, reader, 1, nil); err != nil || one.NotSeen != 1 {
		t.Fatalf("%+v %v", one, err)
	}
}
