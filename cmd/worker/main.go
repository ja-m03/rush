// Command worker carries out payment jobs, receives the provider's callbacks and
// writes the log that spectators read.
//
//	worker                  keep running
//	worker -reconcile RUN   give a run's unresolved payments new attempts
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"rush/db"
	"rush/internal/booking"
	"rush/internal/config"
	"rush/internal/events"
	"rush/internal/id"
	"rush/internal/payment"
	"rush/internal/serve"
	"rush/internal/store"
	"rush/internal/worker"
)

func main() {
	reconcile := flag.String("reconcile", "", "run whose unresolved payments should be tried again")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log, *reconcile); err != nil {
		log.Error("worker stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger, reconcile string) error {
	cfg, err := config.LoadWorker()
	if err != nil {
		return err
	}
	pool, err := store.Open(context.Background(), cfg.DatabaseURL, 16, "rush-worker")
	if err != nil {
		return err
	}
	defer pool.Close()
	bookings := &booking.Service{Pool: pool, Crew: cfg.Crew}
	if reconcile != "" {
		reopened, err := bookings.Reconcile(context.Background(), reconcile)
		if err == nil {
			fmt.Printf("payments to try again: %d\n", reopened)
		}
		return err
	}
	version, err := store.LatestVersion(db.Migrations)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	// The provider stalls for longer than this client waits, on purpose.
	provider := payment.NewClient(cfg.ProviderURL, payment.Patience)
	w := worker.New(bookings, provider, id.New("wrk"), 8, log)
	w.SetLease(cfg.Lease)
	w.RetryCap = cfg.RetryCap
	arm(bookings, w, log)
	server := &worker.Server{Worker: w, Secret: cfg.CallbackSecret, SchemaVersion: version, Instance: cfg.Instance, Log: log}
	handler := server.Handler()
	log.Info("worker started", "worker", w.Name, "crew", cfg.Crew, "pid", os.Getpid(), "leaseMs", w.Lease.Milliseconds())
	working, stop := context.WithCancel(context.Background())
	var busy sync.WaitGroup
	busy.Go(func() { w.Run(working) })
	// Not in the API: spectators may fall behind or stop without the sale
	// noticing, and any worker carries on where another one ended.
	// The spare crew only pays.
	if cfg.Crew == "house" {
		projector := &events.Projector{Pool: pool, Shown: server.Meter.Changed}
		busy.Go(func() { projector.Keep(working, 25*time.Millisecond, log) })
	}
	defer func() { stop(); busy.Wait() }()
	return serve.Run(log, listener, handler, cfg.Instance, cfg.StopFile)
}
