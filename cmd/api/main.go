// Command api serves the protected booking service on loopback.
package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"rush/db"
	"rush/internal/admission"
	"rush/internal/booking"
	"rush/internal/config"
	"rush/internal/events"
	"rush/internal/httpapi"
	"rush/internal/pulse"
	"rush/internal/serve"
	"rush/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("api stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.LoadAPI()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := store.Open(ctx, cfg.DatabaseURL, cfg.MaxConns, "rush-api")
	if err != nil {
		return err
	}
	defer pool.Close()
	version, err := store.LatestVersion(db.Migrations)
	if err != nil {
		return err
	}
	// Two connections are enough: one scenario runs at a time.
	verifier, err := store.Open(ctx, cfg.VerifyDatabaseURL, 2, "rush-verify")
	if err != nil {
		return err
	}
	defer verifier.Close()
	payments, err := store.Open(ctx, cfg.PaymentsDatabaseURL, 2, "rush-verify")
	if err != nil {
		return err
	}
	defer payments.Close()
	// Spectators cannot use up the connections that sales need.
	watching, err := store.Open(ctx, cfg.DatabaseURL, 4, "rush-events")
	if err != nil {
		return err
	}
	defer watching.Close()
	var web fs.FS
	if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); cfg.WebDir != "" && err == nil {
		web = os.DirFS(cfg.WebDir)
	} else {
		log.Warn("the web page is not built, serving the API only")
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	bookings, lines, hub := &booking.Service{Pool: pool}, &admission.Service{Pool: pool}, events.NewHub(watching, log)
	background, stop := context.WithCancel(ctx)
	defer stop()
	if cfg.RedisURL != "" {
		if lines.Line, err = admission.NewLine(cfg.RedisURL, cfg.Instance, log); err != nil {
			return err
		}
		defer lines.Line.Close()
	}
	view := &pulse.Keeper{Pool: watching, Sales: pool, Log: log}
	api := httpapi.New(httpapi.Options{
		Pool: pool, Booking: bookings, Admission: lines, Events: hub, Pulse: view, Verifier: verifier, Payments: payments, Web: web,
		SelfURL:        fmt.Sprintf("http://127.0.0.1:%d", listener.Addr().(*net.TCPAddr).Port),
		PaymentControl: cfg.PaymentControlURL, Harness: cfg.HarnessURL, HarnessSecret: cfg.HarnessSecret, Life: background, SchemaVersion: version, Instance: cfg.Instance, Log: log,
	})
	bookings.Meter, hub.Sent = api.Meter, api.Meter.Sent
	lines.OnMove = func(m admission.Moved) { api.Meter.LineMoved(m.Admitted, m.Closed) }
	var working sync.WaitGroup
	working.Go(func() { bookings.KeepSweeping(background, time.Second, log) })
	if lines.Line != nil {
		working.Go(func() { lines.KeepProjecting(background, 50*time.Millisecond) })
	}
	working.Go(func() { lines.KeepDispatching(background, 50*time.Millisecond, log) })
	working.Go(func() { hub.Run(background) })
	working.Go(func() { view.Run(background) })
	// Sockets outlive the HTTP server, so they are told to end here.
	defer func() { stop(); working.Wait(); api.Wait() }()
	return serve.Run(log, listener, api, cfg.Instance, cfg.StopFile)
}
