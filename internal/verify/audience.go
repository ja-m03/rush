package verify

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

// facts are what the booking database knows about one buyer.
type facts struct {
	BuyerID  string
	Orders   []string // "order seat"
	Tickets  []string
	Holds    []string
	Refusals int
}

// Audience checks a run made by a simulated crowd, and then compares what every
// single buyer said with what the database knows about that buyer.
func Audience(ctx context.Context, bookings, payments Beginner, j trace.Audience) (Report, error) {
	return inspect(ctx, bookings, payments, j.RunID, &j)
}

const factsSQL = `SELECT b.buyer_id,
	ARRAY(SELECT o.order_id || ' ' || o.seat_id FROM orders o WHERE o.run_id = b.run_id AND o.buyer_id = b.buyer_id),
	ARRAY(SELECT e.state FROM queue_entries e WHERE e.run_id = b.run_id AND e.buyer_id = b.buyer_id ORDER BY e.ticket),
	ARRAY(SELECT r.state FROM reservations r WHERE r.run_id = b.run_id AND r.buyer_id = b.buyer_id ORDER BY r.created_at),
	(SELECT count(*) FROM commands c WHERE c.run_id = b.run_id AND c.buyer_id = b.buyer_id AND c.response->>'code' = 'SEAT_UNAVAILABLE')::int
	FROM buyers b WHERE b.run_id = $1`

// compareCrowd matches the crowd's journal with the database, buyer by buyer.
func compareCrowd(ctx context.Context, tx pgx.Tx, r *Report, j trace.Audience) (bool, error) {
	rows, err := tx.Query(ctx, factsSQL, j.RunID)
	if err != nil {
		return false, err
	}
	known, err := pgx.CollectRows(rows, pgx.RowToStructByPos[facts])
	if err != nil {
		return false, err
	}
	byID := map[string]facts{}
	for _, f := range known {
		byID[f.BuyerID] = f
	}
	var planned int
	var waiting, shopping, held, paying, jobs int
	var digest string
	if err := tx.QueryRow(ctx, `SELECT manifest_sha256, (SELECT count(*) FROM buyers WHERE run_id = $1),
		(SELECT count(*) FROM queue_entries WHERE run_id = $1 AND state = 'WAITING'), (SELECT count(*) FROM queue_entries WHERE run_id = $1 AND state = 'ADMITTED'),
		(SELECT count(*) FROM reservations WHERE run_id = $1 AND state = 'HELD'), (SELECT count(*) FROM reservations WHERE run_id = $1 AND state = 'PAYMENT_PENDING'),
		(SELECT count(*) FROM jobs WHERE run_id = $1 AND state = 'OPEN') FROM runs WHERE run_id = $1`, j.RunID).
		Scan(&digest, &planned, &waiting, &shopping, &held, &paying, &jobs); err != nil {
		return false, err
	}

	seen, outcomes := map[string]bool{}, map[string]int{}
	var wrong []string
	repeated := 0
	for _, a := range j.Actors {
		if seen[a.BuyerID] {
			repeated++
		}
		seen[a.BuyerID] = true
		outcomes[a.Outcome]++
		f, ok := byID[a.BuyerID]
		if !ok {
			wrong = append(wrong, a.BuyerID+": nobody by that name")
		} else if problem := contradiction(a, f); problem != "" {
			wrong = append(wrong, a.BuyerID+" said "+a.Outcome+": "+problem)
		}
	}
	unfinished := outcomes[trace.Dropped] + outcomes[trace.NeverStarted] + outcomes[trace.Interrupted] + outcomes[trace.Failed]
	t := j.Totals
	sums := t.Planned == t.Started+t.Dropped+t.NeverStarted && t.Started == t.Finished+t.Interrupted && t.Planned == planned
	for name, n := range t.Outcomes {
		sums = sums && outcomes[name] == n
	}
	for name, n := range outcomes {
		sums = sums && t.Outcomes[name] == n
	}
	complete := r.check("I8", "Every buyer is accounted for", planned > 0 && sums && repeated == 0 && len(seen) == planned && unfinished == 0,
		"%d planned, %d finished, %d interrupted, %d never started, %d dropped by the generator, %d failed, totals %s", planned, t.Finished-outcomes[trace.Failed],
		outcomes[trace.Interrupted], outcomes[trace.NeverStarted], outcomes[trace.Dropped], outcomes[trace.Failed], map[bool]string{true: "add up", false: "do not add up"}[sums && repeated == 0])
	complete = r.check("CLIENTS", "What each buyer saw is what was stored", len(wrong) == 0 && digest == j.Manifest.SHA256,
		"buyers compared: %d, contradictions: %d%s, same input file: %t", len(j.Actors), len(wrong), firstFew(wrong), digest == j.Manifest.SHA256) && complete
	complete = r.check("DRAINED", "Nothing is left open", waiting+shopping+held+paying+jobs == 0,
		"waiting: %d, shopping: %d, seats held: %d, payments under way: %d, jobs open: %d", waiting, shopping, held, paying, jobs) && complete
	return complete, nil
}

func firstFew(s []string) string {
	if len(s) == 0 {
		return ""
	}
	slices.Sort(s)
	return " (" + strings.Join(s[:min(len(s), 5)], "; ") + ")"
}

// contradiction compares one buyer's own account with the stored rows. It
// returns what does not fit, or nothing.
func contradiction(a trace.Actor, f facts) string {
	last := func(s []string) string {
		if len(s) == 0 {
			return "none"
		}
		return s[len(s)-1]
	}
	ticket, hold := last(f.Tickets), last(f.Holds)
	if a.Outcome == trace.Booked {
		if len(f.Orders) != 1 || f.Orders[0] != a.OrderID+" "+a.SeatID || hold != "CONFIRMED" {
			return fmt.Sprintf("holds the receipt %s for %s, stored are %v and a hold that is %s", a.OrderID, a.SeatID, f.Orders, hold)
		}
	} else if a.OrderID != "" {
		return "has an order number without having booked"
	} else if len(f.Orders) != 0 && a.Outcome != trace.Interrupted && a.Outcome != trace.Failed {
		return fmt.Sprintf("never heard of the stored order %v", f.Orders)
	}
	if a.Outcome == trace.Interrupted || a.Outcome == trace.Failed {
		return "" // stopped between two steps, so any stored state is possible
	}
	cancelled := 0
	for _, s := range f.Holds {
		if s == "CANCELLED" {
			cancelled++
		}
	}
	if len(f.Holds) != a.Holds || cancelled != a.GivenBack || f.Refusals != a.Refused {
		return fmt.Sprintf("counted %d holds, %d given back and %d refusals, stored are %d, %d and %d", a.Holds, a.GivenBack, a.Refused, len(f.Holds), cancelled, f.Refusals)
	}
	fits := true
	switch a.Outcome {
	case trace.Booked: // a turn can end while the payment is under way
		fits = ticket == "SERVED" || ticket == "LAPSED"
	case trace.Dropped, trace.NeverStarted, trace.Browsed, trace.TurnedAway:
		fits = ticket == "none" && hold == "none"
	case trace.GaveUp:
		fits = hold == "none" && ticket != "none" && ticket != "WAITING"
	case trace.SoldOut:
		fits = ticket == "none" || ticket == "SOLD_OUT"
	case trace.SeatsGone:
		fits = a.Refused > 0 && hold != "HELD" && hold != "PAYMENT_PENDING"
	case trace.HoldRanOut:
		fits = hold == "EXPIRED"
	case trace.Declined:
		fits = hold == "DECLINED"
	case trace.PaymentRanOut:
		fits = hold == "EXPIRED"
	case trace.TurnRanOut:
		fits = ticket == "LAPSED"
	default:
		return "that is no known outcome"
	}
	if !fits {
		return fmt.Sprintf("the last ticket is %s and the last hold %s", ticket, hold)
	}
	return ""
}
