//go:build !windows

// Package mono is a monotonic clock fine enough to order events inside a race
// that lasts well under a millisecond.
package mono

import "time"

var origin = time.Now()

// Now returns a reading that is only meaningful relative to another.
func Now() time.Duration { return time.Since(origin) }
