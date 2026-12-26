package verify

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// sale is one checkout as booking recorded it.
type sale struct {
	ID, Buyer, Currency  string
	Amount               int64
	State                string
	Orders               int
	Order, OrderAuth     string
	Open, Stuck, Refused int
	SaidAuth, SaidEffect string // what booking remembers of the answers
	SaidApproved         string
}

// charge is one authorization as the provider recorded it.
type charge struct {
	Auth, Payment, Buyer, Currency string
	Amount                         int64
	Captures, Voids                int
	Effect                         string
}

// payments is I4. It compares booking's tables with the provider's own, in two
// databases that share nothing but the operation keys. Booking is read first:
// once it has no open job, the provider's side of the run can no longer change.
func payments(ctx context.Context, booking, provider pgx.Tx, r *Report, runID string) error {
	const label = "Every payment is accounted for"
	rows, err := booking.Query(ctx, `
		SELECT c.checkout_id, c.buyer_id, c.currency, c.amount_minor, h.state,
		  (SELECT count(*) FROM orders o WHERE o.run_id = c.run_id AND o.checkout_id = c.checkout_id),
		  coalesce((SELECT min(order_id) FROM orders o WHERE o.run_id = c.run_id AND o.checkout_id = c.checkout_id), ''),
		  coalesce((SELECT min(authorization_id) FROM orders o WHERE o.run_id = c.run_id AND o.checkout_id = c.checkout_id), ''),
		  (SELECT count(*) FROM jobs j WHERE j.run_id = c.run_id AND j.checkout_id = c.checkout_id AND j.state = 'OPEN'),
		  (SELECT count(*) FROM jobs j WHERE j.run_id = c.run_id AND j.checkout_id = c.checkout_id AND j.state = 'EXHAUSTED'),
		  count(*) FILTER (WHERE a.status = 'refused'),
		  coalesce(max(a.authorization_id) FILTER (WHERE a.status = 'approved'), ''),
		  coalesce(max(a.effect_id) FILTER (WHERE a.status IN ('captured', 'voided')), ''),
		  coalesce(max(a.status) FILTER (WHERE a.status IN ('approved', 'declined')), '')
		FROM checkouts c JOIN reservations h USING (run_id, reservation_id)
		LEFT JOIN jobs k ON k.run_id = c.run_id AND k.checkout_id = c.checkout_id
		LEFT JOIN payment_answers a ON a.run_id = k.run_id AND a.operation_key = k.operation_key
		WHERE c.run_id = $1 GROUP BY c.run_id, c.checkout_id, h.run_id, h.reservation_id ORDER BY c.checkout_id`, runID)
	if err != nil {
		return err
	}
	sales, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sale])
	if err != nil {
		return err
	}
	if provider == nil {
		// Without the provider's records nothing can be said about payments.
		r.check("I4", label, len(sales) == 0, "checkouts: %d, the provider's records were not read", len(sales))
		return nil
	}
	rows, err = provider.Query(ctx, `
		SELECT a.authorization_id, o.payment_id, o.buyer_id, o.currency, o.amount_minor,
		  count(*) FILTER (WHERE s.kind = 'capture'), count(*) FILTER (WHERE s.kind = 'void'), coalesce(min(s.effect_id), '')
		FROM authorizations a JOIN operations o USING (run_id, operation_key)
		LEFT JOIN settlements s ON s.run_id = a.run_id AND s.authorization_id = a.authorization_id
		WHERE a.run_id = $1 GROUP BY a.authorization_id, o.run_id, o.operation_key ORDER BY 1`, runID)
	if err != nil {
		return err
	}
	charges, err := pgx.CollectRows(rows, pgx.RowToStructByPos[charge])
	if err != nil {
		return err
	}
	declined := map[string]bool{}
	rows, err = provider.Query(ctx, `SELECT payment_id FROM operations WHERE run_id = $1 AND kind = 'authorize' AND outcome = 'declined'`, runID)
	if err != nil {
		return err
	}
	refused, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range refused {
		declined[id] = true
	}
	// Effects without an authorization cannot be reached through the join above.
	var requests, strayEffects int
	if err := provider.QueryRow(ctx, `SELECT (SELECT count(*) FROM attempts WHERE run_id = $1),
		(SELECT count(*) FROM settlements s WHERE run_id = $1 AND NOT EXISTS
			(SELECT FROM authorizations a WHERE a.run_id = s.run_id AND a.authorization_id = s.authorization_id))`, runID).
		Scan(&requests, &strayEffects); err != nil {
		return err
	}

	problems := reconcile(sales, charges, declined)
	if strayEffects > 0 {
		problems = append(problems, fmt.Sprintf("%d payment effects without an authorization", strayEffects))
	}
	captures, voids := 0, 0
	for _, c := range charges {
		captures += c.Captures
		voids += c.Voids
	}
	r.Payments = &PaymentCounts{Requests: requests, Authorizations: len(charges), Captures: captures, Voids: voids, Declines: len(declined)}
	slices.Sort(problems)
	r.check("I4", label, len(problems) == 0, "%s", orElse(problems, fmt.Sprintf(
		"requests at the provider: %d, approved: %d, declined: %d, captured: %d, voided: %d", requests, len(charges), len(declined), captures, voids)))
	return nil
}

// reconcile matches both sides in both directions.
func reconcile(sales []sale, charges []charge, declined map[string]bool) (problems []string) {
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	known := map[string]sale{}
	charged := map[string]charge{}
	for _, s := range sales {
		known[s.ID] = s
	}
	for _, c := range charges {
		if _, twice := charged[c.Payment]; twice {
			problem("%s was authorized twice", c.Payment)
		}
		charged[c.Payment] = c
		s, ok := known[c.Payment]
		switch {
		case !ok:
			problem("%s was charged for a checkout that does not exist", c.Auth)
		case s.Amount != c.Amount || s.Currency != c.Currency || s.Buyer != c.Buyer:
			problem("%s was charged with another price or buyer than agreed", c.Payment)
		case c.Captures > 0 && (s.Orders != 1 || s.OrderAuth != c.Auth):
			problem("%s was captured without an order for it", c.Auth)
		}
	}
	for _, s := range sales {
		c, approved := charged[s.ID]
		switch {
		case s.Stuck > 0 || s.Refused > 0:
			problem("%s is unresolved and needs attention", s.ID)
			continue
		case s.Open > 0:
			problem("%s is still being settled", s.ID)
			continue
		}
		if (s.State == "CONFIRMED") != (s.Orders == 1) {
			problem("%s is %s with %d orders", s.ID, s.State, s.Orders)
		}
		if s.Orders > 0 && c.Captures != 1 {
			problem("%s has %d captures, wanted 1", s.Order, c.Captures)
		}
		if s.Orders == 0 && approved && (c.Voids != 1 || c.Captures != 0) {
			problem("%s was approved without an order, and has %d voids and %d captures", s.ID, c.Voids, c.Captures)
		}
		if !approved && !declined[s.ID] {
			problem("the provider has no answer on record for %s", s.ID)
		}
		said := map[bool]string{true: "approved", false: "declined"}[approved]
		if s.SaidApproved != said || (approved && (s.SaidAuth != c.Auth || s.SaidEffect != c.Effect)) {
			problem("booking and provider remember %s differently", s.ID)
		}
	}
	return problems
}
