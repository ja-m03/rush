package metrics

import (
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var kinds = one("kind", "authorize", "capture", "void")

// Worker is what a payment worker reports. It is also the one that shows seat
// changes to spectators, so it counts them, each once.
type Worker struct {
	*Service
	attempts, answers, changes *counter
	call, settled, shown       *histogram
}

func NewWorker(routes []string, pools map[string]*pgxpool.Pool) *Worker {
	s := newService("worker", routes, pools)
	r := s.registry
	return &Worker{Service: s,
		attempts: newCounter(r, "rush_payment_attempts_total", "Tries at a payment operation by how they ended. All but settled are followed by another try or by giving up.",
			kinds, one("result", "settled", "pending", "no_answer", "rejected", "contradiction", "failed", "stale")),
		answers: newCounter(r, "rush_payment_answers_total", "Final answers from the provider by what they changed. Repeats change nothing.",
			kinds, one("effect", "none", "order_confirmed", "seat_released", "void_queued", "settled", "unresolved", "repeated")),
		call:    newHistogram(r, "rush_payment_call_seconds", "One request to the payment provider, answered or not.", short, kinds),
		settled: newHistogram(r, "rush_payment_settlement_seconds", "From when a payment operation was stored to its final answer, with all tries and all waiting.", long, kinds),
		changes: newCounter(r, "rush_seat_changes_total", "Seat changes, counted once each when they are shown to spectators.",
			one("kind", "seat.held", "hold.cancelled", "hold.expired", "checkout.started", "seat.confirmed", "payment.declined", "payment.expired")),
		shown: newHistogram(r, "rush_projection_lag_seconds", "From when a seat change was written to when spectators could read it.", long),
	}
}

func (w *Worker) Attempt(kind, result string)            { w.attempts.add(1, kind, result) }
func (w *Worker) Called(kind string, took time.Duration) { w.call.seen(took, "", kind) }
func (w *Worker) SeatLocked(time.Duration)               {} // the API's claims are what contend
func (w *Worker) Changed(kind string, after time.Duration) {
	w.changes.add(1, kind)
	w.shown.seen(after, "")
}

// Settled is told of every final answer, however it arrived. took counts only
// for the first one.
func (w *Worker) Settled(kind, effect string, took time.Duration, trace string) {
	w.answers.add(1, kind, effect)
	if effect != "repeated" {
		w.settled.seen(took, trace, kind)
	}
}

// Provider is what the synthetic payment service reports.
type Provider struct {
	*Service
	operations *counter
}

func NewProvider(routes []string, pools map[string]*pgxpool.Pool) *Provider {
	s := newService("provider", routes, pools)
	return &Provider{s, newCounter(s.registry, "rush_provider_operations_total", "Requests to the synthetic provider by what it did with them. All but answered are faults somebody asked for.",
		kinds, one("handling", "answered", "dropped_before_processing", "reply_lost", "unavailable"))}
}

func (p *Provider) Operation(kind, handling string) { p.operations.add(1, kind, handling) }
