// Package worker carries out stored payment jobs. It runs as its own program.
// It can be stopped or killed at any point: what has to happen is in the
// database, and what may already have happened is found again by its key.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"rush/internal/booking"
	"rush/internal/payment"
)

const (
	poll = 100 * time.Millisecond
	// DefaultLease is how long a job stays with a worker that says nothing. It is
	// also how long a payment waits if that worker is dead.
	DefaultLease    = 15 * time.Second
	DefaultRetryCap = 15 * time.Second
	backoffBase     = 250 * time.Millisecond
)

type Worker struct {
	Booking  *booking.Service
	Provider *payment.Client
	Name     string
	Parallel int
	Log      *slog.Logger
	Meter    Meter // may be nil
	// Attempt limits one whole try: a lookup, a send and a commit. The lease has
	// to outlast it. If it does not, another worker takes over and this one's
	// token is void.
	Lease, Attempt time.Duration
	RetryCap       time.Duration

	wake chan struct{}
}

// Meter counts tries and times calls to the provider.
type Meter interface {
	Attempt(kind, result string)
	Called(kind string, took time.Duration)
}

func New(b *booking.Service, p *payment.Client, name string, parallel int, log *slog.Logger) *Worker {
	return &Worker{Booking: b, Provider: p, Name: name, Parallel: parallel, Log: log,
		Lease: DefaultLease, Attempt: attemptFor(DefaultLease), RetryCap: DefaultRetryCap, wake: make(chan struct{}, 1)}
}

// SetLease changes the lease and the time limit that has to fit inside it.
func (w *Worker) SetLease(lease time.Duration) { w.Lease, w.Attempt = lease, attemptFor(lease) }

func attemptFor(lease time.Duration) time.Duration { return lease * 2 / 3 }

// Wake makes the worker look for jobs now instead of at its next poll.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run takes jobs until ctx ends, then lets the ones it has started finish.
func (w *Worker) Run(ctx context.Context) {
	slots := make(chan struct{}, w.Parallel)
	var busy sync.WaitGroup
	defer busy.Wait()
	registered := false
	for ctx.Err() == nil {
		if !registered {
			err := w.Booking.Register(ctx, w.Name, os.Getpid())
			if registered = err == nil; !registered && ctx.Err() == nil {
				w.Log.Warn("the worker could not register", "error", err.Error())
			}
		}
		if free := w.Parallel - len(slots); registered && free > 0 {
			jobs, err := w.Booking.Lease(ctx, w.Name, free, w.Lease)
			if err != nil && ctx.Err() == nil {
				w.Log.Warn("no jobs could be taken", "error", err.Error())
			}
			for _, j := range jobs {
				slots <- struct{}{}
				busy.Go(func() {
					defer func() { <-slots; w.Wake() }()
					attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.Attempt)
					defer cancel()
					w.attempt(attempt, j)
				})
			}
		}
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-time.After(poll):
		}
	}
}

// attempt makes one try at a leased job. No transaction is open while it waits
// for the provider.
func (w *Worker) attempt(ctx context.Context, j booking.Job) {
	log := w.Log.With("trace", j.Trace, "run", j.RunID, "operation", j.OperationKey, "attempt", j.Attempt, "token", j.Token)
	ended := func(result string) {
		if w.Meter != nil {
			w.Meter.Attempt(string(j.Kind), result)
		}
	}
	asked := time.Now()
	w.Booking.At(booking.Leased, j.OperationKey)
	result, source, err := w.ask(payment.WithTrace(ctx, j.Trace), j)
	if w.Meter != nil {
		w.Meter.Called(string(j.Kind), time.Since(asked))
	}
	if err == nil && result.Final() {
		w.Booking.At(booking.Answered, j.OperationKey)
	}

	var why string
	how, giveUp := booking.ResultFailed, false
	var rejected *payment.Rejection
	switch {
	case errors.As(err, &rejected): // asking again would get the same refusal
		how, why, giveUp = booking.ResultRejected, rejected.Error(), true
	case err != nil:
		why = err.Error()
	case result.Status == payment.Unknown || result.Status == payment.NotRecorded:
		how, why = booking.ResultNoAnswer, "no clear answer: "+result.Reason
	default:
		var effect string
		effect, err = w.Booking.Settle(ctx, result, source, j.Token)
		switch {
		case err == nil && result.Final():
			ended("settled")
			log.Info("payment settled", "status", result.Status, "source", source, "effect", effect)
			return
		case err == nil:
			how, why = booking.ResultPending, "the provider has not decided yet"
		case errors.Is(err, booking.ErrStaleLease):
			ended("stale")
			log.Warn("answer ignored", "reason", err.Error())
			return
		default:
			why = err.Error()
			if giveUp = errors.Is(err, booking.ErrContradiction); giveUp {
				how = booking.ResultContradiction
			}
		}
	}
	ended(how)
	wait := Backoff(j.Attempt, w.RetryCap)
	err = w.Booking.Postpone(ctx, j, wait, how, why, giveUp)
	switch {
	case errors.Is(err, booking.ErrStaleLease): // a callback or another worker was faster
		log.Info("job already moved on")
	case err != nil: // the lease will run out and the job comes back by itself
		log.Warn("job could not be postponed", "error", err.Error())
	case giveUp || j.Attempt >= j.Allowed:
		log.Error("payment unresolved", "reason", why)
	default:
		log.Info("payment postponed", "reason", why, "retryMs", wait.Milliseconds())
	}
}

// ask performs the operation on the first attempt. After that something may
// already have happened, so it looks first and repeats the request, under the
// same key, only when nothing is recorded.
func (w *Worker) ask(ctx context.Context, j booking.Job) (r payment.Result, source string, err error) {
	if j.Attempt > 1 {
		r, err = w.Provider.Lookup(ctx, j.RunID, j.OperationKey, j.Kind)
		if err != nil || r.Status != payment.NotRecorded {
			return r, "lookup", err
		}
	}
	r, err = w.Provider.Send(ctx, j.RunID, j.OperationKey, j.Request())
	return r, "reply", err
}

// Backoff doubles from a quarter second up to a cap. The random part keeps jobs
// that failed together from returning together.
func Backoff(attempt int, limit time.Duration) time.Duration {
	d := limit
	if attempt < 20 {
		d = min(backoffBase<<(attempt-1), limit)
	}
	return d/2 + rand.N(d/2+1)
}
