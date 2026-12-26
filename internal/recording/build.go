package recording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"rush/internal/booking"
	"rush/internal/events"
	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Source is where a run is exported from. Both are read only.
type Source struct{ Bookings, Payments *pgxpool.Pool }

type Options struct {
	RunID    string
	Name     string
	Dir      string // must not exist unless Replace is set
	Expected string // the verdict this recording is meant to show
	Journal  string // the clients' own account of a crowd, a file
	Replace  bool
	Every    int // changes in each part, normally Every
}

// Export writes a run as a recording. It asks the separate checks first, and
// refuses a run that is still going on, that did not end as expected, or whose
// files do not pass their own check afterwards.
func Export(ctx context.Context, from Source, o Options) (Index, error) {
	x := Index{Schema: 1, Kind: "rush.recording", Name: o.Name, Source: trace.Measured, RunID: o.RunID, Expected: o.Expected}
	if !namePattern.MatchString(o.Name) {
		return x, fmt.Errorf("%q is no name for a recording", o.Name)
	}
	if _, err := os.Stat(o.Dir); err == nil && !o.Replace {
		return x, fmt.Errorf("%s exists already, and a recording is never changed", o.Dir)
	}
	if left, err := list(o.Dir); err == nil && len(left) > 0 && !slices.Contains(left, "trace.json") {
		return x, fmt.Errorf("%s holds something else than a recording", o.Dir)
	}
	account, report, err := from.judge(ctx, o)
	if err != nil {
		return x, err
	}
	if report.Verdict != o.Expected {
		return x, fmt.Errorf("the separate check says %s and not %s: %s", report.Verdict, o.Expected, failing(report.Checks))
	}
	shown, err := verify.Stream(ctx, from.Bookings, o.RunID)
	if err != nil {
		return x, err
	}
	if shown.Verdict != verify.Matches {
		return x, fmt.Errorf("the log is not what was booked: %s", failing(shown.Checks))
	}
	run, err := (&booking.Service{Pool: from.Bookings}).Run(ctx, o.RunID)
	if err != nil {
		return x, err
	}
	if run.Held+run.PaymentPending > 0 {
		return x, fmt.Errorf("%d seats are held and %d payments under way, wait until they have ended", run.Held, run.PaymentPending)
	}
	x.Scene, x.Event, x.Venue, x.Revision, x.RecordedAt, x.Manifest = account.scene, account.Event, account.Venue, account.Revision, account.RecordedAt.UTC(), account.Manifest
	x.Verdict, x.VerifiedAt = report.Verdict, report.VerifiedAt.UTC()

	// Written beside its place and moved there when it is complete.
	draft := o.Dir + ".draft"
	if err := os.RemoveAll(draft); err != nil {
		return x, err
	}
	defer os.RemoveAll(draft)
	if err := write(draft, "trace.json", json.RawMessage(account.raw)); err != nil {
		return x, err
	}
	if err := trace.WriteJSON(filepath.Join(draft, "report.json"), Report{Report: report, Expected: o.Expected}); err != nil {
		return x, err
	}
	if err := os.WriteFile(filepath.Join(draft, "explanation.txt"), []byte(account.text+"\n"+explain(report)), 0o644); err != nil {
		return x, err
	}
	if o.Every == 0 {
		o.Every = Every
	}
	if x.Stream, err = from.stream(ctx, draft, x, run.CreatedAt.UTC(), shown, o.Every); err != nil {
		return x, err
	}
	err = finish(draft, o.Dir, &x)
	return x, err
}

// Seal makes a recording out of a trace and a report that lie in dir already.
// Runs of the separate experiment without protection have nothing else.
func Seal(dir, name string) (Index, error) {
	x := Index{Schema: 1, Kind: "rush.recording", Name: name}
	if !namePattern.MatchString(name) {
		return x, fmt.Errorf("%q is no name for a recording", name)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "trace.json"))
	if err != nil {
		return x, err
	}
	account, err := parseAccount(raw)
	if err != nil {
		return x, err
	}
	var report Report
	if err := load(dir, "report.json", &report); err != nil {
		return x, err
	}
	x.Scene, x.Source, x.RunID, x.Event, x.Venue, x.Revision, x.RecordedAt, x.Manifest = account.scene, account.Source, account.RunID, account.Event, account.Venue, account.Revision, account.RecordedAt.UTC(), account.Manifest
	x.Expected, x.Verdict, x.VerifiedAt = report.Expected, report.Verdict, report.VerifiedAt.UTC()
	if err := os.Remove(filepath.Join(dir, IndexFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return x, err
	}
	err = finish(dir, dir, &x)
	return x, err
}

// finish seals the files and lets the check have the last word.
func finish(draft, dir string, x *Index) error {
	if err := seal(draft, x); err != nil {
		return err
	}
	if r := Check(draft); r.Verdict != Valid {
		os.Remove(filepath.Join(draft, IndexFile))
		return fmt.Errorf("the recording does not pass its own check: %s", failing(r.Checks))
	}
	if draft == dir {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(draft, dir)
}

// account is what every kind of trace says about itself.
type account struct {
	Schema     int               `json:"schema"`
	Kind       string            `json:"kind"`
	Source     string            `json:"source"`
	RunID      string            `json:"runId"`
	Event      string            `json:"event"`
	Venue      string            `json:"venue"`
	RecordedAt time.Time         `json:"recordedAt"`
	Revision   string            `json:"revision"`
	Manifest   trace.ManifestRef `json:"manifest"`

	scene, text string
	raw         []byte
}

func parseAccount(raw []byte) (a account, err error) {
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("trace.json is damaged: %w", err)
	}
	if a.scene = scenes[a.Kind]; a.scene == "" || a.Schema != 1 {
		return a, fmt.Errorf("trace.json is of an unknown kind %q", a.Kind)
	}
	a.raw = raw
	return a, nil
}

// judge finds the clients' account of a run and has it checked against both databases.
func (s Source) judge(ctx context.Context, o Options) (a account, r verify.Report, err error) {
	var raw []byte
	if o.Journal != "" {
		raw, err = os.ReadFile(o.Journal)
	} else {
		err = s.Bookings.QueryRow(ctx, `SELECT trace FROM run_reports WHERE run_id = $1`, o.RunID).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			err = errors.New("nobody wrote down what the clients of this run saw. If it was a crowd, name its journal")
		}
	}
	if err != nil {
		return a, r, err
	}
	if a, err = parseAccount(raw); err != nil {
		return a, r, err
	}
	if a.RunID != o.RunID {
		return a, r, fmt.Errorf("that is the account of %s", a.RunID)
	}
	switch a.scene {
	case Crowd:
		var j trace.Audience
		if err = json.Unmarshal(raw, &j); err == nil {
			a.text = j.Explain()
			r, err = verify.Audience(ctx, s.Bookings, s.Payments, j)
		}
	case Duel:
		var t trace.Trace
		if err = json.Unmarshal(raw, &t); err == nil {
			a.text = t.Explain()
			r, err = verify.Protected(ctx, s.Bookings, s.Payments, t)
		}
	default:
		if a.scene == Drill {
			var d trace.Drill
			if err = json.Unmarshal(raw, &d); err != nil {
				return a, r, err
			}
			a.text = d.Explain()
		}
		r, err = verify.Run(ctx, s.Bookings, s.Payments, o.RunID)
	}
	return a, r, err
}

func failing(checks []verify.Check) string {
	var all []string
	for _, c := range checks {
		if !c.OK {
			all = append(all, fmt.Sprintf("%s (%s)", c.Label, c.Detail))
		}
	}
	if all == nil {
		return "no single check failed"
	}
	return strings.Join(all, "; ")
}

func explain(r verify.Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Checked separately: %s\n", r.Verdict)
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "  %-6s %s: %s\n", map[bool]string{true: "ok", false: "FAILED"}[c.OK], c.Label, c.Detail)
	}
	return b.String()
}

func write(dir, path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, append(raw, '\n'), 0o644)
}

// stream writes the changes in parts, and what is known about each seat by row.
func (s Source) stream(ctx context.Context, dir string, x Index, started time.Time, shown verify.StreamReport, every int) (*Stream, error) {
	rows, err := s.Bookings.Query(ctx, `SELECT l.cursor, e.event_id, e.kind, e.seat_id, b.alias, e.from_state, e.to_state, e.seat_version, e.reservation_id,
			coalesce(e.command_id, e.operation_key, ''), l.elapsed_ms, e.occurred_at, l.visible_at
		FROM stream_events l JOIN domain_events e USING (run_id, event_id) JOIN buyers b ON b.run_id = e.run_id AND b.buyer_id = e.buyer_id
		WHERE l.run_id = $1 ORDER BY l.cursor`, x.RunID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (e events.Event, err error) {
		var at int64
		err = row.Scan(&at, &e.EventID, &e.Kind, &e.SeatID, &e.Buyer, &e.From, &e.To, &e.Version, &e.HoldID, &e.CauseID, &e.ElapsedMs, &e.DecidedAt, &e.VisibleAt)
		e.Cursor, e.DecidedAt, e.VisibleAt = events.Cursor(at), e.DecidedAt.UTC(), e.VisibleAt.UTC()
		return e, err
	})
	if err != nil {
		return nil, err
	}
	rows, err = s.Bookings.Query(ctx, `SELECT seat_id FROM seats WHERE run_id = $1 ORDER BY seat_id COLLATE "C"`, x.RunID)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}

	out := &Stream{StartedAt: started, Seats: len(names), Digest: shown.Digest}
	room := newPlayer(names)
	for first := 0; first == 0 || first < len(all); first += every {
		part := Part{Schema: 1, Kind: "rush.chunk", RunID: x.RunID, Start: room.snapshot(x.RunID, started), Events: all[first:min(first+every, len(all))]}
		c := Chunk{Path: fmt.Sprintf("stream/%03d.json", len(out.Chunks)), After: room.at}
		if len(part.Events) > 0 {
			c.FromMs = part.Events[0].ElapsedMs
		}
		for _, e := range part.Events {
			if err := room.apply(e); err != nil {
				return nil, err
			}
		}
		end := room.snapshot(x.RunID, started)
		c.Through, c.Digest = end.Cursor, end.Digest
		out.Cursor, out.ElapsedMs, out.Counts = end.Cursor, end.ElapsedMs, end.Counts
		out.Chunks = append(out.Chunks, c)
		if err := write(dir, c.Path, part); err != nil {
			return nil, err
		}
	}

	changes := map[string][]events.Event{}
	for _, e := range all {
		changes[e.SeatID] = append(changes[e.SeatID], e)
	}
	byRow := map[string]map[string]Seat{}
	bookings := &booking.Service{Pool: s.Bookings}
	for _, name := range names {
		h, err := bookings.History(ctx, x.RunID, name)
		if err != nil {
			return nil, err
		}
		if h.Truncated {
			return nil, fmt.Errorf("%s has a longer history than one answer holds", name)
		}
		seat := Seat{Changes: changes[name], Receipts: h.Receipts, Holds: h.Holds, Payments: h.Payments, Attempts: []Attempt{}}
		if seat.Changes == nil {
			seat.Changes = []events.Event{}
		}
		for _, a := range h.Attempts {
			seat.Attempts = append(seat.Attempts, Attempt{Attempt: a})
		}
		utc(&seat)
		row := name[:1]
		if byRow[row] == nil {
			byRow[row] = map[string]Seat{}
		}
		byRow[row][name] = seat
	}
	for row, seats := range byRow {
		if err := write(dir, "seats/"+row+".json", Row{Schema: 1, Kind: "rush.seats", Source: x.Source, Revision: x.Revision, RunID: x.RunID, Row: row, Seats: seats}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// utc keeps the time zone of the machine out of the files.
func utc(s *Seat) {
	fix := func(t *time.Time) {
		if t != nil {
			*t = t.UTC()
		}
	}
	for i := range s.Receipts {
		fix(&s.Receipts[i].IssuedAt)
	}
	for i := range s.Holds {
		h := &s.Holds[i]
		fix(&h.CreatedAt)
		fix(&h.ExpiresAt)
		fix(h.PaymentDeadline)
		fix(h.ClosedAt)
	}
	for i := range s.Payments {
		fix(s.Payments[i].AnsweredAt)
	}
	for i := range s.Attempts {
		a := &s.Attempts[i]
		fix(&a.ArrivedAt)
		fix(&a.DecidedAt)
		fix(a.RepeatedAt)
	}
}
