// Package verify is the second opinion. It imports neither the booking service
// nor the baseline experiment, so a mistake in one of them cannot hide here.
package verify

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"rush/internal/trace"
)

const (
	OneWinner  = "ONE_WINNER"
	Oversold   = "OVERSOLD"
	Incomplete = "INCOMPLETE"
)

type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type Report struct {
	Schema     int       `json:"schema"`
	RunID      string    `json:"runId"`
	Strategy   string    `json:"strategy"`
	Stage      string    `json:"stage"`
	Source     string    `json:"source"`
	Verdict    string    `json:"verdict"`
	Method     string    `json:"method"`
	VerifiedAt time.Time `json:"verifiedAt"`
	// DistinctRefs is the number of different order numbers ever issued.
	DistinctRefs int `json:"distinctRefs"`
	// Holds is how many times a seat was given to a buyer, including holds that
	// have ended since. Payments counts what the provider did. Both are only
	// known for protected runs.
	Holds          int            `json:"holds,omitempty"`
	Payments       *PaymentCounts `json:"payments,omitempty"`
	ConflictingRef []string       `json:"conflictingRefs"`
	// SeatCountAlone is what a count of occupied seats would have concluded.
	SeatCountAlone string  `json:"seatCountAlone"`
	Checks         []Check `json:"checks"`
}

// PaymentCounts keeps requests and effects apart. Repeated requests are normal,
// repeated effects would not be.
type PaymentCounts struct {
	Requests       int `json:"requests"`
	Authorizations int `json:"authorizations"`
	Captures       int `json:"captures"`
	Voids          int `json:"voids"`
	Declines       int `json:"declines"`
}

// ExitCode separates a detected oversell from data that proves nothing.
func (r Report) ExitCode() int {
	switch r.Verdict {
	case OneWinner:
		return 0
	case Oversold:
		return 1
	default:
		return 2
	}
}

func (r *Report) check(id, label string, ok bool, format string, args ...any) bool {
	r.Checks = append(r.Checks, Check{id, label, ok, fmt.Sprintf(format, args...)})
	return ok
}

// Trace checks a recording using only what it contains.
func Trace(t trace.Trace) Report {
	r := Report{
		Schema: 1, RunID: t.RunID, Strategy: t.Strategy, Stage: t.Stage, Source: t.Source,
		Method: "recorded replies compared with recorded issuance", VerifiedAt: time.Now().UTC(),
		ConflictingRef: []string{}, SeatCountAlone: seatCount(t.Final),
	}
	complete := r.shape(t)
	complete = r.steps(t) && complete
	complete = r.replies(t) && complete
	complete = r.ledger(t) && complete

	owners := map[string]bool{}
	for _, issue := range t.Issued {
		owners[issue.Ref] = true
	}
	r.DistinctRefs = len(owners)
	single := r.check("I2", "One owner per seat", len(owners) == 1,
		"distinct orders issued for %s: %d", t.SeatID, len(owners))
	if len(owners) > 1 {
		for ref := range owners {
			r.ConflictingRef = append(r.ConflictingRef, ref)
		}
		slices.Sort(r.ConflictingRef)
	}
	switch {
	case !complete || len(owners) == 0:
		r.Verdict = Incomplete
	case !single:
		r.Verdict = Oversold
	default:
		r.Verdict = OneWinner
	}
	return r
}

func seatCount(f trace.FinalRead) string {
	if f.Capacity > 0 && f.OccupiedSeats <= f.Capacity {
		return fmt.Sprintf("%d of %d seats occupied, looks fine", f.OccupiedSeats, f.Capacity)
	}
	return fmt.Sprintf("%d of %d seats occupied, looks wrong", f.OccupiedSeats, f.Capacity)
}

func (r *Report) shape(t trace.Trace) bool {
	ok := t.Schema == 1 && t.Kind == "rush.duel" && t.RunID != "" && t.SeatID != "" &&
		(t.Strategy == trace.StrategyBaseline || t.Strategy == trace.StrategyProtected) && t.Stage == trace.StageReceipt && (t.Source == trace.Measured || t.Source == trace.Fixture) &&
		len(t.Manifest.SHA256) == 64 && t.Final.SeatState != "" && t.Final.Capacity > 0
	return r.check("SHAPE", "Recording is well formed", ok, "schema %d, %s strategy, %s stage", t.Schema, t.Strategy, t.Stage)
}

// steps detects truncation: numbering is dense and the last step is the final read.
func (r *Report) steps(t trace.Trace) bool {
	ok := len(t.Steps) > 0 && t.Steps[len(t.Steps)-1].Kind == "seat.final"
	for i, s := range t.Steps {
		ok = ok && s.Seq == i+1 && (i == 0 || s.AtUs >= t.Steps[i-1].AtUs)
	}
	return r.check("I7", "No step is missing", ok, "%d steps in order, ending with the final read", len(t.Steps))
}

// replies requires one settled answer per planned buyer. A timeout settles nothing.
func (r *Report) replies(t trace.Trace) bool {
	final := map[string]trace.Reply{}
	var problems []string
	for _, b := range t.Buyers {
		if _, dup := final[b.BuyerID]; dup || b.BuyerID == "" {
			problems = append(problems, "buyer list repeats "+b.BuyerID)
		}
		final[b.BuyerID] = trace.Reply{}
	}
	for _, reply := range t.Replies {
		previous, planned := final[reply.BuyerID]
		switch {
		case !planned:
			problems = append(problems, "unplanned buyer "+reply.BuyerID)
		case reply.Status != trace.Confirmed && reply.Status != trace.Unavailable:
			problems = append(problems, fmt.Sprintf("%s has no settled answer (%s)", reply.BuyerID, reply.Status))
		case (reply.Status == trace.Confirmed) != (reply.Ref != ""):
			problems = append(problems, reply.BuyerID+" has a reference that contradicts the answer")
		case previous.Status != "" && (previous.Status != reply.Status || previous.Ref != reply.Ref):
			problems = append(problems, reply.BuyerID+" was told two different things")
		}
		if planned {
			final[reply.BuyerID] = reply
		}
	}
	settled := 0
	for id, reply := range final {
		if reply.Status == "" {
			problems = append(problems, "no reply recorded for "+id)
		} else {
			settled++
		}
	}
	if len(t.Buyers) < 2 {
		problems = append(problems, "fewer than two buyers planned")
	}
	slices.Sort(problems)
	return r.check("I8", "Every buyer is accounted for", len(problems) == 0, "%s",
		orElse(problems, fmt.Sprintf("%d planned, %d settled", len(t.Buyers), settled)))
}

// ledger reconciles what buyers were told with what was durably issued.
func (r *Report) ledger(t trace.Trace) bool {
	issued := map[string]trace.Issue{}
	var problems []string
	for _, issue := range t.Issued {
		if _, dup := issued[issue.Ref]; dup || issue.Ref == "" {
			problems = append(problems, "repeated or empty issuance "+issue.Ref)
		}
		if issue.SeatID != t.SeatID {
			problems = append(problems, issue.Ref+" is for another seat")
		}
		issued[issue.Ref] = issue
	}
	told := map[string]string{}
	for _, reply := range t.Replies {
		if reply.Ref == "" {
			continue
		}
		told[reply.Ref] = reply.BuyerID
		if issue, ok := issued[reply.Ref]; !ok {
			problems = append(problems, reply.Ref+" was promised but never recorded")
		} else if issue.BuyerID != reply.BuyerID {
			problems = append(problems, reply.Ref+" belongs to a different buyer")
		}
	}
	for ref := range issued {
		if told[ref] == "" {
			problems = append(problems, ref+" was recorded but no buyer was told")
		}
	}
	if _, ok := issued[t.Final.Ref]; !ok {
		problems = append(problems, "the final seat row points at no recorded issuance")
	}
	slices.Sort(problems)
	return r.check("I3", "Replies match the ledger", len(problems) == 0, "%s",
		orElse(problems, fmt.Sprintf("%d issued, %d told", len(issued), len(told))))
}

func orElse(problems []string, fine string) string {
	if len(problems) == 0 {
		return fine
	}
	return strings.Join(problems, "; ")
}
