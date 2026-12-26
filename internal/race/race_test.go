package race

import (
	"testing"
	"time"
)

func TestAlignRecoversAKnownOffset(t *testing.T) {
	const offset = 1_700_000_000_000_000
	mk := func(sent, decided, received int64) *buyer {
		return &buyer{decide: time.UnixMicro(offset + decided), sent: sent, told: received}
	}
	got, bound, err := align([]*buyer{mk(100, 400, 900), mk(120, 700, 780)})
	if err != nil {
		t.Fatal(err)
	}
	if diff := got - offset; diff > bound || diff < -bound {
		t.Fatalf("offset is off by %d us, claimed at most %d", diff, bound)
	}
	if _, _, err := align(nil); err == nil {
		t.Fatal("aligned without any decision")
	}
}
