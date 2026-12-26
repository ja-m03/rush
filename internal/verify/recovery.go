package verify

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// recovery is I6. Workers may die and be replaced, so a job can be taken more
// than once. Every take has to be on record, and an answer only counts if it was
// stored by the worker that held the job at that moment.
func recovery(ctx context.Context, tx pgx.Tx, r *Report, runID string) (bool, error) {
	var attempts, repeated, missing, replaced int
	err := tx.QueryRow(ctx, `
		WITH log AS (SELECT operation_key, count(*) AS n, max(attempt) AS latest FROM job_attempts WHERE run_id = $1 GROUP BY operation_key),
		late AS (SELECT FROM payment_answers a WHERE a.run_id = $1 AND a.lease_token IS NOT NULL AND (
			EXISTS (SELECT FROM job_attempts n WHERE n.run_id = a.run_id AND n.operation_key = a.operation_key
			  AND n.lease_token > a.lease_token AND n.leased_at <= a.received_at)
			OR NOT EXISTS (SELECT FROM job_attempts o WHERE o.run_id = a.run_id AND o.operation_key = a.operation_key
			  AND o.lease_token = a.lease_token AND o.leased_at <= a.received_at)))
		SELECT coalesce(sum(log.n), 0), coalesce(sum(greatest(log.n - 1, 0)), 0),
		  count(*) FILTER (WHERE j.attempts - j.attempts_before_log <> coalesce(log.n, 0) OR log.latest <> j.attempts),
		  (SELECT count(*) FROM late)
		FROM jobs j LEFT JOIN log USING (operation_key) WHERE j.run_id = $1`, runID).Scan(&attempts, &repeated, &missing, &replaced)
	if err != nil {
		return false, err
	}
	return r.check("I6", "Every payment attempt is on record", missing == 0 && replaced == 0,
		"attempts: %d, of those repeats: %d, jobs with a gap in the log: %d, answers stored by a worker that no longer had the job: %d",
		attempts, repeated, missing, replaced), nil
}
