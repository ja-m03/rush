package store_test

import (
	"context"
	"errors"
	"testing"

	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	run1 = "run_aaaaaaaaaaaaaaaa"
	run2 = "run_bbbbbbbbbbbbbbbb"
	hold = "hold_aaaaaaaaaaaaaaa"
)

func seed(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	for i, run := range []string{run1, run2} {
		exec(t, conn, `INSERT INTO runs (run_id, profile, venue, seed, manifest_sha256, revision, hold_ttl_ms) VALUES ($1, 'duel', 'Pier 09', 1, repeat('0', 64), 'test', 60000)`, run)
		exec(t, conn, `INSERT INTO seats (run_id, seat_id) VALUES ($1, 'C-07'), ($1, 'C-08')`, run)
		for j, buyer := range []string{"a", "b"} {
			exec(t, conn, `INSERT INTO buyers VALUES ($1, $2, $2, $2, lpad($3, 64, '0'))`, run, buyer, string(rune('0'+i*2+j)))
		}
	}
	// One honest hold in run 1, written the way the service writes it.
	reserve(t, conn, "1", run1, "C-07", "a")
	exec(t, conn, `UPDATE seats SET state = 'HELD', version = 1, active_reservation_id = $2 WHERE run_id = $1 AND seat_id = 'C-07'`, run1, hold+"1")
	tx, err := conn.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i, buyer := range []string{"a", "b"} {
		status, ref, body := 201, any(hold+"1"), `{"holdId":"`+hold+`1"}`
		if i == 1 {
			status, ref, body = 409, nil, `{"code":"SEAT_UNAVAILABLE"}`
		}
		if _, err := tx.Exec(context.Background(), `INSERT INTO commands VALUES ($1, $2, 'hold', 'key-00001', 'cmd_aaaaaaaaaaaaaaa' || $3::text, repeat('0', 64), $4, $5, 'C-07', $6,
			'2026-01-01 00:00:00Z', '2026-01-01 00:00:01Z', 1)`, run1, buyer, string(rune('1'+i)), status, body, ref); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO domain_events VALUES ($1, 'evt_aaaaaaaaaaaaaaaa', 'C-07', 1, 'seat.held', 'AVAILABLE', 'HELD', 'a', $2, 'cmd_aaaaaaaaaaaaaaa1', '2026-01-01 00:00:01Z')`, run1, hold+"1"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

const reserveSQL = `INSERT INTO reservations VALUES ($1, $2, $3, $4, 'HELD', '2026-01-01 00:00:01Z', '2026-01-01 00:01:01Z')`

const endSQL = `UPDATE reservations SET state = $3, closed_at = $4::text::timestamptz WHERE run_id = $1 AND reservation_id = $2`

// eventSQL adds a second event about the seeded hold, with no command behind it.
const eventSQL = `INSERT INTO domain_events VALUES ($1, 'evt_bbbbbbbbbbbbbbbb', 'C-07', 2, $2, $3, $4, 'a', '` + hold + `1', CASE $2 WHEN 'seat.held' THEN 'cmd_aaaaaaaaaaaaaaa1' END, now())`

func reserve(t *testing.T, conn *pgx.Conn, suffix, run, seat, buyer string) {
	t.Helper()
	exec(t, conn, reserveSQL, run, hold+suffix, seat, buyer)
}

func exec(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

// These run as the booking role with no application code in the way. If every
// check in Go vanished, this is what would still stop a double booking.
func TestDatabaseRefusesWhatTheApplicationShouldNeverTry(t *testing.T) {
	t.Parallel()
	conn := testdb.Protected(t).Connect(t, store.RoleApp)
	seed(t, conn)
	reserve(t, conn, "3", run2, "C-07", "a")
	exec(t, conn, endSQL, run2, hold+"3", "EXPIRED", "2026-01-01 00:01:01Z")
	for name, c := range map[string]struct {
		code, constraint, sql string
		args                  []any
	}{
		"second hold on a seat":     {"23505", "one_active_reservation_per_seat", reserveSQL, []any{run1, hold + "2", "C-07", "b"}},
		"second hold for a buyer":   {"23505", "one_active_reservation_per_buyer", reserveSQL, []any{run1, hold + "2", "C-08", "a"}},
		"buyer from another run":    {"23503", "", reserveSQL, []any{run2, hold + "2", "C-07", "stranger"}},
		"held by nobody":            {"23514", "seat_state_matches_holder", `UPDATE seats SET state = 'HELD' WHERE run_id = $1 AND seat_id = 'C-08'`, []any{run1}},
		"hold for a different seat": {"23503", "seat_holder_is_for_this_seat", `UPDATE seats SET state = 'HELD', active_reservation_id = $2 WHERE run_id = $1 AND seat_id = 'C-08'`, []any{run1, hold + "1"}},
		"hold from a different run": {"23503", "seat_holder_is_for_this_seat", `UPDATE seats SET state = 'HELD', active_reservation_id = $2 WHERE run_id = $1 AND seat_id = 'C-07'`, []any{run2, hold + "1"}},
		"cancelled too late":        {"23514", "cancelled_before_deadline", endSQL, []any{run1, hold + "1", "CANCELLED", "2026-01-01 00:01:01Z"}},
		"expired too early":         {"23514", "expired_after_deadline", endSQL, []any{run1, hold + "1", "EXPIRED", "2026-01-01 00:01:00.999999Z"}},
		"ended without a time":      {"23514", "closed_exactly_when_ended", endSQL, []any{run1, hold + "1", "EXPIRED", nil}},
		"reopening an ended hold":   {"23514", "reservations_only_move_forward", endSQL, []any{run2, hold + "3", "HELD", nil}},
		"moving a hold":             {"42501", "", `UPDATE reservations SET buyer_id = 'b' WHERE run_id = $1`, []any{run1}},
		"second taking of a seat":   {"23505", "one_event_per_reservation_and_state", eventSQL, []any{run1, "seat.held", "AVAILABLE", "HELD"}},
		"cancellation by nobody":    {"23514", "event_has_cause", eventSQL, []any{run1, "hold.cancelled", "HELD", "AVAILABLE"}},
		"impossible transition":     {"23514", "event_transition", eventSQL, []any{run1, "hold.expired", "AVAILABLE", "HELD"}},
		"rewriting history":         {"42501", "", `UPDATE domain_events SET buyer_id = 'b' WHERE run_id = $1`, []any{run1}},
		"erasing history":           {"42501", "", `DELETE FROM domain_events WHERE run_id = $1`, []any{run1}},
		"rewriting an answer":       {"42501", "", `UPDATE commands SET status = 409 WHERE run_id = $1`, []any{run1}},
		"changing schema":           {"42501", "", `DROP INDEX one_active_reservation_per_seat`, nil},
	} {
		_, err := conn.Exec(context.Background(), c.sql, c.args...)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != c.code || (c.constraint != "" && pg.ConstraintName != c.constraint) {
			t.Errorf("%s: got %v, want %s %s", name, err, c.code, c.constraint)
		}
	}
}

// The verifier must notice each kind of damage on a real database. A
// superuser has to disable the constraints first to even create it.
func TestVerifierRejectsDamagedTables(t *testing.T) {
	t.Parallel()
	database := testdb.Protected(t)
	seed(t, database.Connect(t, store.RoleApp))
	super := database.Connect(t, testdb.Superuser)
	reader := database.Connect(t, store.RoleVerify)
	ctx := context.Background()

	look := func(tx pgx.Tx) (verify.Report, error) { return verify.RunIn(ctx, tx, nil, run1) }
	quiet, err := reader.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clean, err := look(quiet)
	quiet.Rollback(ctx)
	if err != nil || clean.Verdict != verify.OneWinner {
		t.Fatalf("clean run: %s %v %+v", clean.Verdict, err, clean.Checks)
	}
	exec(t, super, `SET session_replication_role = replica`) // skips foreign keys
	for name, c := range map[string]struct {
		verdict, check string
		damage         []string
	}{
		"two holds on one seat": {verify.Oversold, "I2", []string{`DROP INDEX one_active_reservation_per_seat`,
			`INSERT INTO reservations VALUES ('` + run1 + `', '` + hold + `9', 'C-07', 'b', 'HELD', now(), now() + interval '1 minute')`}},
		"seat changed without an event":        {verify.Incomplete, "I1", []string{`UPDATE seats SET version = 2 WHERE run_id = '` + run1 + `' AND seat_id = 'C-07'`}},
		"missing event":                        {verify.Incomplete, "I1", []string{`DELETE FROM domain_events`}},
		"missing command":                      {verify.Incomplete, "I8", []string{`DELETE FROM commands WHERE buyer_id = 'b'`}},
		"fabricated owner":                     {verify.Incomplete, "I3", []string{`UPDATE reservations SET buyer_id = 'b'`}},
		"two holds that overlapped, one ended": {verify.Oversold, "I2", []string{`INSERT INTO reservations VALUES ('` + run1 + `', '` + hold + `9', 'C-07', 'b', 'EXPIRED', '2026-01-01 00:00:30Z', '2026-01-01 00:01:30Z', '2026-01-01 00:02:00Z')`}},
		"one buyer with two seats at once":     {verify.Oversold, "I2", []string{`INSERT INTO reservations VALUES ('` + run1 + `', '` + hold + `9', 'C-08', 'a', 'EXPIRED', '2026-01-01 00:00:30Z', '2026-01-01 00:01:30Z', '2026-01-01 00:02:00Z')`}},
		"expired early":                        {verify.Incomplete, "I5", []string{`ALTER TABLE reservations DROP CONSTRAINT expired_after_deadline`, `UPDATE reservations SET state = 'EXPIRED', closed_at = '2026-01-01 00:00:30Z'`}},
		"cancelled at the deadline":            {verify.Incomplete, "I5", []string{`ALTER TABLE reservations DROP CONSTRAINT cancelled_before_deadline`, `UPDATE reservations SET state = 'CANCELLED', closed_at = expires_at`}},
		"cancelled by nobody":                  {verify.Incomplete, "I3", []string{`UPDATE reservations SET state = 'CANCELLED', closed_at = '2026-01-01 00:00:30Z'`}},
		"ended without an event":               {verify.Incomplete, "I1", []string{`UPDATE reservations SET state = 'EXPIRED', closed_at = '2026-01-01 00:02:00Z'`, `UPDATE seats SET state = 'AVAILABLE', active_reservation_id = NULL`}},
		"refused after the hold ran out":       {verify.Incomplete, "I5", []string{`UPDATE commands SET decided_at = '2026-01-01 00:01:01Z' WHERE status = 409`}},
		"refused before the win":               {verify.Incomplete, "I5", []string{`UPDATE commands SET arrived_at = '2025-01-01', decided_at = '2025-01-01' WHERE status = 409`}},
	} {
		// Damage a copy inside a transaction, so each case starts clean.
		tx, err := super.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, sql := range c.damage {
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		r, err := look(tx)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		failed := false
		for _, check := range r.Checks {
			failed = failed || (check.ID == c.check && !check.OK)
		}
		if r.Verdict != c.verdict || !failed {
			t.Errorf("%s: verdict %s, want %s with %s failing: %+v", name, r.Verdict, c.verdict, c.check, r.Checks)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reader.Exec(ctx, `UPDATE seats SET version = 9`); err == nil {
		t.Error("the verifier role can write")
	}
}
