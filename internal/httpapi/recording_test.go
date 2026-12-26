package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"rush/internal/recording"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/trace"
	"rush/internal/verify"
)

func edit(t *testing.T, dir, file string, change func(v map[string]any)) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(file))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v, dec := map[string]any{}, json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	change(v)
	if raw, err = json.Marshal(v); err == nil {
		err = os.WriteFile(path, raw, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// reseal is what somebody would do who wants a change not to be noticed.
func reseal(t *testing.T, dir string) {
	t.Helper()
	edit(t, dir, recording.IndexFile, func(v map[string]any) {
		files := []any{}
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			rel, _ := filepath.Rel(dir, p)
			if err != nil || d.IsDir() || rel == recording.IndexFile {
				return err
			}
			raw, err := os.ReadFile(p)
			sum := sha256.Sum256(raw)
			files = append(files, map[string]any{"path": filepath.ToSlash(rel), "bytes": len(raw), "sha256": hex.EncodeToString(sum[:])})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		v["files"] = files
	})
}

// F20: a recording has to be checkable by somebody who has only the files. A
// real sale is exported, then damaged in one place at a time, once as an
// accident would do it and once with new digests over the damage.
func TestF20RecordingIsCheckedWithoutADatabase(t *testing.T) {
	s, till := theater(t)
	defer s.keepProjecting()()
	j := s.crowd(t, till, load(t, "soak"), nil)
	s.allShown(t, j.RunID)
	t.Parallel() // the crowd had the machine to itself, what follows only reads
	ctx, home := context.Background(), t.TempDir()
	open := func(d testdb.DB) recording.Source {
		pool, err := store.Open(ctx, d.URL(store.RoleVerify), 2, "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return recording.Source{Bookings: pool}
	}
	from := open(s.DB)
	from.Payments = open(s.payments).Bookings
	journal := filepath.Join(home, "journal.json")
	if err := trace.WriteJSON(journal, j); err != nil {
		t.Fatal(err)
	}
	o := recording.Options{RunID: j.RunID, Name: "test", Dir: filepath.Join(home, "made"), Expected: verify.OneWinner, Journal: journal, Every: 20}
	x, err := recording.Export(ctx, from, o)
	if err != nil {
		t.Fatal(err)
	}
	if r := recording.Check(o.Dir); r.Verdict != recording.Valid || r.ExitCode() != 0 || len(r.Checks) < 8 {
		t.Fatalf("%+v", r)
	}
	if booked := s.shown(t, j.RunID); x.Stream.Digest != booked.Digest || int64(x.Stream.Cursor) != booked.Cursor || len(x.Stream.Chunks) < 3 || x.Stream.Counts.Sold != j.Totals.Outcomes[trace.Booked] {
		t.Errorf("%+v, booked was %+v", x.Stream, booked)
	}

	// The same run gives the same files, whoever exports it and when.
	again := o
	again.Dir = filepath.Join(home, "again")
	if _, err := recording.Export(ctx, from, again); err != nil {
		t.Fatal(err)
	}
	for _, c := range x.Stream.Chunks {
		a, _ := os.ReadFile(filepath.Join(o.Dir, c.Path))
		b, _ := os.ReadFile(filepath.Join(again.Dir, c.Path))
		if len(a) == 0 || !bytes.Equal(a, b) {
			t.Errorf("%s is different the second time", c.Path)
		}
	}

	refuse := func(name, why string, change func(o *recording.Options)) {
		t.Helper()
		bad := o
		bad.Dir = filepath.Join(home, "refused")
		change(&bad)
		if _, err := recording.Export(ctx, from, bad); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(home, "refused")); err == nil {
			t.Errorf("%s: something was written", name)
		}
	}
	refuse("over an older one", "never changed", func(b *recording.Options) { b.Dir = o.Dir })
	refuse("over something else", "something else", func(b *recording.Options) { b.Dir, b.Replace = home, true })
	refuse("a verdict it does not have", "ONE_WINNER and not OVERSOLD", func(b *recording.Options) { b.Expected = verify.Oversold })
	refuse("no account of the buyers", "nobody wrote down", func(b *recording.Options) { b.Journal = "" })
	refuse("a name that leads elsewhere", "no name", func(b *recording.Options) { b.Name = "../x" })
	refuse("another order in the account", "What each buyer saw", func(b *recording.Options) {
		lie := j
		lie.Actors = slices.Clone(j.Actors)
		i := slices.IndexFunc(lie.Actors, func(a trace.Actor) bool { return a.OrderID != "" })
		lie.Actors[i].OrderID = "ord_zzzzzzzzzzzzzzzz"
		b.Journal = filepath.Join(home, "lie.json")
		if err := trace.WriteJSON(b.Journal, lie); err != nil {
			t.Fatal(err)
		}
	})
	run, buyers, m := s.openSale(t)
	s.hold(t, run, buyers[0].Token, "still-open", m.Seats[0])
	s.allShown(t, run)
	refuse("a run that is still going on", "1 seats are held", func(b *recording.Options) {
		b.RunID, b.Expected, b.Journal = run, verify.Incomplete, filepath.Join(home, "open.json")
		if err := trace.WriteJSON(b.Journal, trace.Room{Schema: 1, Kind: "rush.waiting-room", Source: trace.Measured, RunID: run}); err != nil {
			t.Fatal(err)
		}
	})
	refuse("the account of another run", "that is the account of", func(b *recording.Options) { b.RunID = run })

	last := x.Stream.Chunks[len(x.Stream.Chunks)-1].Path
	each := func(v map[string]any, do func(seat map[string]any) bool) {
		t.Helper()
		seats := v["seats"].(map[string]any)
		for _, id := range slices.Sorted(func(yield func(string) bool) {
			for k := range seats {
				if !yield(k) {
					return
				}
			}
		}) {
			if do(seats[id].(map[string]any)) {
				return
			}
		}
		t.Error("there was nothing to damage")
	}
	row := x.Files[slices.IndexFunc(x.Files, func(f recording.File) bool { return strings.HasPrefix(f.Path, "seats/") })].Path
	for name, damage := range map[string]struct {
		check string // that notices it even with new digests
		do    func(dir string)
	}{
		"the last change cut off": {"CHANGES", func(dir string) {
			edit(t, dir, last, func(v map[string]any) { e := v["events"].([]any); v["events"] = e[:len(e)-1] })
		}},
		"a change missing in the middle": {"CHANGES", func(dir string) {
			edit(t, dir, "stream/001.json", func(v map[string]any) { v["events"] = slices.Delete(v["events"].([]any), 4, 5) })
		}},
		"a part from another run": {"CHANGES", func(dir string) {
			edit(t, dir, "stream/001.json", func(v map[string]any) { v["runId"] = run })
		}},
		"a part left out": {"CHANGES", func(dir string) {
			os.Remove(filepath.Join(dir, last))
			edit(t, dir, recording.IndexFile, func(v map[string]any) {
				st := v["stream"].(map[string]any)
				c := st["chunks"].([]any)
				st["chunks"] = c[:len(c)-1]
			})
		}},
		"other seats at the start of a part": {"ENDING", func(dir string) {
			edit(t, dir, last, func(v map[string]any) {
				v["start"].(map[string]any)["seats"].([]any)[0].(map[string]any)["buyer"] = "999"
			})
		}},
		"another ending promised": {"ENDING", func(dir string) {
			edit(t, dir, recording.IndexFile, func(v map[string]any) { v["stream"].(map[string]any)["digest"] = strings.Repeat("0", 64) })
		}},
		"another order in a buyer's account": {"ACCOUNT", func(dir string) { // and not one byte longer
			p := filepath.Join(dir, "trace.json")
			raw, _ := os.ReadFile(p)
			at := bytes.Index(raw, []byte(`"ord_`))
			copy(raw[at+5:], strings.Repeat("z", 16))
			if err := os.WriteFile(p, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"another order on a receipt": {"EVIDENCE", func(dir string) {
			edit(t, dir, row, func(v map[string]any) {
				each(v, func(seat map[string]any) bool {
					r := seat["receipts"].([]any)
					if len(r) > 0 {
						r[0].(map[string]any)["orderId"] = "ord_zzzzzzzzzzzzzzzz"
					}
					return len(r) > 0
				})
			})
		}},
		"a payment that vanished": {"EVIDENCE", func(dir string) {
			edit(t, dir, row, func(v map[string]any) {
				each(v, func(seat map[string]any) bool {
					n := len(seat["payments"].([]any))
					seat["payments"] = []any{}
					return n > 1
				})
			})
		}},
		"a verdict turned around": {"VERDICT", func(dir string) {
			edit(t, dir, "report.json", func(v map[string]any) { v["verdict"] = verify.Oversold })
		}},
		"a failed rule hidden behind a good verdict": {"VERDICT", func(dir string) {
			edit(t, dir, "report.json", func(v map[string]any) { v["checks"].([]any)[0].(map[string]any)["ok"] = false })
		}},
		"a report about another run": {"RUN", func(dir string) {
			edit(t, dir, "report.json", func(v map[string]any) { v["runId"] = run })
		}},
		"a path of this machine": {"CLEAN", func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "explanation.txt"), []byte(`"C:\\Users\\somebody"`), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"an order that nobody received": {"ORDERS", func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "explanation.txt"), []byte("Mara got ord_zzzzzzzzzzzzzzzz"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"a file cut in half": {"READABLE", func(dir string) {
			p := filepath.Join(dir, "report.json")
			raw, _ := os.ReadFile(p)
			if err := os.WriteFile(p, raw[:len(raw)/2], 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		for _, hidden := range []bool{false, true} {
			dir := filepath.Join(t.TempDir(), "copy")
			if err := os.CopyFS(dir, os.DirFS(o.Dir)); err != nil {
				t.Fatal(err)
			}
			damage.do(dir)
			want := damage.check
			if hidden {
				reseal(t, dir)
			} else if name != "another ending promised" { // that one is in the index itself
				want = "FILES"
			}
			r := recording.Check(dir)
			found := slices.ContainsFunc(r.Checks, func(c verify.Check) bool { return !c.OK && c.ID == want })
			if r.Verdict != recording.Damaged || r.ExitCode() != 2 || !found {
				t.Errorf("%s, new digests %t: %s %+v", name, hidden, r.Verdict, r.Checks)
			}
		}
	}
	extra := filepath.Join(again.Dir, "extra.json")
	if err := os.WriteFile(extra, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := recording.Check(again.Dir); r.Verdict != recording.Damaged {
		t.Error("a file that nobody listed was not noticed")
	}
}
