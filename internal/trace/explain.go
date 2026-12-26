package trace

import (
	"fmt"
	"strings"
)

// Explain tells the story of a recording in plain sentences.
func (t Trace) Explain() string {
	names := map[string]string{}
	for _, b := range t.Buyers {
		names[b.BuyerID] = b.Name
	}
	var out strings.Builder
	line := func(at int64, format string, args ...any) {
		fmt.Fprintf(&out, "%9.3f ms  %s\n", float64(at)/1000, fmt.Sprintf(format, args...))
	}
	fmt.Fprintf(&out, "%s, seat %s, %s strategy, run %s\n%s\n", t.Event, t.SeatID, t.Strategy, t.RunID, t.Timing.Description)
	for _, s := range t.Steps {
		who := names[s.BuyerID]
		switch s.Kind {
		case "read.returned":
			line(s.AtUs, "%s sees %s %s", who, t.SeatID, strings.ToLower(s.SeatState))
		case "write.sent":
			line(s.AtUs, "%s writes order %s without checking again", who, s.Ref)
		case "request.sent":
			line(s.AtUs, "%s asks to hold %s", who, t.SeatID)
		case "claim.decided":
			line(s.AtUs, "PostgreSQL decides for %s: %s, seat version %d, waited %d us for the row", who, s.Outcome, s.SeatVersion, s.RowWaitUs)
		case "reply.received":
			line(s.AtUs, "%s is told %s %s", who, s.Outcome, s.Ref)
		case "checkout.sent":
			line(s.AtUs, "%s checks out", who)
		case "checkout.accepted":
			line(s.AtUs, "%s is told that payment %s has started", who, s.Ref)
		case "seat.confirmed":
			line(s.AtUs, "Payment approved. PostgreSQL stores order %s for %s", s.Ref, who)
		case "payment.captured":
			line(s.AtUs, "The payment is captured once, as %s", s.Ref)
		case "seat.final":
			line(s.AtUs, "The seat row says %s for %s, version %d", s.SeatState, names[t.Final.HolderBuyerID], s.SeatVersion)
		}
	}
	fmt.Fprintf(&out, "Orders issued for one seat: %d.\n", len(t.Issued))
	return out.String()
}
