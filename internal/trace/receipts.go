package trace

// Receipts reshapes a recording for scripts/check_receipts.py, which reads only
// what the two buyers were finally told. An answer that is not final is passed
// on as it is, and the script refuses it.
func (t Trace) Receipts() map[string]any {
	buyers, seen := []string{}, []map[string]any{}
	for _, b := range t.Buyers {
		buyers = append(buyers, b.BuyerID)
	}
	for _, r := range t.Replies {
		var order any
		if r.Ref != "" {
			order = r.Ref
		}
		seen = append(seen, map[string]any{"runId": t.RunID, "seatId": t.SeatID, "buyerId": r.BuyerID, "status": r.Status, "orderId": order})
	}
	return map[string]any{"schema": 1, "source": t.Source, "runId": t.RunID, "seatId": t.SeatID, "buyers": buyers, "observations": seen}
}
