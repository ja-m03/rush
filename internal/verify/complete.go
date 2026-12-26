package verify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"rush/internal/trace"

	"github.com/jackc/pgx/v5"
)

// The complete check goes through all eight invariants, I1 to I8, and says for
// each what it rests on. It adds to Run and Stream what neither of them does:
// it replays the sale change by change, jumps to random places in what
// spectators were shown, and compares with what was written down before a
// restart.

// The ways one invariant can come out. An invariant that was not looked at is
// never reported as one that holds.
const (
	Holds      = "holds"
	Broken     = "broken"
	NotChecked = "not checked"
)

type Invariant struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Status string  `json:"status"`
	Note   string  `json:"note,omitempty"` // what was not looked at, and why
	Checks []Check `json:"checks"`
}

// Unresolved is a payment that somebody has to look at. It is named, one by one.
type Unresolved struct {
	Operation  string `json:"operation"`
	CheckoutID string `json:"checkoutId"`
	SeatID     string `json:"seatId"`
	BuyerID    string `json:"buyerId"`
	OrderID    string `json:"orderId,omitempty"`
	State      string `json:"state"` // open, given_up or refused
	Attempts   int    `json:"attempts"`
	LastError  string `json:"lastError,omitempty"`
}

// CompleteReport has one verdict, and it is only clean if nothing is broken and
// nothing is unresolved.
type CompleteReport struct {
	Schema     int          `json:"schema"`
	RunID      string       `json:"runId"`
	Verdict    string       `json:"verdict"`
	VerifiedAt time.Time    `json:"verifiedAt"`
	Invariants []Invariant  `json:"invariants"`
	Unresolved []Unresolved `json:"unresolved"`
	Conflicts  []string     `json:"conflictingRefs"`
	// Seats is the digest of the seats as they were booked.
	Seats    string         `json:"seatsDigest"`
	Holds    int            `json:"holds"`
	Orders   int            `json:"orders"`
	Payments *PaymentCounts `json:"payments,omitempty"`
}

func (r CompleteReport) ExitCode() int { return Report{Verdict: r.Verdict}.ExitCode() }

// Kept is what must still be true later: who has which order, who stands where
// in the line, and what the provider did. It is written down before a restart.
type Kept struct {
	Schema  int       `json:"schema"`
	Kind    string    `json:"kind"`
	RunID   string    `json:"runId"`
	TakenAt time.Time `json:"takenAt"`
	Orders  []string  `json:"orders"`  // order seat buyer hold authorization
	Tickets []string  `json:"tickets"` // number buyer
	Effects []string  `json:"effects"` // effect kind authorization
}

const keptKind = "rush.kept"

// Keep writes down what a run has now.
func Keep(ctx context.Context, bookings, payments Beginner, runID string) (k Kept, err error) {
	k = Kept{Schema: 1, Kind: keptKind, RunID: runID, TakenAt: time.Now().UTC()}
	list := func(db Beginner, sql string) (out []string) {
		if err != nil {
			return nil
		}
		err = snapshot(ctx, db, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, sql, runID)
			if err != nil {
				return err
			}
			out, err = pgx.AppendRows([]string{}, rows, pgx.RowTo[string])
			return err
		})
		return out
	}
	var known []string
	known = list(bookings, `SELECT run_id FROM runs WHERE run_id = $1`)
	k.Orders = list(bookings, `SELECT concat_ws(' ', order_id, seat_id, buyer_id, reservation_id, authorization_id) FROM orders WHERE run_id = $1 ORDER BY order_id`)
	k.Tickets = list(bookings, `SELECT concat_ws(' ', ticket, buyer_id) FROM queue_entries WHERE run_id = $1 ORDER BY ticket`)
	k.Effects = list(payments, `SELECT concat_ws(' ', effect_id, kind, authorization_id) FROM settlements WHERE run_id = $1 ORDER BY effect_id`)
	if err == nil && len(known) == 0 {
		err = fmt.Errorf("no such run: %s", runID)
	}
	return k, err
}

func snapshot(ctx context.Context, db Beginner, look func(pgx.Tx) error) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	return look(tx)
}

// change is one step of a seat, in the order in which it was shown or, before
// anybody was shown anything, in which it happened.
type change struct {
	Seat, Kind, From, To, Hold, Alias string
	Version                           int64
}

// legal is the whole state machine of a seat. Whatever is not in it never happens.
var legal = map[string][2]string{
	"seat.held":        {"AVAILABLE", "HELD"},
	"hold.cancelled":   {"HELD", "AVAILABLE"},
	"hold.expired":     {"HELD", "AVAILABLE"},
	"checkout.started": {"HELD", "PAYMENT_PENDING"},
	"seat.confirmed":   {"PAYMENT_PENDING", "CONFIRMED"},
	"payment.declined": {"PAYMENT_PENDING", "AVAILABLE"},
	"payment.expired":  {"PAYMENT_PENDING", "AVAILABLE"},
}

// view is a room full of seats, rebuilt in memory from nothing but changes.
type view struct {
	seats  map[string]change // the last change of each seat, or a zero one
	counts map[string]int
}

func empty(seats []string) view {
	v := view{map[string]change{}, map[string]int{"AVAILABLE": len(seats)}}
	for _, id := range seats {
		v.seats[id] = change{Seat: id, To: "AVAILABLE"}
	}
	return v
}

// apply makes one change and says what is wrong with it.
func (v view) apply(c change) string {
	was, known := v.seats[c.Seat]
	rule, named := legal[c.Kind]
	switch {
	case !known:
		return fmt.Sprintf("%s is not a seat of this run", c.Seat)
	case !named || rule != [2]string{c.From, c.To}:
		return fmt.Sprintf("%s version %d: %s may not go from %s to %s", c.Seat, c.Version, c.Kind, c.From, c.To)
	case c.From != was.To || c.Version != was.Version+1:
		return fmt.Sprintf("%s version %d starts from %s, but the seat was %s at version %d", c.Seat, c.Version, c.From, was.To, was.Version)
	case c.From != "AVAILABLE" && c.Hold != was.Hold:
		return fmt.Sprintf("%s version %d belongs to another hold than the one before", c.Seat, c.Version)
	}
	v.counts[c.From]--
	v.counts[c.To]++
	v.seats[c.Seat] = c
	total := 0
	for state, n := range v.counts {
		if n < 0 {
			return fmt.Sprintf("after %s version %d there are %d seats in state %s", c.Seat, c.Version, n, state)
		}
		total += n
	}
	if total != len(v.seats) {
		return fmt.Sprintf("after %s version %d the counts add up to %d of %d seats", c.Seat, c.Version, total, len(v.seats))
	}
	return ""
}

func (v view) clone() view {
	next := view{make(map[string]change, len(v.seats)), map[string]int{}}
	for k, c := range v.seats {
		next.seats[k] = c
	}
	for k, n := range v.counts {
		next.counts[k] = n
	}
	return next
}

// digest is the same one that seatLines makes in SQL.
func (v view) digest() string {
	var lines []string
	for _, c := range v.seats {
		hold, alias := "-", "-"
		if c.To != "AVAILABLE" {
			hold, alias = c.Hold, c.Alias
		}
		lines = append(lines, fmt.Sprintf("%s %s %d %s %s\n", c.Seat, c.To, c.Version, hold, alias))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	return hex.EncodeToString(sum[:])
}

const changeColumns = `e.seat_id, e.kind, e.from_state, e.to_state, e.reservation_id, coalesce(b.alias, '-'), e.seat_version`

// seekAt rebuilds the room at one place in the log with SQL alone.
const seekAt = `SELECT ` + seatLines + ` FROM (SELECT s.seat_id, coalesce(e.to_state, 'AVAILABLE') AS state, coalesce(e.seat_version, 0) AS version,
		CASE WHEN e.to_state <> 'AVAILABLE' THEN e.reservation_id END AS hold, CASE WHEN e.to_state <> 'AVAILABLE' THEN b.alias END AS alias
	FROM seats s LEFT JOIN LATERAL (SELECT event_id FROM stream_events l WHERE l.run_id = s.run_id AND l.seat_id = s.seat_id AND l.cursor <= $2 ORDER BY cursor DESC LIMIT 1) l ON true
	LEFT JOIN domain_events e ON e.run_id = s.run_id AND e.event_id = l.event_id LEFT JOIN buyers b ON b.run_id = e.run_id AND b.buyer_id = e.buyer_id
	WHERE s.run_id = $1) t`

const (
	seekPlaces = 24  // random places to jump to
	partLength = 100 // changes between two remembered rooms
)

// Options is what the complete check can be given besides the databases.
type Options struct {
	Journal *trace.Audience // the crowd's own account, which knows who never came
	Before  *Kept           // what the run had before a restart
}

// Complete checks one protected run. An error means that it could not look.
func Complete(ctx context.Context, bookings, payments Beginner, runID string, o Options) (CompleteReport, error) {
	out := CompleteReport{Schema: 1, RunID: runID, Verdict: Incomplete, VerifiedAt: time.Now().UTC(), Unresolved: []Unresolved{}, Conflicts: []string{}}
	if o.Journal != nil && o.Journal.RunID != runID || o.Before != nil && o.Before.RunID != runID {
		return out, errors.New("the file belongs to another run")
	}
	if o.Before != nil && (o.Before.Schema != 1 || o.Before.Kind != keptKind) {
		return out, errors.New("that is not what `verify keep` writes")
	}
	var known bool
	if err := snapshot(ctx, bookings, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM runs WHERE run_id = $1)`, runID).Scan(&known)
	}); err != nil {
		return out, err
	}
	if !known {
		return out, fmt.Errorf("no such run: %s", runID)
	}
	run, err := inspect(ctx, bookings, payments, runID, o.Journal)
	if err != nil {
		return out, err
	}
	shown, err := Stream(ctx, bookings, runID)
	if err != nil {
		return out, err
	}
	out.Conflicts, out.Holds, out.Orders, out.Payments, out.Seats = run.ConflictingRef, run.Holds, run.DistinctRefs, run.Payments, shown.Digest

	names := []struct{ id, name string }{{"I1", "Every seat is in one place"}, {"I2", "One owner per seat and buyer"}, {"I3", "Every answer matches a record"}, {"I4", "Every payment has one ending"},
		{"I5", "Every decision fits the clock"}, {"I6", "Nothing is lost by a restart"}, {"I7", "The replay is the sale"}, {"I8", "Everybody is accounted for"}}
	placed := 0
	for _, n := range names {
		inv := Invariant{ID: n.id, Name: n.name}
		for _, c := range run.Checks {
			if belongs(c.ID) == n.id {
				inv.Checks = append(inv.Checks, c)
				placed++
			}
		}
		if n.id == "I7" {
			inv.Checks = append(inv.Checks, shown.Checks...)
		}
		out.Invariants = append(out.Invariants, inv)
	}
	if placed != len(run.Checks) {
		return out, fmt.Errorf("%d of %d checks belong to no invariant, so their result would be lost", len(run.Checks)-placed, len(run.Checks))
	}
	add := func(id string, c Check) {
		i := slices.IndexFunc(out.Invariants, func(v Invariant) bool { return v.ID == id })
		out.Invariants[i].Checks = append(out.Invariants[i].Checks, c)
	}
	if err := snapshot(ctx, bookings, func(tx pgx.Tx) error { return replay(ctx, tx, runID, shown.Digest, add) }); err != nil {
		return out, err
	}
	if o.Before != nil {
		now, err := Keep(ctx, bookings, payments, runID)
		if err != nil {
			return out, err
		}
		gone := append(append(missing(o.Before.Orders, now.Orders), missing(o.Before.Tickets, now.Tickets)...), missing(o.Before.Effects, now.Effects)...)
		add("I6", Check{"KEPT", "What was there before is still there", len(gone) == 0, orElse(atMost5(gone), fmt.Sprintf(
			"written down at %s: %d orders, %d places in the line, %d payment effects, all unchanged", o.Before.TakenAt.Format(time.RFC3339), len(o.Before.Orders), len(o.Before.Tickets), len(o.Before.Effects)))})
	}
	if out.Unresolved, err = unresolved(ctx, bookings, runID); err != nil {
		return out, err
	}

	clean := run.Verdict == OneWinner && len(out.Unresolved) == 0
	for i := range out.Invariants {
		v := &out.Invariants[i]
		v.Status = Holds
		if len(v.Checks) == 0 {
			v.Status, v.Note = NotChecked, "nothing in this run could be checked"
		}
		if slices.ContainsFunc(v.Checks, func(c Check) bool { return !c.OK }) {
			v.Status = Broken
		}
		if v.ID == "I6" && o.Before == nil {
			v.Note = "not compared with an earlier state, because none was given"
		}
		if v.ID == "I8" && o.Journal == nil {
			v.Note = "from the database alone, without the crowd's own account"
		}
		clean = clean && v.Status == Holds
	}
	switch {
	case run.Verdict == Oversold:
		out.Verdict = Oversold
	case clean:
		out.Verdict = OneWinner
	}
	return out, nil
}

// belongs says where a check of a run is reported.
func belongs(check string) string {
	switch check {
	case "LINE": // who may claim, and when
		return "I5"
	case "CLIENTS":
		return "I3"
	case "DRAINED":
		return "I8"
	}
	return check
}

func missing(before, now []string) (gone []string) {
	have := map[string]bool{}
	for _, x := range now {
		have[x] = true
	}
	for _, x := range before {
		if !have[x] {
			gone = append(gone, "gone or changed: "+x)
		}
	}
	return gone
}

func atMost5(problems []string) []string {
	if len(problems) > 5 {
		return append(slices.Clone(problems[:5]), fmt.Sprintf("and %d more", len(problems)-5))
	}
	return problems
}

// replay goes through the sale twice: once as it happened, for I1, and once as
// spectators were shown it, for I7.
func replay(ctx context.Context, tx pgx.Tx, runID, booked string, add func(string, Check)) error {
	read := func(from string) ([]change, error) {
		rows, err := tx.Query(ctx, `SELECT `+changeColumns+from, runID)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c change, err error) {
			return c, r.Scan(&c.Seat, &c.Kind, &c.From, &c.To, &c.Hold, &c.Alias, &c.Version)
		})
	}
	rows, err := tx.Query(ctx, `SELECT seat_id FROM seats WHERE run_id = $1`, runID)
	if err != nil {
		return err
	}
	seats, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	happened, err := read(` FROM domain_events e LEFT JOIN buyers b USING (run_id, buyer_id) WHERE e.run_id = $1 ORDER BY e.occurred_at, e.seat_id, e.seat_version`)
	if err != nil {
		return err
	}
	var wrong []string
	room := empty(seats)
	for _, c := range happened {
		if problem := room.apply(c); problem != "" {
			wrong = append(wrong, problem)
		}
	}
	add("I1", Check{"STEPS", "After every single change the seats add up", len(seats) > 0 && len(wrong) == 0, orElse(atMost5(wrong),
		fmt.Sprintf("%d changes replayed, %d seats after each", len(happened), len(seats)))})

	shown, err := read(` FROM stream_events l JOIN domain_events e USING (run_id, event_id) LEFT JOIN buyers b USING (run_id, buyer_id) WHERE l.run_id = $1 ORDER BY l.cursor`)
	if err != nil {
		return err
	}
	// The places depend on the run alone, so a failure can be looked at again.
	seed := sha256.Sum256([]byte(runID))
	dice := rand.New(rand.NewChaCha8(seed))
	places := map[int]bool{0: true, len(shown): true}
	for len(places) < min(seekPlaces, len(shown)+1) {
		places[dice.IntN(len(shown)+1)] = true
	}
	wrong = nil
	room = empty(seats)
	rooms := []view{room.clone()}               // every partLength changes
	digests := map[int]string{0: room.digest()} // at the chosen places, and at the end
	for i, c := range shown {
		if problem := room.apply(c); problem != "" {
			wrong = append(wrong, problem)
		}
		if places[i+1] {
			digests[i+1] = room.digest()
		}
		if (i+1)%partLength == 0 {
			rooms = append(rooms, room.clone())
		}
	}
	end := digests[len(shown)]
	add("I7", Check{"REPLAY", "Played from the beginning it ends at the booked seats", len(wrong) == 0 && end == booked, orElse(atMost5(wrong),
		fmt.Sprintf("%d changes, booked %.12s, replayed %.12s", len(shown), booked, end))})

	wrong = nil
	for at := range places {
		room := rooms[at/partLength].clone()
		for _, c := range shown[at/partLength*partLength : at] {
			room.apply(c)
		}
		var asked string
		if err := tx.QueryRow(ctx, seekAt, runID, at).Scan(&asked); err != nil {
			return err
		}
		if jumped := room.digest(); jumped != digests[at] || jumped != asked {
			wrong = append(wrong, fmt.Sprintf("at %d: from the beginning %.12s, by jumping %.12s, by asking the database %.12s", at, digests[at], jumped, asked))
		}
	}
	slices.Sort(wrong)
	add("I7", Check{"SEEKS", "Jumping to any place gives the same room", len(wrong) == 0, orElse(atMost5(wrong), fmt.Sprintf("%d places, each reached in three ways", len(places)))})
	return nil
}

// unresolved names every payment that has no ending.
func unresolved(ctx context.Context, bookings Beginner, runID string) (out []Unresolved, err error) {
	err = snapshot(ctx, bookings, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT j.operation_key, c.checkout_id, c.seat_id, c.buyer_id, coalesce(o.order_id, ''),
			CASE WHEN a.status IS NOT NULL THEN 'refused' WHEN j.state = 'EXHAUSTED' THEN 'given_up' ELSE 'open' END, j.attempts, coalesce(j.last_error, '')
			FROM jobs j JOIN checkouts c USING (run_id, checkout_id) LEFT JOIN orders o USING (run_id, checkout_id)
			LEFT JOIN payment_answers a ON a.run_id = j.run_id AND a.operation_key = j.operation_key AND a.status = 'refused'
			WHERE j.run_id = $1 AND (j.state <> 'DONE' OR a.status IS NOT NULL) ORDER BY j.operation_key`, runID)
		if err != nil {
			return err
		}
		out, err = pgx.AppendRows([]Unresolved{}, rows, pgx.RowToStructByPos[Unresolved])
		return err
	})
	return out, err
}

// RunLine is one run among many. There is no average: a run is clean or it is
// listed with what is wrong.
type RunLine struct {
	RunID      string       `json:"runId"`
	Profile    string       `json:"profile"`
	Verdict    string       `json:"verdict"`
	Broken     []string     `json:"broken"`
	Unresolved []Unresolved `json:"unresolved"`
}

type EveryReport struct {
	Schema  int       `json:"schema"`
	Clean   int       `json:"clean"`
	Others  []RunLine `json:"notClean"`
	NotSeen int       `json:"notLookedAt"` // older runs beyond the limit
}

// ExitCode is the worst of all runs, never an average.
func (r EveryReport) ExitCode() int {
	worst := 0
	for _, x := range r.Others {
		switch code := (Report{Verdict: x.Verdict}).ExitCode(); {
		case code == 1:
			return 1
		case code > worst:
			worst = code
		}
	}
	return worst
}

// Every checks the newest runs, each on its own. journals are the accounts of
// crowds, by run: who never came is written down nowhere else.
func Every(ctx context.Context, bookings, payments Beginner, limit int, journals map[string]trace.Audience) (EveryReport, error) {
	out := EveryReport{Schema: 1, Others: []RunLine{}}
	var runs [][2]string
	err := snapshot(ctx, bookings, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT ARRAY[run_id, profile] FROM runs ORDER BY created_at DESC, run_id LIMIT $1`, limit)
		if err != nil {
			return err
		}
		if runs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (x [2]string, err error) {
			var both []string
			if err = r.Scan(&both); err == nil {
				x = [2]string{both[0], both[1]}
			}
			return x, err
		}); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) - $1 FROM runs`, len(runs)).Scan(&out.NotSeen)
	})
	if err != nil {
		return out, err
	}
	for _, x := range runs {
		var o Options
		if j, ok := journals[x[0]]; ok {
			o.Journal = &j
		}
		r, err := Complete(ctx, bookings, payments, x[0], o)
		if err != nil {
			return out, fmt.Errorf("%s: %w", x[0], err)
		}
		if r.Verdict == OneWinner {
			out.Clean++
			continue
		}
		line := RunLine{RunID: x[0], Profile: x[1], Verdict: r.Verdict, Broken: []string{}, Unresolved: r.Unresolved}
		for _, v := range r.Invariants {
			for _, c := range v.Checks {
				if !c.OK {
					line.Broken = append(line.Broken, fmt.Sprintf("%s %s: %s", v.ID, c.Label, c.Detail))
				}
			}
		}
		out.Others = append(out.Others, line)
	}
	return out, nil
}
