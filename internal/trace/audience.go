package trace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// Outcomes of a simulated buyer who arrived. Each has exactly one.
const (
	Booked        = "booked"
	SoldOut       = "sold_out"        // the last seat went first
	SeatsGone     = "seats_gone"      // every seat they wanted was taken
	GaveUp        = "gave_up"         // ran out of patience in the line
	TurnedAway    = "turned_away"     // the line stayed full until their patience ended
	Browsed       = "browsed"         // only wanted to look
	HoldRanOut    = "hold_ran_out"    // had a seat and came back too late
	Declined      = "declined"        // the payment was refused
	PaymentRanOut = "payment_ran_out" // the payment took too long
	TurnRanOut    = "turn_ran_out"    // did not claim a seat during their turn
	Failed        = "failed"          // something answered in a way it should not
	Interrupted   = "interrupted"     // was still busy when the run was stopped
	Dropped       = "dropped"         // the generator had no room for them
	NeverStarted  = "never_started"   // the run was stopped before they came
)

// Audience is what a simulated crowd saw, from the clients' side only. Times
// are milliseconds since the first planned arrival.
type Audience struct {
	Schema      int         `json:"schema"`
	Kind        string      `json:"kind"`
	Source      string      `json:"source"`
	RunID       string      `json:"runId"`
	Event       string      `json:"event"`
	Venue       string      `json:"venue"`
	RecordedAt  time.Time   `json:"recordedAt"`
	Revision    string      `json:"revision"`
	Manifest    ManifestRef `json:"manifest"`
	Environment Environment `json:"environment"`
	Capacity    int         `json:"capacity"`
	Limits      Limits      `json:"limits"`
	ElapsedMs   int64       `json:"elapsedMs"`
	Stopped     *Stopped    `json:"stopped,omitempty"`
	Totals      Totals      `json:"totals"`
	Traffic     Traffic     `json:"traffic"`
	Latency     []Latency   `json:"latency"`
	Timeline    []Tick      `json:"timeline"`
	Actors      []Actor     `json:"actors"`
}

// Limits are what the run was allowed, all from the manifest.
type Limits struct {
	Shopping    int   `json:"shopping"`
	Waiting     int   `json:"waiting"`
	Actors      int   `json:"actors"`
	Connections int   `json:"connections"`
	ArrivalsMs  int   `json:"arrivalsMs"` // over which the arrivals are spread
	DeadlineMs  int64 `json:"deadlineMs"`
}

// Stopped says why a run ended early and what was still open at that moment.
type Stopped struct {
	Reason       string `json:"reason"` // "stopped" or "deadline"
	AtMs         int64  `json:"atMs"`
	NeverStarted int    `json:"neverStarted"`
	Interrupted  int    `json:"interrupted"`
	Waiting      int    `json:"waiting"` // tickets, as the service reported them
	Shopping     int    `json:"shopping"`
	Held         int    `json:"held"` // seats
	Paying       int    `json:"paying"`
	GivenBack    int    `json:"givenBack"` // places and holds returned while cleaning up
}

// Totals add up: planned = started + dropped + neverStarted, and
// started = finished + interrupted.
type Totals struct {
	Planned      int            `json:"planned"`
	Started      int            `json:"started"`
	Dropped      int            `json:"dropped"`
	NeverStarted int            `json:"neverStarted"`
	Finished     int            `json:"finished"`
	Interrupted  int            `json:"interrupted"`
	Outcomes     map[string]int `json:"outcomes"`
}

type Traffic struct {
	Requests     int     `json:"requests"`
	Retries      int     `json:"retries"`
	LostReplies  int     `json:"lostReplies"`
	Called       int     `json:"called"`       // different buyers who got a turn
	PeakInFlight int     `json:"peakInFlight"` // requests open at once
	PeakActors   int     `json:"peakActors"`   // buyers under way at once
	Opened       int     `json:"connectionsOpened"`
	PerSecond    float64 `json:"requestsPerSecond"`
	LateStartMs  float64 `json:"latestStartMs"` // how far the generator fell behind its own schedule
}

// Latency covers one kind of request with one kind of answer. Service is from
// sending to the full reply. Queued is the time before that, spent waiting for
// one of the generator's own connections.
type Latency struct {
	Request   string  `json:"request"`
	Answer    string  `json:"answer"` // ok, refused, busy, unavailable or none
	Count     int     `json:"count"`
	P50Ms     float64 `json:"p50Ms"`
	P95Ms     float64 `json:"p95Ms"`
	P99Ms     float64 `json:"p99Ms"`
	MaxMs     float64 `json:"maxMs"`
	QueuedP95 float64 `json:"queuedP95Ms"`
}

// Tick is how many buyers were where at one moment.
type Tick struct {
	AtMs     int64 `json:"atMs"`
	Arrived  int   `json:"arrived"`
	Waiting  int   `json:"waiting"`
	Shopping int   `json:"shopping"`
	Booked   int   `json:"booked"`
	Gone     int   `json:"gone"` // finished without a seat
}

type Actor struct {
	BuyerID   string `json:"buyerId"`
	Name      string `json:"name"`
	Plan      string `json:"plan"`
	Outcome   string `json:"outcome"`
	Detail    string `json:"detail,omitempty"` // for failed and interrupted
	PlannedMs int    `json:"plannedMs"`
	StartedMs int64  `json:"startedMs,omitempty"`
	EndedMs   int64  `json:"endedMs,omitempty"`
	Ticket    int64  `json:"ticket,omitempty"`
	SeatID    string `json:"seatId,omitempty"`
	OrderID   string `json:"orderId,omitempty"`
	Holds     int    `json:"holds,omitempty"`
	GivenBack int    `json:"givenBack,omitempty"` // holds the buyer cancelled
	Refused   int    `json:"refused,omitempty"`   // seats that were taken when asked for
	Retries   int    `json:"retries,omitempty"`
	Lost      string `json:"lost,omitempty"` // the reply this buyer lost
}

// Explain sums the run up in a few lines of text.
func (j Audience) Explain() string {
	var b strings.Builder
	t := j.Totals
	fmt.Fprintf(&b, "%s: %d buyers for %d seats, %s\n", j.Manifest.ID, t.Planned, j.Capacity, j.RunID)
	fmt.Fprintf(&b, "  %d arrived, planned over %.1f s, everything had ended after %.1f s\n", t.Started, float64(j.Limits.ArrivalsMs)/1000, float64(j.ElapsedMs)/1000)
	names := slices.Sorted(maps.Keys(t.Outcomes))
	slices.SortStableFunc(names, func(a, b string) int { return t.Outcomes[b] - t.Outcomes[a] })
	for _, name := range names {
		fmt.Fprintf(&b, "  %6d  %s\n", t.Outcomes[name], strings.ReplaceAll(name, "_", " "))
	}
	fmt.Fprintf(&b, "  %d requests, at most %d open at once, %d sent again, %d replies lost on purpose\n",
		j.Traffic.Requests, j.Traffic.PeakInFlight, j.Traffic.Retries, j.Traffic.LostReplies)
	if s := j.Stopped; s != nil {
		fmt.Fprintf(&b, "  cut short after %.1f s (%s): %d never started, %d interrupted. Still open then: %d waiting, %d shopping, %d seats held, %d payments\n",
			float64(s.AtMs)/1000, s.Reason, s.NeverStarted, s.Interrupted, s.Waiting, s.Shopping, s.Held, s.Paying)
	}
	return b.String()
}

// ReadAudience loads a journal and refuses anything that only looks like one.
func ReadAudience(path string) (j Audience, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return j, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return j, err
	}
	if j.Schema != 1 || j.Kind != "rush.audience" || j.RunID == "" {
		return j, errors.New("this is not the journal of a crowd")
	}
	return j, nil
}
