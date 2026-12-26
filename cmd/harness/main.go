// Command harness ends a payment worker for real when an experiment on the
// local page asks for it. It only knows the worker next to it in the same
// folder, and only the process it has started itself.
package main

import (
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"rush/internal/config"
	"rush/internal/harness"
	"rush/internal/serve"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("harness stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.LoadHarness()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	worker := filepath.Join(filepath.Dir(self), "worker"+filepath.Ext(self))
	if _, err := os.Stat(worker); err != nil {
		return errors.New("there is no worker next to this program")
	}
	h := &harness.Harness{Secret: cfg.Secret, Instance: cfg.Instance, Log: log, Longest: harness.Longest, Worker: func() *exec.Cmd {
		cmd := harness.Spare(worker, os.Environ())
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd
	}}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	defer h.Close()
	return serve.Run(log, listener, h.Handler(), cfg.Instance, cfg.StopFile)
}
