//go:build !crashtest

package main

import (
	"log/slog"

	"rush/internal/booking"
	"rush/internal/worker"
)

// arm does nothing. The worker people run cannot be told to stop halfway: the
// code that would do it is not in the program.
func arm(*booking.Service, *worker.Worker, *slog.Logger) {}
