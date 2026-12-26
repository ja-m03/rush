package verify

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// lineSQL looks at each ticket and each grant once. A test compares it with a
// version that compares everybody with everybody.
const lineSQL = `
WITH q AS (SELECT * FROM queues WHERE run_id = $1),
t AS (SELECT e.*, row_number() OVER (ORDER BY ticket) AS position, lag(enqueued_at) OVER (ORDER BY ticket) AS previous
	FROM queue_entries e WHERE run_id = $1),
g AS (SELECT a.*, CASE WHEN t.buyer_id = a.buyer_id THEN coalesce(t.closed_at, 'infinity') ELSE 'infinity' END AS ended_at, t.enqueued_at,
	row_number() OVER (ORDER BY grant_no) AS position, lag(a.ticket) OVER (ORDER BY grant_no) AS previous, lag(issued_at) OVER (ORDER BY grant_no) AS before,
	count(*) OVER (ORDER BY issued_at RANGE BETWEEN interval '999999 microseconds' PRECEDING AND CURRENT ROW) AS within_a_second
	FROM admission_grants a LEFT JOIN t ON t.ticket = a.ticket WHERE a.run_id = $1),
-- Somebody waits until they are called or have gone. Of all tickets in front of
-- one, the longest such wait has to be over when that one is called. Comparing
-- each with each would say the same and takes minutes for ten thousand people.
w AS (SELECT ticket, max(CASE WHEN t.run_id IS NULL THEN '-infinity' ELSE least(coalesce(t.closed_at, 'infinity'), coalesce(c.called_at, 'infinity')) END)
		OVER (ORDER BY ticket ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS front_waits_until
	FROM (SELECT ticket FROM t UNION SELECT ticket FROM g) n LEFT JOIN t USING (ticket)
	LEFT JOIN (SELECT ticket, min(issued_at) AS called_at FROM g GROUP BY ticket) c USING (ticket)),
-- Everybody who comes in counts one up, everybody who goes one down.
-- All steps of one moment count together.
inside AS (SELECT comes, sum(step) OVER (ORDER BY at) AS shoppers FROM (
	SELECT issued_at AS at, 1 AS step, true AS comes FROM g UNION ALL SELECT greatest(ended_at, issued_at), -1, false FROM g) moves)
SELECT (SELECT count(*) FROM t), (SELECT count(*) FROM g), (SELECT count(*) FROM reservations WHERE run_id = $1),
  (SELECT count(*) FROM t WHERE ticket <> position OR enqueued_at < previous)
    + (SELECT count(*) FROM g WHERE grant_no <> position OR ticket <= previous OR issued_at < before OR issued_at < enqueued_at),
  (SELECT count(*) FROM g JOIN w USING (ticket) WHERE w.front_waits_until > g.issued_at),
  (SELECT count(*) FROM inside WHERE comes AND shoppers > q.slots),
  (SELECT count(*) FROM g WHERE within_a_second > q.admit_per_second),
  (SELECT count(*) FROM reservations h WHERE h.run_id = $1 AND NOT EXISTS (SELECT FROM g WHERE g.ticket = h.ticket AND g.buyer_id = h.buyer_id
    AND g.issued_at <= h.created_at AND h.created_at < least(g.expires_at, g.ended_at))),
  abs(q.waiting - (SELECT count(*) FROM t WHERE state = 'WAITING')) + abs(q.admitted - (SELECT count(*) FROM t WHERE state = 'ADMITTED'))
    + abs(q.last_ticket - (SELECT count(*) FROM t)) + abs(q.last_grant - (SELECT count(*) FROM g))
    + (SELECT count(*) FROM t LEFT JOIN g ON g.ticket = t.ticket WHERE (t.state IN ('ADMITTED', 'LAPSED', 'SERVED') AND g.ticket IS NULL) OR (t.state = 'WAITING' AND g.ticket IS NOT NULL))
FROM q`

// line checks the waiting room of a run that has one. It recomputes the rule
// from the grants ledger and the tickets: numbers without gaps, handed out in
// order of joining, called in that order, never more shoppers than places, and
// no seat claimed without a grant that was good at that moment.
func line(ctx context.Context, tx pgx.Tx, r *Report, runID string) (exists, ok bool, err error) {
	var tickets, grants, holds, misnumbered, jumped, crowded, hurried, uninvited, drift int
	err = tx.QueryRow(ctx, lineSQL, runID).Scan(&tickets, &grants, &holds, &misnumbered, &jumped, &crowded, &hurried, &uninvited, &drift)
	if err == pgx.ErrNoRows {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, r.check("LINE", "Nobody jumped the line", misnumbered+jumped+crowded+hurried+uninvited+drift == 0,
		"tickets: %d, called: %d, numbers out of order: %d, called before somebody in front: %d, times over the limit of shoppers: %d, or of calls per second: %d, seats claimed without a valid turn: %d, counts that differ from the tickets: %d",
		tickets, grants, misnumbered, jumped, crowded, hurried, uninvited, drift), nil
}
