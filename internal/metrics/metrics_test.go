package metrics

import (
	"testing"
	"time"

	"rush/internal/events"
	"rush/internal/pulse"
)

// Whatever comes from outside ends up in a series that was there before.
func TestUnknownValuesDoNotCreateSeries(t *testing.T) {
	api := NewAPI(Sources{Routes: []string{"GET /a/{b}"}, Codes: []string{"REFUSED"},
		Reading: func() *pulse.Reading { return nil }, Spectators: func() events.Stats { return events.Stats{} }})
	count := func() (n int) {
		families, err := api.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range families {
			if len(f.GetName()) > 5 && f.GetName()[:5] == "rush_" {
				n += len(f.GetMetric())
			}
		}
		return n
	}
	before := count()
	for _, odd := range []string{"", "GET /a/7", "buyer-1", "run_0123456789abcdef", "REFUSED ", "\xff"} {
		api.Request(odd, 299, time.Millisecond)
		api.Request(odd, 0, time.Millisecond)
		api.Request(odd, 7777, time.Millisecond)
		api.Command(odd, odd)
		api.Door(odd, odd)
		if after := count(); after != before || before < 50 {
			t.Fatalf("%d series after %q, %d before", after, odd, before)
		}
	}
}
