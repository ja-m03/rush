package drill

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"rush/internal/trace"
)

// Judge compares the evidence with what the experiment said would happen. It
// needs nothing but the record, so anybody can repeat it. The first promise is
// always that the fault really happened: without it the others prove nothing.
func Judge(d trace.Drill) (out []trace.Promise, err error) {
	h, err := readHistory(d.Evidence.Seat)
	if err != nil {
		return nil, err
	}
	e := d.Evidence
	promise := func(id, label string, ok bool, format string, args ...any) {
		out = append(out, trace.Promise{ID: id, Label: label, OK: ok, Found: fmt.Sprintf(format, args...)})
	}
	name := names(d.Buyers)
	winner, orders := "", []string{}
	var soldAt time.Time
	for _, r := range h.Receipts {
		winner, soldAt, orders = name[r.BuyerID], r.IssuedAt, append(orders, r.OrderID)
	}
	outcomes := func(kind string) (refs []string) {
		for _, p := range e.Provider {
			if p.Outcome == kind {
				refs = append(refs, p.Ref)
			}
		}
		return refs
	}
	checkouts, replayed, held := map[string]bool{}, 0, map[string]time.Time{}
	for _, r := range e.Requests {
		if r.CheckoutID != "" {
			checkouts[r.CheckoutID] = true
		}
		if r.Replayed {
			replayed++
		}
	}
	for _, ev := range h.Events {
		if ev.Kind == "seat.held" {
			held[name[ev.BuyerID]] = ev.OccurredAt
		}
	}
	// abreast is how many requests of a kind were out before the first one was answered.
	abreast := func(does string) (n int) {
		first := -1.0
		for _, r := range e.Requests {
			if r.Does == does && (first < 0 || r.EndedMs < first) {
				first = r.EndedMs
			}
		}
		for _, r := range e.Requests {
			if r.Does == does && r.SentMs < first {
				n++
			}
		}
		return n
	}

	switch d.Name {
	case "rivals":
		refused, unclear := 0, 0
		for _, r := range e.Requests {
			switch {
			case r.Does != "hold" || r.Status == 201:
			case r.Status == 409 && r.Code == "SEAT_UNAVAILABLE":
				refused++
			default:
				unclear++
			}
		}
		n := abreast("hold")
		promise("happened", "They really asked at the same time", n >= 2, "%d requests were on their way before the first answer", n)
		promise("told", "Everybody else is told that it is taken", refused == len(d.Buyers)-1 && unclear == 0, "%d of %d, %d unclear answers", refused, len(d.Buyers)-1, unclear)
	case "double-click":
		n, answered := abreast("checkout"), 0
		for _, r := range e.Requests {
			if r.Does == "checkout" && r.Status == 202 {
				answered++
			}
		}
		promise("happened", "The clicks really overlapped", n >= 2, "%d of %d were on their way before the first answer", n, clicks)
		promise("same", "Every click gets the same answer", answered == clicks && len(checkouts) == 1 && replayed == clicks-1, "%d answers, %s, %d of them repeated", answered, many(len(checkouts), "checkout", "checkouts"), replayed)
	case "late-approval":
		var arrived time.Time
		var taken int
		for _, p := range e.Provider {
			mara := belongs(d, h, p.Operation) == "Mara"
			if mara && p.Outcome == "approved" && p.AvailableAt != nil {
				arrived = *p.AvailableAt
			}
			if mara && p.Outcome == "captured" {
				taken++
			}
		}
		late := !arrived.IsZero() && arrived.After(held["Jonah"]) && !held["Jonah"].IsZero()
		promise("happened", "The approval really came after Jonah had the seat", late, "%d ms after", arrived.Sub(held["Jonah"]).Milliseconds())
		promise("keeps", "Jonah keeps the seat", winner == "Jonah", "the order belongs to %s", orNobody(winner))
		voids := outcomes("voided")
		promise("cancelled", "Mara's approval is cancelled and Mara pays nothing", len(voids) == 1 && taken == 0, "%s %s, %s from Mara", many(len(voids), "cancellation", "cancellations"), strings.Join(voids, " "), many(taken, "collection", "collections"))
	case "lost-reply":
		lost := 0
		for _, r := range e.Requests {
			if r.Status == 0 {
				lost++
			}
		}
		stored := slices.ContainsFunc(h.Attempts, func(a command) bool {
			return a.Operation == "checkout" && a.Replays == 1 && !slices.ContainsFunc(e.Requests, func(r trace.DrillRequest) bool { return r.RequestID == a.RequestID })
		})
		promise("happened", "The first answer was really lost", lost == 1 && stored, "%s without an answer, stored all the same", many(lost, "request", "requests"))
		promise("same", "The second try finds the first one", len(checkouts) == 1 && replayed == 1, "%s, the answer was a repeat", many(len(checkouts), "checkout", "checkouts"))
	case "worker-restart":
		var first, next trace.JobAttempt
		for _, a := range e.Attempts {
			if kindOf(a.Operation) == "authorize" && a.Attempt == 1 {
				first = a
			} else if kindOf(a.Operation) == "authorize" && next.PID == 0 {
				next = a
			}
		}
		promise("happened", "The worker really died with the payment in its hands", e.Ended != 0 && first.PID == e.Ended && next.PID != 0, "process %d had taken it and never reported back", e.Ended)
		promise("reserved", "The seat stays reserved for Mara", winner == "Mara", "Jonah was refused, the order belongs to %s", orNobody(winner))
		took := int64(0)
		if next.PID != 0 {
			took = next.LeasedAt.Sub(first.LeasedAt).Milliseconds()
		}
		promise("taken-over", "Another worker finishes it", next.PID != 0 && next.PID != e.Ended && !next.LeasedAt.Before(first.LeaseEnds), "process %d took it over %.1f s later, once the dead one's claim on it had run out", next.PID, float64(took)/1000)
	case "spectator":
		w := e.Spectator
		if w == nil {
			w = &trace.Watching{}
		}
		promise("happened", "The spectator really missed something", w.Missed > 0, "%s while nobody was connected", many(w.Missed, "change", "changes"))
		promise("unnoticed", "The sale does not wait for spectators", winner == "Jonah" && !soldAt.IsZero(), "%s bought the seat in the meantime", orNobody(winner))
		promise("caught-up", "Every missed change arrives once", w.CaughtUp == w.Missed && w.Twice == 0, "%d of %d arrived, %d twice", w.CaughtUp, w.Missed, w.Twice)
		promise("picture", "The spectator ends with the right picture", w.Digest != "" && w.Digest == w.SeatsDigest, "both have fingerprint %.12s", w.Digest)
	}
	captures := outcomes("captured")
	promise("one-order", "One order for "+d.SeatID, len(orders) == 1, "%s %s", many(len(orders), "order", "orders"), strings.Join(orders, " "))
	promise("paid-once", "The money is collected once", len(captures) == 1, "%s %s", many(len(captures), "collection", "collections"), strings.Join(captures, " "))
	return out, nil
}

func orNobody(name string) string {
	if name == "" {
		return "nobody"
	}
	return name
}

func belongs(d trace.Drill, h history, operation string) string {
	for _, p := range h.Payments {
		if p.OperationKey != operation {
			continue
		}
		for _, x := range h.Holds {
			if x.HoldID == p.HoldID {
				return names(d.Buyers)[x.BuyerID]
			}
		}
	}
	return ""
}
