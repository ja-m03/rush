package mono

import (
	"testing"
	"time"
)

func TestResolutionSeparatesSubMillisecondEvents(t *testing.T) {
	smallest := time.Hour
	previous := Now()
	for range 200_000 {
		next := Now()
		if next < previous {
			t.Fatalf("clock went backwards: %v then %v", previous, next)
		}
		if step := next - previous; step > 0 && step < smallest {
			smallest = step
		}
		previous = next
	}
	if smallest > 10*time.Microsecond {
		t.Fatalf("smallest observable step is %v, too coarse to order a race", smallest)
	}
	t.Logf("smallest observable step %v", smallest)
}
