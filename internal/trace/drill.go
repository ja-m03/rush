package trace

import (
	"fmt"
	"strings"
	"time"
)

// Who can do something in a drill. The page draws one box for each.
const (
	ByBuyers    = "buyers"
	ByAPI       = "api"
	ByDatabase  = "database"
	ByWorker    = "worker"
	BySpare     = "spare"
	ByProvider  = "provider"
	BySpectator = "spectator"
	ByHarness   = "harness"
	ByCache     = "cache"
)

// Marks of a step the experiment itself caused, or that shows what it is about.
const (
	MarkFault   = "fault"
	MarkStart   = "start"
	MarkRefused = "refused"
	MarkGood    = "good"
)

// Drill is one experiment from the page: what was done, what every program then
// did, and whether it ended as promised. contracts/drill.schema.json is its
// published description.
type Drill struct {
	Schema      int         `json:"schema"`
	Kind        string      `json:"kind"`
	Source      string      `json:"source"`
	Name        string      `json:"name"`
	RunID       string      `json:"runId"`
	SeatID      string      `json:"seatId"`
	Event       string      `json:"event"`
	Venue       string      `json:"venue"`
	RecordedAt  time.Time   `json:"recordedAt"`
	Revision    string      `json:"revision"`
	Manifest    ManifestRef `json:"manifest"`
	Environment Environment `json:"environment"`
	Buyers      []Buyer     `json:"buyers"`
	// Stopped is "asked" or "time" when it was cut short. Then nothing was
	// promised, but everything that had begun was finished or given back.
	Stopped string `json:"stopped,omitempty"`
	TookMs  int64  `json:"tookMs"`
	// ClockErrorMs bounds how far a time from the database may be off after the
	// two clocks were compared.
	ClockErrorMs float64       `json:"clockErrorMs"`
	Steps        []DrillStep   `json:"steps"`
	Parts        []DrillPart   `json:"parts"`
	Promises     []Promise     `json:"promises"`
	Evidence     DrillEvidence `json:"evidence"`
}

type DrillStep struct {
	Seq       int     `json:"seq"`
	AtMs      float64 `json:"atMs"`
	Clock     string  `json:"clock"` // "client" or "database"
	By        string  `json:"by"`
	Text      string  `json:"text"`
	Mark      string  `json:"mark,omitempty"`
	Seat      string  `json:"seat,omitempty"` // the seat's state from here on
	Ref       string  `json:"ref,omitempty"`
	RequestID string  `json:"requestId,omitempty"`
	PID       int     `json:"pid,omitempty"`
	Attempt   int     `json:"attempt,omitempty"`
}

// DrillPart says how much a program had to do with this run, counted from the
// evidence. Zero means that it took no part.
type DrillPart struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
	Did   string `json:"did"`
}

// Promise is one thing that was supposed to be true at the end.
type Promise struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	OK    bool   `json:"ok"`
	Found string `json:"found"`
}

// DrillEvidence is what the steps, the parts and the promises were read from.
type DrillEvidence struct {
	Requests  []DrillRequest `json:"requests"`
	Seat      any            `json:"seat"` // the answer of GET /v1/runs/{run}/seats/{seat}/history
	Attempts  []JobAttempt   `json:"attempts"`
	Answers   []MoneyAnswer  `json:"answers"`
	Provider  []MoneyRequest `json:"provider"`
	Spectator *Watching      `json:"spectator,omitempty"`
	Ended     int            `json:"endedProcess,omitempty"` // the worker the harness killed
}

// DrillRequest is one HTTP request as its client saw it. Without a status the
// answer never arrived.
type DrillRequest struct {
	Buyer      string  `json:"buyer"`
	Does       string  `json:"does"`
	Key        string  `json:"key"`
	SentMs     float64 `json:"sentMs"`
	EndedMs    float64 `json:"endedMs"`
	Status     int     `json:"status"`
	Code       string  `json:"code,omitempty"`
	RequestID  string  `json:"requestId,omitempty"`
	Replayed   bool    `json:"replayed,omitempty"`
	CheckoutID string  `json:"checkoutId,omitempty"`
}

// JobAttempt is one time a worker took a payment up.
type JobAttempt struct {
	Operation string    `json:"operation"`
	Attempt   int       `json:"attempt"`
	Worker    string    `json:"worker"`
	PID       int       `json:"pid"`
	Crew      string    `json:"crew"`
	LeasedAt  time.Time `json:"leasedAt"`
	LeaseEnds time.Time `json:"leaseEnds"`
}

// MoneyAnswer is what booking wrote down about a payment, and what it did then.
type MoneyAnswer struct {
	Operation  string    `json:"operation"`
	Status     string    `json:"status"`
	Source     string    `json:"source"`
	Effect     string    `json:"effect"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// MoneyRequest is one request in the payment service's own records.
type MoneyRequest struct {
	Operation  string    `json:"operation"`
	Attempt    int       `json:"attempt"`
	Handling   string    `json:"handling"`
	ReceivedAt time.Time `json:"receivedAt"`
	// The outcome of the operation this request was for, once there was one.
	Outcome     string     `json:"outcome,omitempty"`
	Ref         string     `json:"ref,omitempty"`
	AvailableAt *time.Time `json:"availableAt,omitempty"`
}

// Watching is what the spectator of a drill received.
type Watching struct {
	CutAfter    int64  `json:"cutAfter"`    // the last change before the connection was cut
	Missed      int    `json:"missed"`      // changes made while nobody was connected
	CaughtUp    int    `json:"caughtUp"`    // of them delivered after the return
	Twice       int    `json:"twice"`       // changes delivered more than once
	EndsAt      int64  `json:"endsAt"`      // the last change they have
	Digest      string `json:"digest"`      // of the seats as they see them
	SeatsDigest string `json:"seatsDigest"` // of the seats as the service has them
}

// Kept is true when it ran to its end and every promise held.
func (d Drill) Kept() bool {
	for _, p := range d.Promises {
		if !p.OK {
			return false
		}
	}
	return d.Stopped == "" && len(d.Promises) > 0
}

// Explain is the same story as on the page, for a terminal.
func (d Drill) Explain() string {
	var b strings.Builder
	for _, s := range d.Steps {
		extra := ""
		if s.PID != 0 {
			extra += fmt.Sprintf(" [process %d]", s.PID)
		}
		if s.Ref != "" {
			extra += "  " + s.Ref
		}
		fmt.Fprintf(&b, "%8.1f ms  %-10s %s%s\n", s.AtMs, s.By, s.Text, extra)
	}
	b.WriteString("\n")
	for _, p := range d.Promises {
		word := "kept  "
		if !p.OK {
			word = "BROKEN"
		}
		fmt.Fprintf(&b, "%s  %s: %s\n", word, p.Label, p.Found)
	}
	if d.Stopped != "" {
		b.WriteString("Stopped early. What had begun was finished or given back.\n")
	}
	return b.String()
}
