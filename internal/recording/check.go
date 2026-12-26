package recording

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"rush/internal/drill"
	"rush/internal/events"
	"rush/internal/trace"
	"rush/internal/verify"
)

const (
	Valid   = "VALID"
	Damaged = "DAMAGED"
)

// Result is what the files say about themselves. It cannot tell who made them:
// somebody who changes every file consistently makes another valid recording.
type Result struct {
	Schema    int            `json:"schema"`
	Name      string         `json:"name"`
	RunID     string         `json:"runId"`
	Verdict   string         `json:"verdict"`
	Shows     string         `json:"shows"` // the verdict about the sale, not about the files
	Method    string         `json:"method"`
	CheckedAt time.Time      `json:"checkedAt"`
	Checks    []verify.Check `json:"checks"`
}

func (r Result) ExitCode() int {
	if r.Verdict == Valid {
		return 0
	}
	return 2
}

func (r *Result) check(id, label string, ok bool, format string, args ...any) bool {
	r.Checks = append(r.Checks, verify.Check{ID: id, Label: label, OK: ok, Detail: fmt.Sprintf(format, args...)})
	return ok
}

// notes collects what is wrong, and says what was looked at if nothing is.
type notes []string

func (n *notes) add(format string, args ...any) { *n = append(*n, fmt.Sprintf(format, args...)) }
func (n notes) or(format string, args ...any) string {
	if len(n) == 0 {
		return fmt.Sprintf(format, args...)
	}
	more := ""
	if len(n) > 5 {
		more = fmt.Sprintf(" and %d more", len(n)-5)
	}
	return strings.Join(n[:min(len(n), 5)], "; ") + more
}

// Check reads a recording from disk and nothing else. Changed bytes show in the
// digests. A change that was made with new digests still has to fit everything
// else in the files: the changes have to rebuild the ending, and every order
// has to be the same one wherever it is mentioned.
func Check(dir string) (r Result) {
	r = Result{Schema: 1, Verdict: Damaged, Method: "the files alone, compared with their index and with each other", CheckedAt: time.Now().UTC()}
	var x Index
	if err := load(dir, IndexFile, &x); err != nil {
		r.check("INDEX", "There is an index", false, "%s", err)
		return r
	}
	r.Name, r.RunID, r.Shows = x.Name, x.RunID, x.Verdict
	ok := r.check("INDEX", "There is an index", x.Schema == 1 && x.Kind == "rush.recording" && namePattern.MatchString(x.Name) && slices.Contains([]string{Duel, Line, Crowd, Drill}, x.Scene) &&
		slices.Contains([]string{trace.Measured, trace.Fixture}, x.Source) && len(x.Manifest.SHA256) == 64 && x.Revision != "" && !x.RecordedAt.IsZero(), "%s, %s, source %s", x.Name, x.Scene, x.Revision)
	if !r.files(dir, x) || !ok {
		return r // nothing else can be trusted to mean anything
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "trace.json"))
	account, err := parseAccount(raw)
	var report Report
	if err == nil {
		err = load(dir, "report.json", &report)
	}
	if !r.check("READABLE", "The account and its check can be read", err == nil, "%s", orFine(err)) {
		return r
	}
	ok = r.check("RUN", "Everything is about one run", account.RunID == x.RunID && report.RunID == x.RunID && account.scene == x.Scene && account.Source == x.Source &&
		report.Source == x.Source && account.Revision == x.Revision && account.Manifest == x.Manifest && account.RecordedAt.Equal(x.RecordedAt), "%s, input %s %.12s", x.RunID, x.Manifest.ID, x.Manifest.SHA256)
	ok = r.verdict(x, report) && ok
	ok = r.orders(dir, x, raw) && ok
	switch x.Scene {
	case Duel:
		ok = r.duel(raw, report) && ok
	case Line:
		ok = r.line(raw, report) && ok
	case Drill:
		ok = r.drill(raw, report) && ok
	case Crowd:
		ok = r.check("PARTS", "It has the seats too", x.Stream != nil, "a crowd without its seats shows only half") && ok
	}
	if x.Stream != nil {
		ok = r.seats(dir, x, raw, report) && ok
	}
	if ok {
		r.Verdict = Valid
	}
	return r
}

func orFine(err error) string {
	if err != nil {
		return err.Error()
	}
	return "both"
}

func (r *Result) files(dir string, x Index) bool {
	var wrong notes
	bytes, listed := 0, map[string]bool{}
	for _, f := range x.Files {
		if !pathPattern.MatchString(f.Path) || listed[f.Path] {
			wrong.add("%q is no proper name", f.Path)
			continue
		}
		listed[f.Path] = true
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path)))
		switch {
		case err != nil:
			wrong.add("%s is missing", f.Path)
		case len(raw) != f.Bytes:
			wrong.add("%s has %d bytes instead of %d", f.Path, len(raw), f.Bytes)
		case digest(raw) != f.SHA256:
			wrong.add("%s was changed", f.Path)
		}
		bytes += len(raw)
	}
	present, err := list(dir)
	if err != nil {
		wrong.add("%s", err)
	}
	for _, p := range present {
		if !listed[p] {
			wrong.add("%s is not in the index", p)
		}
	}
	for _, needed := range []string{"trace.json", "report.json"} {
		if !listed[needed] {
			wrong.add("%s is not in the index", needed)
		}
	}
	ok := r.check("FILES", "Every file is as it was", len(wrong) == 0, "%s", wrong.or("%d files, %d bytes", len(x.Files), bytes))
	var leaks notes
	for _, p := range append(present, IndexFile) {
		raw, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if found := private(raw); found != nil {
			leaks.add("%s contains something like %q", p, found)
		}
	}
	return r.check("CLEAN", "Nothing private is in it", len(leaks) == 0, "%s", leaks.or("no path, address, credential or mail address of the machine it was made on")) && ok
}

func (r *Result) verdict(x Index, report Report) bool {
	failed := 0
	for _, c := range report.Checks {
		if !c.OK {
			failed++
		}
	}
	sound := len(report.Checks) > 0 && (report.Verdict == verify.OneWinner) == (failed == 0)
	return r.check("VERDICT", "The check found what it was meant to find", sound && report.Verdict == x.Expected && report.Expected == x.Expected && x.Verdict == x.Expected && report.VerifiedAt.Equal(x.VerifiedAt),
		"expected %s, found %s, %d of %d rules failed", x.Expected, report.Verdict, failed, len(report.Checks))
}

// orders follows every mention of an order number, in any file, to the receipt
// it belongs to. The steps are what the page plays, so they count as much as
// the answers. The rows of seats have rules of their own.
func (r *Result) orders(dir string, x Index, raw []byte) bool {
	var from struct {
		Issued []trace.Issue
		Sales  []struct{ OrderID, BuyerID string }
		Actors []struct{ OrderID, BuyerID string }
		Steps  []struct{ Ref, BuyerID string }
		// Of an experiment.
		Evidence struct {
			Seat struct {
				Receipts []struct{ OrderID, BuyerID string }
			}
		}
	}
	var wrong notes
	if err := json.Unmarshal(raw, &from); err != nil {
		return r.check("ORDERS", "Every order leads to its receipt", false, "%s", err)
	}
	holder := map[string]string{}
	for _, i := range from.Issued {
		holder[i.Ref] = i.BuyerID
	}
	for _, o := range slices.Concat(from.Sales, from.Actors, from.Evidence.Seat.Receipts) {
		if o.OrderID != "" { // most of a crowd gets none
			holder[o.OrderID] = o.BuyerID
		}
	}
	for i, s := range from.Steps {
		if strings.HasPrefix(s.Ref, "ord_") && s.BuyerID != "" && holder[s.Ref] != s.BuyerID {
			wrong.add("step %d gives %s to somebody else", i+1, s.Ref)
		}
	}
	mentions := 0
	for _, f := range x.Files {
		if strings.Contains(f.Path, "/") {
			continue
		}
		text, err := os.ReadFile(filepath.Join(dir, f.Path))
		if err != nil {
			wrong.add("%s", err)
		}
		for _, id := range orderNumber.FindAllString(string(text), -1) {
			mentions++
			if _, known := holder[id]; !known {
				wrong.add("%s mentions %s, which has no receipt", f.Path, id)
			}
		}
	}
	return r.check("ORDERS", "Every order leads to its receipt", len(wrong) == 0, "%s", wrong.or("%d mentions of %d orders", mentions, len(holder)))
}

func (r *Result) duel(raw []byte, report Report) bool {
	var t trace.Trace
	if err := json.Unmarshal(raw, &t); err != nil {
		return r.check("ACCOUNT", "The account holds together", false, "%s", err)
	}
	mine := verify.Trace(t)
	return r.check("ACCOUNT", "The account holds together", mine.Verdict == report.Verdict && mine.DistinctRefs == report.DistinctRefs && slices.Equal(slices.Sorted(slices.Values(mine.ConflictingRef)), slices.Sorted(slices.Values(report.ConflictingRef))),
		"checked again from its %d steps: %s, orders: %d, the report says %s and %d. %s", len(t.Steps), mine.Verdict, mine.DistinctRefs, report.Verdict, report.DistinctRefs, whatFailed(mine.Checks))
}

func whatFailed(checks []verify.Check) string {
	for _, c := range checks {
		if !c.OK {
			return failing(checks)
		}
	}
	return "Nothing contradicts itself"
}

func (r *Result) drill(raw []byte, report Report) bool {
	var d trace.Drill
	err := json.Unmarshal(raw, &d)
	var wrong notes
	if err != nil {
		wrong.add("%s", err)
	} else if again, err := drill.Judge(d); err != nil {
		wrong.add("%s", err)
	} else {
		if !slices.Equal(again, d.Promises) {
			wrong.add("judged again, its evidence says something else than its promises")
		}
		if !d.Kept() && report.Verdict == verify.OneWinner {
			wrong.add("a promise was broken")
		}
		for i, s := range d.Steps {
			if s.Seq != i+1 || (i > 0 && s.AtMs < d.Steps[i-1].AtMs) {
				wrong.add("step %d is missing or out of order", i+1)
				break
			}
		}
	}
	return r.check("ACCOUNT", "The account holds together", len(wrong) == 0, "%s", wrong.or("%d steps, and %d promises judged again from the evidence", len(d.Steps), len(d.Promises)))
}

func (r *Result) line(raw []byte, report Report) bool {
	var t trace.Room
	var wrong notes
	if err := json.Unmarshal(raw, &t); err != nil {
		wrong.add("%s", err)
	}
	served, seats, orders := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var latest int64
	for i, k := range t.Tickets {
		if k.Number != int64(i+1) {
			wrong.add("ticket %d is missing", i+1)
			break
		}
		if k.State == "SERVED" {
			served[k.BuyerID] = true
		}
		if k.CalledUs != nil {
			if *k.CalledUs < latest {
				wrong.add("ticket %d was called before one in front of it", k.Number)
			}
			latest = max(latest, *k.CalledUs)
		}
	}
	for _, s := range t.Sales {
		if seats[s.SeatID] || orders[s.OrderID] || !slices.Contains(t.Seats, s.SeatID) || !strings.HasPrefix(s.OrderID, "ord_") {
			wrong.add("the sale of %s to %s does not fit", s.SeatID, s.BuyerID)
		}
		seats[s.SeatID], orders[s.OrderID] = true, true
		if !served[s.BuyerID] && !slices.ContainsFunc(t.Tickets, func(k trace.Ticket) bool { return k.BuyerID == s.BuyerID && k.State == "LAPSED" }) {
			wrong.add("%s bought without a turn", s.BuyerID)
		}
	}
	if len(orders) != report.DistinctRefs {
		wrong.add("%d orders, the report counted %d", len(orders), report.DistinctRefs)
	}
	return r.check("ACCOUNT", "The account holds together", len(wrong) == 0, "%s", wrong.or("%d tickets called in order, %d seats sold once", len(t.Tickets), len(t.Sales)))
}

// seats plays every part from nothing, and compares the ending with what the
// booking tables had, with the evidence of each seat and with each buyer's own
// account.
func (r *Result) seats(dir string, x Index, raw []byte, report Report) bool {
	var gaps, rebuilt, story notes
	rows := map[string]Row{}
	names, sales := []string{}, map[string]string{} // order -> "seat buyer"
	for _, f := range x.Files {
		row, isRow := strings.CutPrefix(f.Path, "seats/")
		if !isRow {
			continue
		}
		var v Row
		if err := load(dir, f.Path, &v); err != nil {
			story.add("%s", err)
			continue
		}
		if v.Row+".json" != row || v.RunID != x.RunID || v.Revision != x.Revision || v.Source != x.Source || v.Kind != "rush.seats" {
			story.add("%s is from another run or row", f.Path)
		}
		rows[v.Row] = v
		names = append(names, slices.Collect(maps.Keys(v.Seats))...)
	}

	room, changes := newPlayer(names), map[string][]events.Event{}
	for i, c := range x.Stream.Chunks {
		var p Part
		if err := load(dir, c.Path, &p); err != nil {
			gaps.add("%s", err)
			break
		}
		first := int64(0)
		if len(p.Events) > 0 {
			first = p.Events[0].ElapsedMs
		}
		if p.Kind != "rush.chunk" || p.RunID != x.RunID || c.Path != fmt.Sprintf("stream/%03d.json", i) || c.After != room.at || c.FromMs != first {
			gaps.add("%s does not go on from change %d", c.Path, room.at)
			break
		}
		if want := room.snapshot(x.RunID, x.Stream.StartedAt); !same(p.Start, want) {
			rebuilt.add("%s does not start with the seats as they were after change %d", c.Path, room.at)
		}
		for _, e := range p.Events {
			if err := room.apply(e); err != nil {
				gaps.add("%s", err)
				break
			}
			changes[e.SeatID] = append(changes[e.SeatID], e)
		}
		if len(gaps) > 0 {
			break
		}
		if end := room.snapshot(x.RunID, x.Stream.StartedAt); c.Through != room.at || c.Digest != end.Digest {
			rebuilt.add("after %s the seats are different from what the index says", c.Path)
		}
	}
	end := room.snapshot(x.RunID, x.Stream.StartedAt)
	if len(x.Stream.Chunks) == 0 || room.at != x.Stream.Cursor {
		gaps.add("it ends at change %d and not at %d", room.at, x.Stream.Cursor)
	}
	ok := r.check("CHANGES", "No change is missing", len(gaps) == 0, "%s", gaps.or("%d changes in %d parts, each following from the one before", room.at, len(x.Stream.Chunks)))
	if end.Digest != x.Stream.Digest || end.Counts != x.Stream.Counts || end.ElapsedMs != x.Stream.ElapsedMs || len(names) != x.Stream.Seats {
		rebuilt.add("played from the start it ends at %.12s, booked was %.12s", end.Digest, x.Stream.Digest)
	}
	ok = r.check("ENDING", "Played from nothing, it ends as booked", len(rebuilt) == 0, "%s", rebuilt.or("%d seats, digest %.12s", len(names), end.Digest)) && ok

	receipts := 0
	for _, row := range rows {
		for name, s := range row.Seats {
			if !slices.Equal(s.Changes, changes[name]) {
				story.add("the changes of %s are not those of the stream", name)
				continue
			}
			receipts += len(s.Receipts)
			for _, receipt := range s.Receipts {
				sales[receipt.OrderID] = name + " " + receipt.BuyerID
			}
			seat := room.seats[name]
			if problem := contradiction(s, seat); problem != "" {
				story.add("%s: %s", name, problem)
			}
		}
	}
	if receipts != report.DistinctRefs || len(sales) != receipts {
		story.add("%d receipts with %d different orders, the report counted %d", receipts, len(sales), report.DistinctRefs)
	}
	slices.Sort(story)
	ok = r.check("EVIDENCE", "Every sold seat has one order and one payment", len(story) == 0, "%s", story.or("%d seats compared, %d orders", len(names), receipts)) && ok

	if x.Scene != Crowd {
		return ok
	}
	var j trace.Audience
	var wrong notes
	if err := json.Unmarshal(raw, &j); err != nil {
		wrong.add("%s", err)
	}
	told, outcomes := map[string]bool{}, map[string]int{}
	for _, a := range j.Actors {
		outcomes[a.Outcome]++
		if a.OrderID == "" {
			continue
		}
		if sales[a.OrderID] != a.SeatID+" "+a.BuyerID {
			wrong.add("%s has order %s for %s, the seat's receipt says %q", a.BuyerID, a.OrderID, a.SeatID, sales[a.OrderID])
		}
		told[a.OrderID] = true
	}
	cut := outcomes[trace.Interrupted] + outcomes[trace.Failed]
	if untold := len(sales) - len(told); untold > cut {
		wrong.add("%d orders nobody was told about", untold)
	}
	if !maps.Equal(outcomes, j.Totals.Outcomes) || len(j.Actors) != j.Totals.Planned {
		wrong.add("%d buyers do not add up to its totals", len(j.Actors))
	}
	return r.check("ACCOUNT", "What each buyer said fits the seats", len(wrong) == 0, "%s", wrong.or("%d buyers, %d of them with an order", len(j.Actors), len(told))) && ok
}

// contradiction compares what different tables said about one seat.
func contradiction(s Seat, seat events.Seat) string {
	sold := seat.State == "CONFIRMED"
	if sold != (len(s.Receipts) == 1) {
		return fmt.Sprintf("it is %s with %d receipts", seat.State, len(s.Receipts))
	}
	claims := 0
	for _, e := range s.Changes {
		if e.Kind == "seat.held" {
			claims++
		}
	}
	if claims != len(s.Holds) {
		return fmt.Sprintf("%d claims and %d holds", claims, len(s.Holds))
	}
	if !sold {
		return ""
	}
	captured := 0
	for _, p := range s.Payments {
		if p.Kind == "capture" && p.Status == "captured" && p.HoldID == seat.HoldID {
			captured++
		}
	}
	if captured != 1 {
		return fmt.Sprintf("its payment was collected %d times", captured)
	}
	for _, h := range s.Holds {
		if h.HoldID == seat.HoldID {
			if h.OrderID != s.Receipts[0].OrderID || h.BuyerID != s.Receipts[0].BuyerID {
				return fmt.Sprintf("its hold belongs to order %s of %s, its receipt is %s of %s", h.OrderID, h.BuyerID, s.Receipts[0].OrderID, s.Receipts[0].BuyerID)
			}
			return ""
		}
	}
	return "nobody held it before it was sold"
}

func same(a, b events.Snapshot) bool {
	return a.RunID == b.RunID && a.Cursor == b.Cursor && a.ElapsedMs == b.ElapsedMs && a.Counts == b.Counts && a.Digest == b.Digest && a.StartedAt.Equal(b.StartedAt) && slices.Equal(a.Seats, b.Seats)
}
