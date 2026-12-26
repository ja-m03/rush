// Package serve runs one HTTP service on loopback until it is asked to stop.
package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"rush/internal/build"
)

// Run serves until an interrupt arrives or the stop file appears, then lets
// open requests finish. With "-" as the stop file it ends when its standard
// input does, and so never outlives the program that started it.
func Run(log *slog.Logger, listener net.Listener, handler http.Handler, instance, stopFile string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	log.Info("listening", "addr", listener.Addr().String(), "revision", build.Revision, "instance", instance)

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		log.Info("draining", "because", "interrupt")
	case why := <-stopRequested(stopFile):
		log.Info("draining", "because", why)
	}
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(drain); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped cleanly")
	return nil
}

// stopRequested says why it is time to stop, for example that the file is there. Windows cannot deliver SIGTERM
// to a background process, and a kill would skip draining.
func stopRequested(path string) <-chan string {
	done := make(chan string, 1)
	if path == "" {
		return done
	}
	if path == "-" {
		go func() {
			n, err := io.Copy(io.Discard, os.Stdin)
			done <- fmt.Sprintf("standard input ended after %d bytes, error %v", n, err)
		}()
		return done
	}
	go func() {
		for range time.Tick(150 * time.Millisecond) {
			if _, err := os.Stat(path); err == nil {
				done <- "stop file"
				return
			}
		}
	}()
	return done
}
