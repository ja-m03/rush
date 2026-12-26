package verify

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// plainLineSQL asks the same nine questions as lineSQL in the most literal way,
// by comparing everybody with everybody. It cannot be used for real: ten thousand
// people take it minutes. As it is so literal, it is what the other must equal.
const plainLineSQL = `
	WITH q AS (SELECT * FROM queues WHERE run_id = $1),
	t AS (SELECT e.*, row_number() OVER (ORDER BY ticket) AS position, lag(enqueued_at) OVER (ORDER BY ticket) AS previous
		FROM queue_entries e WHERE run_id = $1),
	g AS (SELECT a.*, coalesce(t.closed_at, 'infinity') AS ended_at,
		row_number() OVER (ORDER BY grant_no) AS position, lag(a.ticket) OVER (ORDER BY grant_no) AS previous, lag(issued_at) OVER (ORDER BY grant_no) AS before
		FROM admission_grants a LEFT JOIN t ON t.ticket = a.ticket AND t.buyer_id = a.buyer_id WHERE a.run_id = $1)
	SELECT (SELECT count(*) FROM t), (SELECT count(*) FROM g), (SELECT count(*) FROM reservations WHERE run_id = $1),
	  (SELECT count(*) FROM t WHERE ticket <> position OR enqueued_at < previous)
	    + (SELECT count(*) FROM g WHERE grant_no <> position OR ticket <= previous OR issued_at < before OR issued_at < (SELECT enqueued_at FROM t WHERE t.ticket = g.ticket)),
	  (SELECT count(*) FROM g WHERE EXISTS (SELECT FROM t WHERE t.ticket < g.ticket AND coalesce(t.closed_at, 'infinity') > g.issued_at
	    AND NOT EXISTS (SELECT FROM g AS earlier WHERE earlier.ticket = t.ticket AND earlier.issued_at <= g.issued_at))),
	  (SELECT count(*) FROM g WHERE (SELECT count(*) FROM g AS o WHERE o.issued_at <= g.issued_at AND o.ended_at > g.issued_at) > q.slots),
	  (SELECT count(*) FROM g WHERE (SELECT count(*) FROM g AS o WHERE o.issued_at <= g.issued_at AND o.issued_at > g.issued_at - interval '1 second') > q.admit_per_second),
	  (SELECT count(*) FROM reservations h WHERE h.run_id = $1 AND NOT EXISTS (SELECT FROM g WHERE g.ticket = h.ticket AND g.buyer_id = h.buyer_id
	    AND g.issued_at <= h.created_at AND h.created_at < least(g.expires_at, g.ended_at))),
	  abs(q.waiting - (SELECT count(*) FROM t WHERE state = 'WAITING')) + abs(q.admitted - (SELECT count(*) FROM t WHERE state = 'ADMITTED'))
	    + abs(q.last_ticket - (SELECT count(*) FROM t)) + abs(q.last_grant - (SELECT count(*) FROM g))
	    + (SELECT count(*) FROM t LEFT JOIN g ON g.ticket = t.ticket WHERE (t.state IN ('ADMITTED', 'LAPSED', 'SERVED') AND g.ticket IS NULL) OR (t.state = 'WAITING' AND g.ticket IS NOT NULL))
	FROM q`

// Random lines, most of them broken in several ways at once, and with many things
// happening at the same instant or exactly one second apart.
func TestFastLineCheckEqualsThePlainOne(t *testing.T) {
	seed, lines := uint64(time.Now().UnixNano()), 400
	if s, err := strconv.ParseUint(os.Getenv("RUSH_SEED"), 10, 64); err == nil {
		seed = s
	}
	d := rand.New(rand.NewPCG(seed, 0))
	// Tables of its own, only for this session, and without the rules that would
	// refuse a broken line. So this package still knows nothing about booking.
	server := os.Getenv("RUSH_TEST_ADMIN_URL")
	if server == "" {
		if os.Getenv("RUSH_REQUIRE_DB") == "1" {
			t.Fatal("no PostgreSQL to ask")
		}
		t.Skip("no PostgreSQL here, use: rush integration")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	do := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	do(`CREATE TEMP TABLE queues (run_id text, slots integer, admit_per_second integer, last_ticket bigint, last_grant bigint, waiting integer, admitted integer)`)
	do(`CREATE TEMP TABLE queue_entries (run_id text, ticket bigint, buyer_id text, enqueued_at timestamptz, state text, closed_at timestamptz)`)
	do(`CREATE TEMP TABLE admission_grants (run_id text, grant_no bigint, ticket bigint, buyer_id text, issued_at timestamptz, expires_at timestamptz)`)
	do(`CREATE TEMP TABLE reservations (run_id text, ticket bigint, buyer_id text, created_at timestamptz)`)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(quarters int) time.Time { return start.Add(time.Duration(quarters) * 250 * time.Millisecond) }
	found := make([]int, 9)
	for n := range lines {
		run, people, clock := fmt.Sprintf("line-%d", n), 1+d.IntN(14), 0
		careless := d.IntN(4) // 0 keeps to the rules more often than not
		odd := func() bool { return d.IntN(12) < careless }
		waiting, admitted, grants, called := 0, 0, 0, 0
		for i := range people {
			clock += d.IntN(3)
			ticket, state, closed, came := i+1, "WAITING", any(nil), clock
			if odd() {
				ticket += 20 + i
			}
			if odd() {
				came -= d.IntN(4)
			}
			if d.IntN(3) > 0 || odd() { // called
				called = max(called, clock) + d.IntN(3)
				no, issued, whose := grants+1, called, fmt.Sprint("b", i)
				grants++
				if odd() {
					no += 30
				}
				if odd() {
					issued -= d.IntN(6)
				}
				if odd() {
					whose = "somebody else"
				}
				state = "ADMITTED"
				do(`INSERT INTO admission_grants (run_id, grant_no, ticket, buyer_id, issued_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`, run, no, ticket, whose, at(issued), at(issued+8))
				if d.IntN(2) == 0 {
					do(`INSERT INTO reservations (run_id, ticket, buyer_id, created_at) VALUES ($1, $2, $3, $4)`, run, ticket, fmt.Sprint("b", i), at(issued+d.IntN(10)-careless))
				}
				if d.IntN(2) == 0 {
					state, closed = "SERVED", at(issued+d.IntN(7)-careless/2)
				}
			} else if d.IntN(3) > 0 {
				state, closed = "LEFT", at(clock+d.IntN(6))
			}
			if odd() {
				state = "WAITING"
			}
			switch state {
			case "WAITING":
				waiting++
			case "ADMITTED":
				admitted++
			}
			if !odd() || careless < 3 { // otherwise the ticket itself is missing
				do(`INSERT INTO queue_entries (run_id, ticket, buyer_id, enqueued_at, state, closed_at) VALUES ($1, $2, $3, $4, $5, $6)`, run, ticket, fmt.Sprint("b", i), at(came), state, closed)
			}
		}
		do(`INSERT INTO queues (run_id, slots, admit_per_second, last_ticket, last_grant, waiting, admitted) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			run, 1+d.IntN(5), 1+d.IntN(5), people, grants, waiting, admitted)
	}
	ask := func(sql, run string) []int {
		t.Helper()
		out := make([]int, 9)
		into := make([]any, 9)
		for i := range out {
			into[i] = &out[i]
		}
		if err := conn.QueryRow(ctx, sql, run).Scan(into...); err != nil {
			t.Fatal(err)
		}
		return out
	}
	clean := 0
	for n := range lines {
		run := fmt.Sprintf("line-%d", n)
		fast, plain := ask(lineSQL, run), ask(plainLineSQL, run)
		if !slices.Equal(fast, plain) {
			t.Fatalf("seed %d, %s: fast %v, plain %v", seed, run, fast, plain)
		}
		for i, v := range plain {
			found[i] += min(v, 1)
		}
		if slices.Max(plain[3:]) == 0 {
			clean++
		}
	}
	t.Logf("%d lines from seed %d, %d without a fault, lines with each fault: %v", lines, seed, clean, found[3:])
	if clean == 0 || slices.Min(found) == 0 {
		t.Errorf("some faults never came up, so nothing was compared: %v, clean %d", found, clean)
	}
}
