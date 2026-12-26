package worker

import (
	"testing"
	"time"

	"rush/internal/contracttest"
)

func TestContractMatchesRoutes(t *testing.T) {
	contracttest.Matches(t, "../../contracts/worker.openapi.yaml", (&Server{}).Routes())
}

func TestBackoffGrowsStaysCappedAndVaries(t *testing.T) {
	seen := map[time.Duration]bool{}
	for attempt := 1; attempt <= 40; attempt++ {
		full := min(backoffBase<<min(attempt-1, 10), DefaultRetryCap)
		for range 50 {
			got := Backoff(attempt, DefaultRetryCap)
			if got < full/2 || got > full {
				t.Fatalf("attempt %d waits %v, want %v to %v", attempt, got, full/2, full)
			}
			seen[got] = true
		}
	}
	if len(seen) < 100 {
		t.Errorf("only %d different waits", len(seen))
	}
	if d := Backoff(40, time.Second); d > time.Second {
		t.Errorf("waits %v with a cap of one second", d)
	}
	for _, lease := range []time.Duration{DefaultLease, 3 * time.Second} {
		w := New(nil, nil, "", 1, nil)
		w.SetLease(lease)
		if w.Lease != lease || w.Attempt >= lease || w.Attempt <= 0 {
			t.Errorf("a lease of %v must outlast one attempt of %v", w.Lease, w.Attempt)
		}
	}
}
