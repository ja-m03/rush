package metrics

import (
	"time"

	"rush/internal/events"
	"rush/internal/pulse"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// API is what the booking service reports, together with what it reads from the
// database on behalf of all programs.
type API struct {
	*Service
	commands, door, line *counter
	lock, sent           *histogram
}

// Sources is where the service keeps numbers that are read during a scrape.
type Sources struct {
	Routes []string
	Codes  []string // why a command can be refused
	Pools  map[string]*pgxpool.Pool
	// Reading is the last look at the database, nil if there is no recent one.
	Reading func() *pulse.Reading
	// Spectators reports on the sockets.
	Spectators func() events.Stats
}

// The door's answers beside those that a command can have too.
var atDoor = []string{"created", "ok", "QUEUE_FULL", "INTAKE_BUSY", "NOT_IN_LINE", "UNKNOWN_SESSION", "SOLD_OUT", "BUYER_ALREADY_BOOKED", "failed"}

func NewAPI(from Sources) *API {
	s := newService("api", from.Routes, from.Pools)
	r := s.registry
	r.MustRegister(readingView(from.Reading), spectatorView(from.Spectators))
	return &API{Service: s,
		commands: newCounter(r, "rush_commands_total", "Decided buyer commands by answer. A repeated command counts as repeat, whatever it was told.",
			one("command", "hold", "cancel", "checkout"), one("outcome", append([]string{"done", "repeat", "IDEMPOTENCY_KEY_REUSED", "failed"}, from.Codes...)...)),
		door: newCounter(r, "rush_door_requests_total", "Requests at the door of the waiting room by answer.",
			one("request", "join", "ask", "leave"), one("outcome", atDoor...)),
		line: newCounter(r, "rush_line_moved_total", "Tickets that were called up, and tickets that were closed by an order, by time or by the last seat.",
			one("move", "admitted", "closed")),
		lock: newHistogram(r, "rush_seat_lock_seconds", "Time from asking PostgreSQL for seat rows to getting them. It has the round trip in it, about the smallest value seen, and beyond that it is waiting.", short),
		sent: newHistogram(r, "rush_spectator_delivery_seconds", "From when a change could be read to when it was handed to one spectator's connection.", short),
	}
}

func (a *API) Command(command, outcome string) { a.commands.add(1, command, outcome) }
func (a *API) Door(request, outcome string)    { a.door.add(1, request, outcome) }
func (a *API) SeatLocked(took time.Duration)   { a.lock.seen(took, "") }

// Settled has nothing to count: payments are settled by the worker.
func (a *API) Settled(string, string, time.Duration, string) {}
func (a *API) Sent(took time.Duration)                       { a.sent.seen(took, "") }
func (a *API) LineMoved(admitted, closed int) {
	a.line.add(admitted, "admitted")
	a.line.add(closed, "closed")
}

// readingView passes on the last look at the database. If there is no recent
// one it says so and leaves the rest out: a gap is honest, a zero is not.
func readingView(last func() *pulse.Reading) *view {
	desc := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(name, help, labels, nil)
	}
	ok := desc("rush_reading_ok", "1 if the numbers read from the booking database are recent, 0 if they are missing.")
	jobs := desc("rush_payment_jobs", "Open payment operations: due now, at work, or waiting for their next try.", "state")
	oldest := desc("rush_payment_oldest_open_seconds", "Age of the oldest payment operation that is not finished, 0 if there is none.")
	due := desc("rush_payment_oldest_due_seconds", "How long the operation that waits longest for a free worker has been due, 0 if none is.")
	stuck := desc("rush_payment_unresolved", "Payment operations nobody works on any more and somebody has to look at.", "reason")
	outbox := desc("rush_projection_waiting_events", "Seat changes that are committed but not shown to spectators yet.")
	behind := desc("rush_projection_oldest_waiting_seconds", "Age of the oldest change that spectators have not been shown, 0 if there is none.")
	line := desc("rush_line_people", "People in all waiting rooms: still waiting, or let in and shopping.", "state")
	return &view{[]*prometheus.Desc{ok, jobs, oldest, due, stuck, outbox, behind, line}, func(to chan<- prometheus.Metric) {
		gauge := func(d *prometheus.Desc, v float64, labels ...string) {
			to <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
		}
		v := last()
		if v == nil {
			gauge(ok, 0)
			return
		}
		gauge(ok, 1)
		gauge(jobs, float64(v.JobsDue), "due")
		gauge(jobs, float64(v.JobsWorking), "working")
		gauge(jobs, float64(v.JobsLater), "later")
		gauge(oldest, float64(v.OldestOpenMs)/1000)
		gauge(due, float64(v.OldestDueMs)/1000)
		gauge(stuck, float64(v.Exhausted), "exhausted")
		gauge(stuck, float64(v.Refused), "refused")
		gauge(outbox, float64(v.Unshown))
		gauge(behind, float64(v.OldestUnshownMs)/1000)
		gauge(line, float64(v.Waiting), "waiting")
		gauge(line, float64(v.Shopping), "shopping")
	}}
}

func spectatorView(stats func() events.Stats) *view {
	watching := prometheus.NewDesc("rush_spectators", "Open spectator connections.", nil, nil)
	resyncs := prometheus.NewDesc("rush_spectator_resyncs_total", "Spectators who were told to start over from a fresh snapshot.", []string{"reason"}, nil)
	slow := prometheus.NewDesc("rush_spectators_dropped_total", "Spectators who did not keep up: their queue was full, or their connection took nothing in time.", []string{"reason"}, nil)
	return &view{[]*prometheus.Desc{watching, resyncs, slow}, func(to chan<- prometheus.Metric) {
		s := stats()
		to <- prometheus.MustNewConstMetric(watching, prometheus.GaugeValue, float64(s.Watching))
		for _, reason := range []string{events.TooSlow, events.TooFar, events.NotInLog} {
			to <- prometheus.MustNewConstMetric(resyncs, prometheus.CounterValue, float64(s.Resyncs[reason]), reason)
		}
		to <- prometheus.MustNewConstMetric(slow, prometheus.CounterValue, float64(s.Overflows), "queue_full")
		to <- prometheus.MustNewConstMetric(slow, prometheus.CounterValue, float64(s.BrokenOff), "write_timeout")
	}}
}
