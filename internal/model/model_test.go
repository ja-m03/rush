package model

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// twin is the model behind the System interface. With a flaw it is the broken
// service that the search has to see through. It is a fixture: nothing it does is
// ever recorded as a result of RUSH.
type twin struct {
	sync.Mutex
	m *Machine
}

func (w *twin) Do(c Call, now time.Duration) (Got, error) {
	w.Lock()
	defer w.Unlock()
	w.m.now = now
	if c.HoldID != "" { // holds go by name, the numbers are the other side's
		fmt.Sscanf(c.HoldID, "hold-%d", &c.Hold)
	}
	switch c.Op {
	case OpEffect:
		return Got{}, nil
	case OpTake:
		var due []jobID
		for id, j := range w.m.jobs {
			if w.m.due(j) {
				due = append(due, id)
			}
		}
		if len(due) == 0 {
			return Got{Answer: w.m.Do(c)}, nil
		}
		slices.SortFunc(due, func(a, b jobID) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		c.Job = &due[0]
		a := w.m.Do(c)
		return Got{Answer: Answer{Token: a.Token}, Operation: fmt.Sprintf("chk-%d:%s", due[0].hold, due[0].kind)}, nil
	}
	a := w.m.Do(c)
	g := Got{Answer: a}
	if a.Status != 0 && a.Hold >= 0 {
		g.HoldID = fmt.Sprintf("hold-%d", a.Hold)
		if a.Status == 202 {
			g.CheckoutID = fmt.Sprintf("chk-%d", a.Hold)
		}
	}
	return g, nil
}

func (w *twin) TakesTurns() {}

func (w *twin) Seats() ([]GotSeat, error) {
	w.Lock()
	defer w.Unlock()
	var out []GotSeat
	for _, s := range w.m.Seats() {
		g := GotSeat{State: s.State, Version: s.Version}
		if s.Hold >= 0 {
			g.HoldID = fmt.Sprintf("hold-%d", s.Hold)
		}
		out = append(out, g)
	}
	return out, nil
}

func against(c Case, flaw string) *Difference {
	m := NewMachine(c)
	m.flaw = flaw
	_, d, err := Run(c, &twin{m: m})
	if err != nil {
		panic(err)
	}
	return d
}

func written(c Case) string {
	raw, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestModelAgreesWithItself(t *testing.T) {
	for seed := range uint64(3000) {
		if d := against(Generate(seed), ""); d != nil {
			t.Fatalf("seed %d: %v", seed, d)
		}
	}
}

func TestSameSeedSameSteps(t *testing.T) {
	for seed := range uint64(50) {
		if written(Generate(seed)) != written(Generate(seed)) {
			t.Fatalf("seed %d gives two sequences", seed)
		}
	}
}

// A service that is broken on purpose, once per rule. The search has to find
// each, make it small, and arrive at the very file the booking tests replay.
// RUSH_UPDATE=1 writes the files after the generator has changed.
func TestBrokenServiceIsFoundAndMadeSmall(t *testing.T) {
	stored, err := Corpus()
	if err != nil {
		t.Fatal(err)
	}
	for _, flaw := range Flaws {
		t.Run(flaw, func(t *testing.T) {
			seed := uint64(1)
			for against(Generate(seed), flaw) == nil {
				if seed++; seed > 5000 {
					t.Fatal("never found")
				}
			}
			found := Generate(seed)
			small, tries := Shrink(found, 5000, func(c Case) bool { return against(c, flaw) != nil })
			d := against(small, flaw)
			if d == nil || len(small.Steps) >= len(found.Steps) || len(small.Steps) > 8 {
				t.Fatalf("%d steps became %d: %v", len(found.Steps), len(small.Steps), d)
			}
			for i := range small.Steps { // nothing in it is superfluous
				less := small
				less.Steps = slices.Delete(slices.Clone(small.Steps), i, i+1)
				if against(less, flaw) != nil {
					t.Fatalf("step %d is not needed: %+v", i+1, small.Steps)
				}
			}
			if d := against(small, ""); d != nil {
				t.Fatalf("the rule book itself fails: %v", d)
			}
			small.Name = flaw
			small.Found = &Found{By: "a copy of the model that is broken on purpose, not RUSH", Steps: len(found.Steps), Tries: tries, Difference: d.Error()}
			t.Logf("seed %d, %d steps down to %d in %d tries: %v", seed, len(found.Steps), len(small.Steps), tries, d)
			if os.Getenv("RUSH_UPDATE") == "1" {
				if _, err := Keep(corpusDir, strings.ReplaceAll(flaw, " ", "-"), small); err != nil {
					t.Fatal(err)
				}
				return
			}
			i := slices.IndexFunc(stored, func(c Case) bool { return c.Name == flaw })
			if i < 0 || written(stored[i]) != written(small) {
				t.Fatalf("the stored sequence is not what the search finds now")
			}
		})
	}
}
