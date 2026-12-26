// Package model says what a sale has to do, one step at a time, in plain memory.
// It shares no code with the booking service. Tests send the same steps to both
// and stop at the first difference. No program is built from it.
package model

import (
	"fmt"
	"maps"
	"slices"
	"time"
)

// The rules of every sequence. Short enough that leases, holds and payments all
// run out within one sequence, and different enough to tell them apart.
const (
	HoldTTL    = 10 * time.Second
	PaymentTTL = 5 * time.Second
	LeaseTTL   = 3 * time.Second
	Attempts   = 12
	tick       = time.Millisecond // passes with every step
)

// Reservation is one buyer's claim on one seat, from the grant to its end.
type reservation struct {
	buyer, seat int
	state       string // HELD, PAYMENT_PENDING, CONFIRMED, CANCELLED, EXPIRED, DECLINED
	until       time.Duration
}

func (r reservation) active() bool {
	return r.state == "HELD" || r.state == "PAYMENT_PENDING" || r.state == "CONFIRMED"
}

// command is what a buyer sent under one key, and the answer that key keeps.
type command struct {
	call   Call
	answer Answer
}

type job struct {
	open, stuck bool
	answered    bool
	attempts    int
	allowed     int
	token       int64
	leased      time.Duration // until then, 0 for nobody
	available   time.Duration
}

// jobID names a payment operation without the service's own keys.
type jobID struct {
	hold int
	kind string // authorize, capture, void
}

// Machine is the reference. The zero flaw is the rule book.
type Machine struct {
	now      time.Duration
	declines []bool
	versions []int64 // by seat
	holds    []reservation
	commands []command
	jobs     map[jobID]job
	leases   []lease
	flaw     string
}

// lease is a job as one worker took it. Workers may report long after they lost it.
type lease struct {
	job   jobID
	token int64
}

func NewMachine(c Case) *Machine {
	m := &Machine{versions: make([]int64, c.Seats), declines: make([]bool, c.Buyers), jobs: map[jobID]job{}}
	for _, b := range c.Declines {
		if b < c.Buyers {
			m.declines[b] = true
		}
	}
	return m
}

func (m *Machine) clone() *Machine {
	c := *m
	c.versions, c.holds, c.commands, c.leases, c.jobs = slices.Clone(m.versions), slices.Clone(m.holds), slices.Clone(m.commands), slices.Clone(m.leases), maps.Clone(m.jobs)
	return &c
}

// Now is the time of the current step, counted from the start of the sale.
func (m *Machine) Now() time.Duration { return m.now }

// pass lets time go by. A step never lands exactly on a deadline: the two sides
// read their clocks some microseconds apart, and the exact moment has tests of
// its own in the booking package.
func (m *Machine) pass(d time.Duration) {
	m.now += d
	for m.onDeadline() {
		m.now += tick
	}
}

func (m *Machine) onDeadline() bool {
	for _, h := range m.holds {
		if h.active() && h.until == m.now {
			return true
		}
	}
	for _, j := range m.jobs {
		if j.open && (j.leased == m.now || j.available == m.now) {
			return true
		}
	}
	return false
}

// on finds the reservation a seat belongs to, or -1.
func (m *Machine) on(seat int) int {
	return slices.IndexFunc(m.holds, func(h reservation) bool { return h.seat == seat && h.active() })
}

// close ends whatever has run out on a seat.
func (m *Machine) closeOverdue(seat int) {
	if i := m.on(seat); i >= 0 && m.holds[i].state != "CONFIRMED" && m.now >= m.holds[i].until {
		m.end(i, "EXPIRED")
	}
}

func (m *Machine) end(hold int, state string) {
	m.holds[hold].state = state
	m.versions[m.holds[hold].seat]++
}

// Do applies one call and says what the answer has to be.
func (m *Machine) Do(c Call) Answer {
	switch c.Op {
	case OpHold, OpCancel, OpCheckout:
		return m.command(c)
	case OpSweep:
		for seat := range m.versions {
			m.closeOverdue(seat)
		}
		return Answer{Hold: -1}
	case OpTake:
		return m.take(c)
	case OpReopen:
		for id, j := range m.jobs {
			if j.stuck {
				j.open, j.stuck, j.available, j.allowed = true, false, m.now, j.attempts+Attempts
				m.jobs[id] = j
			}
		}
		return Answer{Hold: -1}
	case OpGiveBack:
		return m.giveBack(c)
	case OpReply, OpCallback:
		return m.settle(c)
	}
	panic("unknown operation " + c.Op)
}

func (m *Machine) command(c Call) Answer {
	for _, before := range m.commands {
		if b := before.call; b.Op == c.Op && b.Buyer == c.Buyer && b.Key == c.Key && m.flaw != FlawRepeatsRunAgain {
			if b.Seat != c.Seat || b.Hold != c.Hold {
				return Answer{Hold: -1, Refused: "KEY_REUSED"}
			}
			again := before.answer
			again.Replayed = true
			return again
		}
	}
	var a Answer
	switch c.Op {
	case OpHold:
		a = m.hold(c)
	case OpCancel:
		a = m.cancel(c)
	default:
		a = m.checkout(c)
	}
	m.commands = append(m.commands, command{c, a})
	return a
}

func (m *Machine) hold(c Call) Answer {
	m.closeOverdue(c.Seat)
	own := slices.IndexFunc(m.holds, func(h reservation) bool { return h.buyer == c.Buyer && h.active() })
	if own >= 0 {
		m.closeOverdue(m.holds[own].seat)
	}
	a := Answer{Hold: -1, Status: 409, Version: m.versions[c.Seat]}
	switch {
	case own >= 0 && m.holds[own].state == "CONFIRMED":
		a.Code = "BUYER_ALREADY_BOOKED"
	case own >= 0 && m.holds[own].active():
		a.Code = "BUYER_HAS_ACTIVE_HOLD"
	case m.on(c.Seat) >= 0:
		a.Code = "SEAT_UNAVAILABLE"
	default:
		m.holds = append(m.holds, reservation{c.Buyer, c.Seat, "HELD", m.now + HoldTTL})
		m.versions[c.Seat]++
		return Answer{Status: 201, Hold: len(m.holds) - 1, Version: m.versions[c.Seat]}
	}
	return a
}

func (m *Machine) cancel(c Call) Answer {
	h := &m.holds[c.Hold]
	m.closeOverdue(h.seat)
	a := Answer{Hold: c.Hold, Version: m.versions[h.seat]}
	switch {
	case h.buyer != c.Buyer:
		a.Status, a.Code = 403, "NOT_HOLD_OWNER"
	case h.state != "HELD":
		a.Status, a.Code = ended(h.state)
	default:
		m.end(c.Hold, "CANCELLED")
		a.Status, a.Version = 200, m.versions[h.seat]
	}
	return a
}

func (m *Machine) checkout(c Call) Answer {
	h := &m.holds[c.Hold]
	if m.flaw != FlawLateCheckout {
		m.closeOverdue(h.seat)
	}
	a := Answer{Hold: c.Hold, Version: m.versions[h.seat]}
	_, paying := m.jobs[jobID{c.Hold, "authorize"}]
	switch {
	case h.buyer != c.Buyer:
		a.Status, a.Code = 403, "NOT_HOLD_OWNER"
	case h.state == "HELD":
		h.state, h.until = "PAYMENT_PENDING", m.now+PaymentTTL
		m.versions[h.seat]++
		m.enqueue(jobID{c.Hold, "authorize"})
		a.Status, a.Version = 202, m.versions[h.seat]
	case paying:
		a.Status, a.Code = 409, "CHECKOUT_ALREADY_STARTED"
	default:
		a.Status, a.Code = ended(h.state)
	}
	return a
}

func ended(state string) (int, string) {
	switch state {
	case "CANCELLED":
		return 409, "HOLD_ALREADY_CANCELLED"
	case "EXPIRED":
		return 410, "HOLD_EXPIRED"
	case "DECLINED":
		return 409, "PAYMENT_DECLINED"
	case "PAYMENT_PENDING":
		return 409, "PAYMENT_IN_PROGRESS"
	}
	return 409, "BOOKING_CONFIRMED"
}

func (m *Machine) enqueue(id jobID) {
	m.jobs[id] = job{open: true, allowed: Attempts, available: m.now}
}

func (m *Machine) due(j job) bool {
	return j.open && j.attempts < j.allowed && j.available <= m.now && j.leased <= m.now
}

// take gives one due job to a worker. Which one is up to the service. The call
// carries its choice, and the model says whether that job could be taken.
func (m *Machine) take(c Call) Answer {
	for id, j := range m.jobs { // a worker that died on the last allowed try left nobody to say so
		if j.open && j.attempts >= j.allowed && j.leased != 0 && j.leased <= m.now {
			j.open, j.stuck = false, true
			m.jobs[id] = j
		}
	}
	if c.Job == nil {
		n := 0
		for _, j := range m.jobs {
			if m.due(j) {
				n++
			}
		}
		if n > 0 {
			return Answer{Hold: -1, Refused: fmt.Sprintf("nothing taken, though %d jobs were due", n)}
		}
		return Answer{Hold: -1}
	}
	j, known := m.jobs[*c.Job]
	if !known || !m.due(j) {
		return Answer{Hold: -1, Refused: fmt.Sprintf("took %s of hold %d, which was not due", c.Job.kind, c.Job.hold)}
	}
	j.attempts++
	j.token++
	j.leased = m.now + LeaseTTL
	m.jobs[*c.Job] = j
	m.leases = append(m.leases, lease{*c.Job, j.token})
	return Answer{Hold: c.Job.hold, Token: j.token}
}

// giveBack is a worker that got no answer and lets somebody else try.
func (m *Machine) giveBack(c Call) Answer {
	l := m.leases[c.Lease]
	j := m.jobs[l.job]
	if j.token != l.token || !j.open {
		return Answer{Hold: l.job.hold, Refused: "STALE_LEASE"}
	}
	j.leased, j.available = 0, m.now
	if j.attempts >= j.allowed {
		j.open, j.stuck = false, true
	}
	m.jobs[l.job] = j
	return Answer{Hold: l.job.hold}
}

// settle is the provider's answer to a job, told by the worker that asked or by
// the provider itself.
func (m *Machine) settle(c Call) Answer {
	l := m.leases[c.Lease]
	j := m.jobs[l.job]
	a := Answer{Hold: l.job.hold, Effect: "settled"}
	switch {
	case c.Op == OpReply && j.token != l.token && m.flaw != FlawStaleWorker:
		return Answer{Hold: l.job.hold, Refused: "STALE_LEASE"}
	case j.answered:
		a.Effect = "repeated"
		return a
	}
	j.open, j.answered, j.leased, j.stuck = false, true, 0, false
	m.jobs[l.job] = j
	if l.job.kind != "authorize" {
		return a
	}
	h := &m.holds[l.job.hold]
	m.closeOverdue(h.seat)
	ours := h.state == "PAYMENT_PENDING"
	if next := m.on(h.seat); m.flaw == FlawLateApproval && !ours && !m.declines[h.buyer] && next >= 0 {
		m.holds[next].state, ours = "EXPIRED", true // whoever has the seat now loses it
	}
	switch {
	case m.declines[h.buyer] && ours:
		m.end(l.job.hold, "DECLINED")
		a.Effect = "seat_released"
	case m.declines[h.buyer]:
		a.Effect = "none"
	case ours:
		m.end(l.job.hold, "CONFIRMED") // a sale is a change of the seat like any other
		m.enqueue(jobID{l.job.hold, "capture"})
		a.Effect = "order_confirmed"
	default:
		m.enqueue(jobID{l.job.hold, "void"})
		a.Effect = "void_queued"
	}
	return a
}

// Seats is what anybody looking at the seats must see.
func (m *Machine) Seats() []Seat {
	out := make([]Seat, len(m.versions))
	for i := range out {
		out[i] = Seat{State: "AVAILABLE", Version: m.versions[i], Hold: -1}
		if h := m.on(i); h >= 0 {
			out[i].State, out[i].Hold = m.holds[h].state, h
		}
	}
	return out
}

// left counts payment work that is not finished.
func (m *Machine) left() (open, stuck int) {
	for _, j := range m.jobs {
		if j.open {
			open++
		}
		if j.stuck {
			stuck++
		}
	}
	return open, stuck
}

// Ways to break the rule book, for the fixture that shows a broken service is found.
const (
	FlawLateApproval    = "a late approval takes the seat"
	FlawLateCheckout    = "checkout does not look at the clock"
	FlawRepeatsRunAgain = "a repeated request runs again"
	FlawStaleWorker     = "a replaced worker is believed"
)

var Flaws = []string{FlawLateApproval, FlawLateCheckout, FlawRepeatsRunAgain, FlawStaleWorker}
