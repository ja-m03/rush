//go:build crashtest

package main

import (
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"rush/internal/booking"
	"rush/internal/worker"
)

// arm makes this worker stand still at one boundary, for named operations, so
// that a test can kill the process there. It never exits or fails by itself:
// the kill has to come from outside, as a real one would.
//
// Only `go build -tags crashtest` contains this file.
func arm(b *booking.Service, w *worker.Worker, log *slog.Logger) {
	// Written as boundary@operation, separated by commas.
	stops, resume := strings.Split(os.Getenv("RUSH_PAUSE"), ","), os.Getenv("RUSH_RESUME_FILE")
	if resume != "" {
		// This one is meant to wake up after its lease is gone. Its own time
		// limit would stop it too, which would hide whether the lease does.
		w.Attempt = time.Minute
		// With one slot, standing still stops the whole worker, as a frozen
		// process would. With more it could take its own job back.
		w.Parallel = 1
	}
	var once sync.Map
	b.Reached = func(here booking.Boundary, operation string) {
		stop := string(here) + "@" + operation
		if !slices.Contains(stops, stop) {
			return
		}
		if _, before := once.LoadOrStore(stop, true); before {
			return
		}
		log.Warn("standing still for a test", "boundary", here, "operation", operation)
		for {
			if _, err := os.Stat(resume); resume != "" && err == nil {
				log.Warn("moving again", "boundary", here, "operation", operation)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
