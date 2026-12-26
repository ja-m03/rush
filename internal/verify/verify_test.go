package verify

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rush/internal/trace"
)

// oversold is an invented fixture. It never leaves this test.
func oversold() trace.Trace {
	at := time.Unix(0, 0).UTC()
	return trace.Trace{
		Schema: 1, Kind: "rush.duel", Source: trace.Fixture, Strategy: trace.StrategyBaseline, Stage: trace.StageReceipt,
		RunID: "run_fixture", SeatID: "C-07",
		Manifest: trace.ManifestRef{ID: "duel", SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
		Buyers:   []trace.Buyer{{BuyerID: "a"}, {BuyerID: "b"}},
		Steps: []trace.Step{
			{Seq: 1, AtUs: 1, Kind: "read.returned", BuyerID: "a"}, {Seq: 2, AtUs: 2, Kind: "read.returned", BuyerID: "b"},
			{Seq: 3, AtUs: 3, Kind: "seat.final"},
		},
		Replies: []trace.Reply{
			{BuyerID: "a", Status: trace.Confirmed, Ref: "ord_1"}, {BuyerID: "b", Status: trace.Confirmed, Ref: "ord_2"},
		},
		Issued: []trace.Issue{{Ref: "ord_1", BuyerID: "a", SeatID: "C-07", IssuedAt: at}, {Ref: "ord_2", BuyerID: "b", SeatID: "C-07", IssuedAt: at}},
		Final:  trace.FinalRead{SeatState: "CONFIRMED", HolderBuyerID: "b", Ref: "ord_2", OccupiedSeats: 1, Capacity: 1},
	}
}

func oneWinner() trace.Trace {
	t := oversold()
	t.Replies[1] = trace.Reply{BuyerID: "b", Status: trace.Unavailable}
	t.Issued = t.Issued[:1]
	t.Final.HolderBuyerID, t.Final.Ref = "a", "ord_1"
	return t
}

func failing(r Report) (ids []string) {
	for _, c := range r.Checks {
		if !c.OK {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func TestOversellIsDetectedForTheRightReason(t *testing.T) {
	r := Trace(oversold())
	if r.Verdict != Oversold || r.ExitCode() != 1 {
		t.Fatalf("verdict %s, exit %d", r.Verdict, r.ExitCode())
	}
	if got := failing(r); len(got) != 1 || got[0] != "I2" {
		t.Fatalf("only the ownership check should fail, got %v", got)
	}
	if len(r.ConflictingRef) != 2 || r.ConflictingRef[0] != "ord_1" || r.ConflictingRef[1] != "ord_2" {
		t.Fatalf("conflicting receipts not named: %v", r.ConflictingRef)
	}
	if r.SeatCountAlone != "1 of 1 seats occupied, looks fine" {
		t.Fatalf("seat count should miss the duplicate, said %q", r.SeatCountAlone)
	}
}

func TestOneWinnerPasses(t *testing.T) {
	clean := oneWinner()
	clean.Replies = append(clean.Replies, clean.Replies[0]) // a repeated delivery is harmless
	if r := Trace(clean); r.Verdict != OneWinner || r.ExitCode() != 0 {
		t.Fatalf("%s: %v", r.Verdict, r.Checks)
	}
}

// Damaged evidence must never pass, and must not be mistaken for an oversell.
func TestDamagedEvidenceIsIncomplete(t *testing.T) {
	cases := map[string]struct {
		check  string
		damage func(*trace.Trace)
	}{
		"missing reply":         {"I8", func(t *trace.Trace) { t.Replies = t.Replies[:1] }},
		"timeout is not a loss": {"I8", func(t *trace.Trace) { t.Replies[1].Status = trace.Unknown }},
		"contradictory replies": {"I8", func(t *trace.Trace) {
			t.Replies = append(t.Replies, trace.Reply{BuyerID: "a", Status: trace.Unavailable})
		}},
		"unplanned buyer":    {"I8", func(t *trace.Trace) { t.Replies[1].BuyerID = "c" }},
		"fabricated owner":   {"I3", func(t *trace.Trace) { t.Issued[0].BuyerID = "b" }},
		"missing ledger row": {"I3", func(t *trace.Trace) { t.Issued = nil }},
		"undisclosed ledger row": {"I3", func(t *trace.Trace) {
			t.Issued = append(t.Issued, trace.Issue{Ref: "ord_9", BuyerID: "b", SeatID: "C-07"})
		}},
		"receipt for other seat":  {"I3", func(t *trace.Trace) { t.Issued[0].SeatID = "C-08" }},
		"truncated steps":         {"I7", func(t *trace.Trace) { t.Steps = t.Steps[:2] }},
		"gap in steps":            {"I7", func(t *trace.Trace) { t.Steps = append(t.Steps[:1:1], t.Steps[2]) }},
		"hold passed off as sale": {"SHAPE", func(t *trace.Trace) { t.Stage = "hold" }},
		"unknown schema":          {"SHAPE", func(t *trace.Trace) { t.Schema = 2 }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			tr := oneWinner()
			c.damage(&tr)
			r := Trace(tr)
			if r.Verdict != Incomplete || r.ExitCode() != 2 {
				t.Fatalf("verdict %s, exit %d", r.Verdict, r.ExitCode())
			}
			found := false
			for _, id := range failing(r) {
				found = found || id == c.check
			}
			if !found {
				t.Fatalf("expected check %s to fail, got %v", c.check, failing(r))
			}
		})
	}
}

// A second opinion that calls the code it judges is not a second opinion.
func TestVerifierImportsNeitherBookingPath(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no source files found", err)
	}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path := strings.Trim(spec.Path.Value, `"`)
			if strings.HasPrefix(path, "rush/") && path != "rush/internal/trace" {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
}
