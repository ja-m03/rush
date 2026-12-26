// Command provider serves the synthetic payment provider on loopback.
package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"time"

	"rush/internal/config"
	"rush/internal/provider"
	"rush/internal/serve"
	"rush/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("provider stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.LoadProvider()
	if err != nil {
		return err
	}
	pool, err := store.Open(context.Background(), cfg.DatabaseURL, 16, "rush-provider")
	if err != nil {
		return err
	}
	defer pool.Close()
	version, err := store.LatestVersion(provider.Migrations)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	service := &provider.Service{Pool: pool, Delay: 1500 * time.Millisecond}
	if cfg.CallbackURL != "" {
		announcing, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		announcer := &provider.Announcer{Service: service, URL: cfg.CallbackURL, Secret: cfg.CallbackSecret, Log: log}
		go func() { defer close(done); announcer.Run(announcing) }()
		defer func() { stop(); <-done }()
	}
	server := &provider.Server{Service: service,
		SchemaVersion: version, Instance: cfg.Instance, Log: log}
	return serve.Run(log, listener, server.Handler(), cfg.Instance, cfg.StopFile)
}
