// Package pulse keeps the last minutes of what the services do, for the
// operations view on the page. It needs no monitoring system. It only reads, on
// connections that no sale waits for, and it forgets everything on a restart.
package pulse

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	Every = 2 * time.Second
	kept  = 300 // samples, ten minutes
	// fresh is how old a reading may be and still count as what is so now.
	fresh = 3 * Every
	// perSample bounds how many answer times are remembered between two samples.
	perSample = 8192
)

// Reading is one look at the booking database. All of it is from one moment.
type Reading struct {
	JobsDue     int64 `json:"jobsDue"`     // may start now, no worker has them
	JobsWorking int64 `json:"jobsWorking"` // a worker is at it
	JobsLater   int64 `json:"jobsLater"`   // wait for their next try
	// How old the oldest unfinished operation is, and how long the one that
	// waits longest for a free worker has been due.
	OldestOpenMs    int64 `json:"oldestOpenMs"`
	OldestDueMs     int64 `json:"oldestDueMs"`
	Exhausted       int64 `json:"exhausted"` // out of tries
	Refused         int64 `json:"refused"`   // the provider said no to a capture or void
	Unshown         int64 `json:"unshown"`   // seat changes spectators have not seen
	OldestUnshownMs int64 `json:"oldestUnshownMs"`
	Waiting         int64 `json:"waiting"`  // people in line
	Shopping        int64 `json:"shopping"` // people let in
	changes         int64 // seat changes shown, ever
}

// An operation can be both refused and out of tries only one after the other,
// so the two never count the same one twice.
const readingSQL = `SELECT j.due, j.working, j.later, j.oldest, j.waited,
	(SELECT count(*) FROM jobs WHERE state = 'EXHAUSTED'), (SELECT count(*) FROM payment_answers WHERE status = 'refused'),
	o.n, o.oldest, q.waiting, q.admitted, (SELECT coalesce(sum(cursor), 0)::bigint FROM projections)
	FROM (SELECT count(*) FILTER (WHERE NOT leased AND available_at <= now.at) AS due, count(*) FILTER (WHERE leased) AS working,
			count(*) FILTER (WHERE NOT leased AND available_at > now.at) AS later,
			coalesce(extract(epoch FROM max(now.at - created_at)) * 1000, 0)::bigint AS oldest,
			coalesce(extract(epoch FROM max(now.at - greatest(available_at, coalesce(lease_expires_at, available_at))) FILTER (WHERE NOT leased AND available_at <= now.at)) * 1000, 0)::bigint AS waited
		FROM (SELECT clock_timestamp() AS at) now LEFT JOIN LATERAL (SELECT *, coalesce(lease_expires_at > now.at, false) AS leased FROM jobs WHERE state = 'OPEN') x ON true WHERE x.run_id IS NOT NULL) j,
	(SELECT count(*) AS n, coalesce(extract(epoch FROM clock_timestamp() - min(queued_at)) * 1000, 0)::bigint AS oldest FROM event_outbox) o,
	(SELECT coalesce(sum(waiting), 0)::bigint AS waiting, coalesce(sum(admitted), 0)::bigint AS admitted FROM queues WHERE waiting > 0 OR admitted > 0) q`

// Read looks at the database once.
func Read(ctx context.Context, pool *pgxpool.Pool) (*Reading, error) {
	var r Reading
	err := pool.QueryRow(ctx, readingSQL).Scan(&r.JobsDue, &r.JobsWorking, &r.JobsLater, &r.OldestOpenMs, &r.OldestDueMs,
		&r.Exhausted, &r.Refused, &r.Unshown, &r.OldestUnshownMs, &r.Waiting, &r.Shopping, &r.changes)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Sample is what happened since the one before it, and what was so at its end.
type Sample struct {
	Seq       int64     `json:"seq"`
	At        time.Time `json:"at"`
	OverMs    int64     `json:"overMs"`   // the time this one covers
	Requests  int       `json:"requests"` // to the sale's own API
	Errors    int       `json:"errors"`   // answered 5xx, or not at all
	P95Ms     *float64  `json:"p95Ms"`    // null without requests
	PoolWaits int64     `json:"poolWaits"`
	// Changes and Database are null if the database did not answer. That is not
	// the same as nothing going on.
	Changes  *int64   `json:"changes"`
	Database *Reading `json:"database"`
}

// Keeper takes a sample every two seconds.
type Keeper struct {
	Pool  *pgxpool.Pool // for reading
	Sales *pgxpool.Pool // whose waiting is reported
	Log   *slog.Logger

	mu       sync.Mutex
	requests int
	errors   int
	took     []float64
	samples  []Sample
	last     time.Time // of the sample before
	reading  *Reading  // the last one that worked
	readAt   time.Time
	waits    int64
}

// Request is told of every answered request. Only those to the sale count: the
// page that shows this asks questions of its own.
func (k *Keeper) Request(route string, status int, took time.Duration) {
	if !strings.Contains(route, " /v1/") || status == 101 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.requests++
	if status >= 500 || status == 0 {
		k.errors++
	}
	if len(k.took) < perSample {
		k.took = append(k.took, float64(took.Microseconds())/1000)
	}
}

// Run samples until the context ends.
func (k *Keeper) Run(ctx context.Context) {
	k.mu.Lock()
	k.last = time.Now()
	k.mu.Unlock()
	tick := time.NewTicker(Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			k.Sample(ctx)
		}
	}
}

// Sample takes one now.
func (k *Keeper) Sample(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, Every*3/4)
	defer cancel()
	now, err := Read(ctx, k.Pool)
	waits := k.Sales.Stat().EmptyAcquireCount()
	k.mu.Lock()
	defer k.mu.Unlock()
	at := time.Now()
	s := Sample{Seq: 1, At: at.UTC(), Requests: k.requests, Errors: k.errors, PoolWaits: waits - k.waits, Database: now}
	if n := len(k.samples); n > 0 {
		s.Seq = k.samples[n-1].Seq + 1
	}
	if !k.last.IsZero() {
		s.OverMs = at.Sub(k.last).Milliseconds()
	}
	if len(k.took) > 0 {
		slices.Sort(k.took)
		p95 := k.took[min(int(0.95*float64(len(k.took))), len(k.took)-1)]
		s.P95Ms = &p95
	}
	if err != nil {
		if ctx.Err() == nil || len(k.samples) == 0 || k.samples[len(k.samples)-1].Database != nil {
			k.Log.Warn("the operations view could not read the database", "error", err.Error())
		}
	} else {
		if k.reading != nil {
			n := now.changes - k.reading.changes
			s.Changes = &n // after a gap this has the changes of the gap in it
		}
		k.reading, k.readAt = now, at
	}
	k.requests, k.errors, k.took, k.last, k.waits = 0, 0, k.took[:0], at, waits
	if len(k.samples) == kept {
		k.samples = slices.Delete(k.samples, 0, 1)
	}
	k.samples = append(k.samples, s)
}

// Fresh is the last reading, or nil if it is too old to say what is so now.
func (k *Keeper) Fresh() *Reading {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.reading == nil || time.Since(k.readAt) > fresh {
		return nil
	}
	return k.reading
}

// Since returns the samples after a given one, and when the database last answered.
func (k *Keeper) Since(seq int64) (samples []Sample, readAt *time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	samples = []Sample{}
	for _, s := range k.samples {
		if s.Seq > seq {
			samples = append(samples, s)
		}
	}
	if !k.readAt.IsZero() {
		at := k.readAt.UTC()
		readAt = &at
	}
	return samples, readAt
}
