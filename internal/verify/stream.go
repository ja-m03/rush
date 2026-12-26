package verify

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	Matches = "MATCHES"
	Differs = "DIFFERS"
)

// StreamReport compares what spectators were shown with what was booked. It is
// separate from the verdict about a sale: a sale is right or wrong whether or
// not anybody was watching.
type StreamReport struct {
	Schema     int       `json:"schema"`
	RunID      string    `json:"runId"`
	Verdict    string    `json:"verdict"`
	Method     string    `json:"method"`
	VerifiedAt time.Time `json:"verifiedAt"`
	Cursor     int64     `json:"cursor,string"`
	// Digest is of the seats as the booking tables have them. A spectator who
	// has seen everything arrives at the same one.
	Digest string `json:"digest"`
	// Overtaken events were decided before one that was shown earlier.
	Overtaken int `json:"overtaken"`
	// Visible is how long after its decision an event could be read, in
	// milliseconds of the database's clock.
	Visible struct {
		P50Ms float64 `json:"p50Ms"`
		P95Ms float64 `json:"p95Ms"`
		MaxMs float64 `json:"maxMs"`
	} `json:"visible"`
	Checks []Check `json:"checks"`
}

func (r StreamReport) ExitCode() int {
	if r.Verdict == Matches {
		return 0
	}
	return 2
}

// seatLines hashes a table of seats the way spectators do.
const seatLines = `encode(sha256(convert_to(string_agg(concat_ws(' ', seat_id, state, version, coalesce(hold, '-'), coalesce(alias, '-')) || E'\n', '' ORDER BY seat_id COLLATE "C"), 'UTF8')), 'hex')`

// Stream checks a run's log in one read-only snapshot. It takes nothing from the
// projector: the seats are read from the booking tables, and once more rebuilt
// from the log alone.
func Stream(ctx context.Context, db Beginner, runID string) (r StreamReport, err error) {
	r = StreamReport{Schema: 1, RunID: runID, Verdict: Differs, VerifiedAt: time.Now().UTC(),
		Method: "SQL over the booking tables and the spectators' log in one read-only snapshot"}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return r, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	read := func(sql string, into ...any) {
		if err == nil {
			err = tx.QueryRow(ctx, sql, runID).Scan(into...)
		}
	}
	ok := true
	check := func(id, label string, passed bool, format string, args ...any) {
		r.Checks = append(r.Checks, Check{id, label, passed, fmt.Sprintf(format, args...)})
		ok = ok && passed
	}

	var seats int
	read(`SELECT count(*), coalesce(`+seatLines+`, '') FROM (SELECT s.seat_id, s.state, s.version, h.reservation_id AS hold, b.alias
		FROM seats s LEFT JOIN reservations h ON h.run_id = s.run_id AND h.reservation_id = s.active_reservation_id
		LEFT JOIN buyers b ON b.run_id = h.run_id AND b.buyer_id = h.buyer_id WHERE s.run_id = $1) t`, &seats, &r.Digest)

	var entries, lowest, highest int64
	read(`SELECT count(*), coalesce(min(cursor), 1), coalesce(max(cursor), 0) FROM stream_events WHERE run_id = $1`, &entries, &lowest, &highest)
	read(`SELECT coalesce((SELECT cursor FROM projections WHERE run_id = $1), 0)`, &r.Cursor)
	var missing, invented, waiting, changed int
	read(`SELECT count(*) FILTER (WHERE l.event_id IS NULL), count(*) FILTER (WHERE e.event_id IS NULL),
		count(*) FILTER (WHERE (l.seat_id, l.seat_version) IS DISTINCT FROM (e.seat_id, e.seat_version))
		FROM (SELECT * FROM domain_events WHERE run_id = $1) e FULL JOIN (SELECT * FROM stream_events WHERE run_id = $1) l USING (event_id)`, &missing, &invented, &changed)
	read(`SELECT count(*) FROM event_outbox WHERE run_id = $1`, &waiting)
	var disordered, backwards, early int
	read(`SELECT count(*) FILTER (WHERE seat_version <> 1 + coalesce(before, 0)), count(*) FILTER (WHERE elapsed_ms < sooner), count(*) FILTER (WHERE visible_at < occurred_at),
		count(*) FILTER (WHERE occurred_at < latest)
		FROM (SELECT l.*, e.occurred_at, lag(l.seat_version) OVER (PARTITION BY l.seat_id ORDER BY l.cursor) AS before, lag(l.elapsed_ms) OVER (ORDER BY l.cursor) AS sooner,
			max(e.occurred_at) OVER (ORDER BY l.cursor ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS latest
			FROM stream_events l JOIN domain_events e USING (run_id, event_id) WHERE l.run_id = $1) t`, &disordered, &backwards, &early, &r.Overtaken)
	var viewed, rebuilt string
	read(`SELECT coalesce(`+seatLines+`, '') FROM (SELECT s.seat_id, coalesce(v.state, 'AVAILABLE') AS state, coalesce(v.version, 0) AS version, v.reservation_id AS hold, v.buyer_alias AS alias
		FROM seats s LEFT JOIN seat_views v USING (run_id, seat_id) WHERE s.run_id = $1) t`, &viewed)
	read(`SELECT coalesce(`+seatLines+`, '') FROM (SELECT s.seat_id, coalesce(e.to_state, 'AVAILABLE') AS state, coalesce(e.seat_version, 0) AS version,
			CASE WHEN e.to_state <> 'AVAILABLE' THEN e.reservation_id END AS hold, CASE WHEN e.to_state <> 'AVAILABLE' THEN b.alias END AS alias
		FROM seats s LEFT JOIN LATERAL (SELECT event_id FROM stream_events l WHERE l.run_id = s.run_id AND l.seat_id = s.seat_id ORDER BY cursor DESC LIMIT 1) l ON true
		LEFT JOIN domain_events e ON e.run_id = s.run_id AND e.event_id = l.event_id LEFT JOIN buyers b ON b.run_id = e.run_id AND b.buyer_id = e.buyer_id
		WHERE s.run_id = $1) t`, &rebuilt)
	var counted, actual string
	read(`SELECT coalesce((SELECT concat_ws(' ', held, paying, sold, claims) FROM projections WHERE run_id = $1), '0 0 0 0')`, &counted)
	read(`SELECT concat_ws(' ', count(*) FILTER (WHERE state = 'HELD'), count(*) FILTER (WHERE state = 'PAYMENT_PENDING'), count(*) FILTER (WHERE state = 'CONFIRMED'),
		(SELECT count(*) FROM reservations WHERE run_id = $1)) FROM seats WHERE run_id = $1`, &actual)
	read(`SELECT coalesce(percentile_disc(0.5) WITHIN GROUP (ORDER BY ms), 0), coalesce(percentile_disc(0.95) WITHIN GROUP (ORDER BY ms), 0), coalesce(max(ms), 0)
		FROM (SELECT (extract(epoch FROM l.visible_at - e.occurred_at) * 1000)::float8 AS ms FROM stream_events l JOIN domain_events e USING (run_id, event_id) WHERE l.run_id = $1) t`,
		&r.Visible.P50Ms, &r.Visible.P95Ms, &r.Visible.MaxMs)
	if err != nil {
		return r, err
	}
	check("DENSE", "The log has no gaps", seats > 0 && lowest == 1 && highest == entries && r.Cursor == entries, "%d entries, numbered %d to %d, the view stands at %d", entries, lowest, highest, r.Cursor)
	check("ONCE", "Every change was shown exactly once", missing+invented+changed+waiting == 0, "not shown: %d, shown but never happened: %d, about another seat or version: %d, still waiting: %d", missing, invented, changed, waiting)
	check("ORDER", "Each seat's changes are in order", disordered+backwards+early == 0, "versions out of order: %d, playback time running backwards: %d, shown before they were decided: %d", disordered, backwards, early)
	check("SEATS", "The view is what was booked", viewed == r.Digest && rebuilt == r.Digest, "booked %.12s, view %.12s, rebuilt from the log %.12s", r.Digest, viewed, rebuilt)
	check("COUNTS", "Nothing was counted twice", counted == actual, "held, paying, sold and claims: kept along the way %s, counted now %s", counted, actual)
	if ok {
		r.Verdict = Matches
	}
	return r, nil
}
