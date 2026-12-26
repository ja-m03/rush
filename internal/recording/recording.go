// Package recording turns a finished run into files that can be played without
// any service, and checks such files using nothing but themselves.
// contracts/recording.schema.json is the published description.
package recording

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"rush/internal/booking"
	"rush/internal/events"
	"rush/internal/trace"
	"rush/internal/verify"
)

// IndexFile names every other file of a recording, with its size and digest.
const IndexFile = "recording.json"

// Every is how many changes one part of the stream has at most. Each part
// starts with all seats as they were, so a page loads only the part it shows.
const Every = 500

// What a recording is about. The page has one way of showing each.
const (
	Duel  = "duel"
	Line  = "line"
	Crowd = "crowd"
	Drill = "drill"
)

var scenes = map[string]string{"rush.duel": Duel, "rush.waiting-room": Line, "rush.audience": Crowd, "rush.drill": Drill}

type Index struct {
	Schema     int       `json:"schema"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Scene      string    `json:"scene"`
	Source     string    `json:"source"`
	RunID      string    `json:"runId"`
	Event      string    `json:"event"`
	Venue      string    `json:"venue"`
	Revision   string    `json:"revision"`
	RecordedAt time.Time `json:"recordedAt"`
	// Manifest is the frozen input. Its digest was taken before the run.
	Manifest trace.ManifestRef `json:"manifest"`
	// Expected is what this recording is meant to show. A recorded failure is
	// valid only if the separate check found that failure.
	Expected   string    `json:"expected"`
	Verdict    string    `json:"verdict"`
	VerifiedAt time.Time `json:"verifiedAt"`
	Stream     *Stream   `json:"stream,omitempty"`
	Files      []File    `json:"files"`
}

type File struct {
	Path   string `json:"path"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Stream says how the changes are cut into parts and where they end.
type Stream struct {
	StartedAt time.Time     `json:"startedAt"` // elapsedMs counts from here
	ElapsedMs int64         `json:"elapsedMs"`
	Cursor    events.Cursor `json:"cursor"` // of the last change
	Seats     int           `json:"seats"`
	Counts    events.Counts `json:"counts"`
	// Digest is of the seats as the booking tables had them, computed by the
	// separate check in SQL. Playing the parts has to arrive at the same one.
	Digest string  `json:"digest"`
	Chunks []Chunk `json:"chunks"`
}

type Chunk struct {
	Path    string        `json:"path"`
	After   events.Cursor `json:"after"`
	Through events.Cursor `json:"through"`
	FromMs  int64         `json:"fromMs"` // of its first change
	Digest  string        `json:"digest"` // of all seats after its last change
}

// Part is the content of one chunk: every seat before it, then the changes.
type Part struct {
	Schema int             `json:"schema"`
	Kind   string          `json:"kind"`
	RunID  string          `json:"runId"`
	Start  events.Snapshot `json:"start"`
	Events []events.Event  `json:"events"`
}

// Row is everything written down about the seats of one row.
type Row struct {
	Schema   int             `json:"schema"`
	Kind     string          `json:"kind"`
	Source   string          `json:"source"`
	Revision string          `json:"revision"`
	RunID    string          `json:"runId"`
	Row      string          `json:"row"`
	Seats    map[string]Seat `json:"seats"`
}

type Seat struct {
	Changes  []events.Event    `json:"changes"`
	Receipts []booking.Receipt `json:"receipts"`
	Holds    []booking.Hold    `json:"holds"`
	Payments []booking.Payment `json:"payments"`
	Attempts []Attempt         `json:"attempts"`
}

// Attempt leaves out which database session decided a request.
type Attempt struct {
	booking.Attempt
	BackendPID *int32 `json:"backendPid,omitempty"`
}

// Report is the separate check's result, with what it was supposed to be.
type Report struct {
	verify.Report
	Expected    string `json:"expected"`
	CrossChecks any    `json:"crossChecks,omitempty"`
}

var (
	namePattern = regexp.MustCompile(`^[a-z0-9-]{1,40}(/[a-z0-9-]{1,40})?$`)
	orderNumber = regexp.MustCompile(`ord_[a-z0-9]{16}`)
	pathPattern = regexp.MustCompile(`^([a-z0-9-]{1,40}/)?[A-Za-z0-9-]{1,40}\.(json|txt)$`)
)

// legal are the only ways a seat can change.
var legal = map[string][2]string{
	"seat.held": {"AVAILABLE", "HELD"}, "hold.cancelled": {"HELD", "AVAILABLE"}, "hold.expired": {"HELD", "AVAILABLE"},
	"checkout.started": {"HELD", "PAYMENT_PENDING"}, "seat.confirmed": {"PAYMENT_PENDING", "CONFIRMED"},
	"payment.declined": {"PAYMENT_PENDING", "AVAILABLE"}, "payment.expired": {"PAYMENT_PENDING", "AVAILABLE"},
}

// player applies changes to an empty room, in order.
type player struct {
	names   []string
	seats   map[string]events.Seat
	at      events.Cursor
	elapsed int64
	claims  int64
}

func newPlayer(names []string) *player {
	p := &player{names: slices.Sorted(slices.Values(names)), seats: map[string]events.Seat{}}
	for _, n := range p.names {
		p.seats[n] = events.Seat{SeatID: n, State: "AVAILABLE"}
	}
	return p
}

func (p *player) apply(e events.Event) error {
	seat, known := p.seats[e.SeatID]
	move, kind := legal[e.Kind]
	switch {
	case e.Cursor != p.at+1:
		return fmt.Errorf("change %d follows change %d", e.Cursor, p.at)
	case !known:
		return fmt.Errorf("change %d is about %s, which was not on sale", e.Cursor, e.SeatID)
	case !kind || move != [2]string{e.From, e.To}:
		return fmt.Errorf("change %d: %s does not lead from %s to %s", e.Cursor, e.Kind, e.From, e.To)
	case seat.State != e.From || seat.Version+1 != e.Version:
		return fmt.Errorf("change %d takes %s from %s to version %d, but it is %s at version %d", e.Cursor, e.SeatID, e.From, e.Version, seat.State, seat.Version)
	case e.From != "AVAILABLE" && (seat.HoldID != e.HoldID || seat.Buyer != e.Buyer):
		return fmt.Errorf("change %d is about somebody who does not have %s", e.Cursor, e.SeatID)
	case e.ElapsedMs < p.elapsed:
		return fmt.Errorf("time runs backwards at change %d", e.Cursor)
	}
	next := events.Seat{SeatID: e.SeatID, State: e.To, Version: e.Version}
	if e.To != "AVAILABLE" {
		next.HoldID, next.Buyer = e.HoldID, e.Buyer
	}
	if e.From == "AVAILABLE" {
		p.claims++
	}
	p.seats[e.SeatID], p.at, p.elapsed = next, e.Cursor, e.ElapsedMs
	return nil
}

func (p *player) snapshot(runID string, started time.Time) events.Snapshot {
	s := events.Snapshot{Schema: events.Schema, RunID: runID, Cursor: p.at, StartedAt: started, ElapsedMs: p.elapsed, Counts: events.Counts{Claims: p.claims}}
	for _, n := range p.names {
		seat := p.seats[n]
		s.Seats = append(s.Seats, seat)
		switch seat.State {
		case "AVAILABLE":
			s.Counts.Available++
		case "HELD":
			s.Counts.Held++
		case "PAYMENT_PENDING":
			s.Counts.Paying++
		case "CONFIRMED":
			s.Counts.Sold++
		}
	}
	s.Digest = events.Digest(s.Seats)
	return s
}

func digest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

// load reads one JSON file and refuses fields nobody knows about.
func load(dir, path string, into any) error {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
	if err != nil {
		return errors.New(path + " is missing")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("%s is damaged: %w", path, err)
	}
	if dec.More() {
		return fmt.Errorf("%s has something after its end", path)
	}
	return nil
}

// list names all files of a recording except the index, in order.
func list(dir string) (paths []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if rel = filepath.ToSlash(rel); rel != IndexFile {
			paths = append(paths, rel)
		}
		return err
	})
	slices.Sort(paths)
	return paths, err
}

// seal writes the index over the files as they are now.
func seal(dir string, x *Index) error {
	paths, err := list(dir)
	if err != nil {
		return err
	}
	x.Files = nil
	for _, p := range paths {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			return err
		}
		x.Files = append(x.Files, File{p, len(raw), digest(raw)})
	}
	return trace.WriteJSON(filepath.Join(dir, IndexFile), x)
}

// What has no business in a public file: paths and names from the machine it
// was made on, mail addresses, credentials and connection strings.
var (
	secrets = [][]byte{[]byte("/users/"), []byte("/home/"), []byte("postgres://"), []byte("postgresql://"), []byte("redis://"), []byte("sessiontoken"), []byte("password"), []byte("bearer ")}
	drive   = regexp.MustCompile(`[a-z]:\\(\\|users|windows|program)`)
	mail    = regexp.MustCompile(`[a-z0-9._-]+@[a-z0-9-]+\.[a-z]{2,}`)
)

// private finds what must not leave this machine. The patterns are slow, so
// they only get the text around the sign they cannot do without.
func private(raw []byte) []byte {
	low := bytes.ToLower(raw)
	for _, s := range secrets {
		if bytes.Contains(low, s) {
			return s
		}
	}
	around := func(sign string, p *regexp.Regexp) []byte {
		for at := 0; ; {
			i := bytes.Index(low[at:], []byte(sign))
			if i < 0 {
				return nil
			}
			at += i
			if found := p.Find(low[max(0, at-80):min(len(low), at+80)]); found != nil {
				return found
			}
			at++
		}
	}
	if found := around(`:\`, drive); found != nil {
		return found
	}
	return around("@", mail)
}
