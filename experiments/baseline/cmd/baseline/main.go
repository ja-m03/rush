// Command baseline runs the deliberately broken booking path.
//
//	baseline setup            create the separate database
//	baseline duel  -out DIR   one forced race, recorded
//	baseline trials -n N      N races with no barrier, counted honestly
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"rush/experiments/baseline"
	"rush/internal/build"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "baseline:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("expected setup, duel or trials")
	}
	flags := flag.NewFlagSet(args[0], flag.ExitOnError)
	out := flags.String("out", "", "directory for the recording")
	n := flags.Int("n", 200, "number of unforced races, at most 2000")
	flags.Parse(args[1:])
	url := os.Getenv("RUSH_BASELINE_DATABASE_URL")
	if url == "" {
		return errors.New("RUSH_BASELINE_DATABASE_URL is required")
	}
	m, err := manifest.Load("duel")
	if err != nil {
		return err
	}
	switch args[0] {
	case "setup":
		return setup(ctx, url)
	case "duel":
		rig, err := baseline.Open(ctx, url, m)
		if err != nil {
			return err
		}
		defer rig.Close()
		t, err := rig.Race(ctx, true)
		if err != nil {
			return err
		}
		fmt.Print(t.Explain())
		if err := trace.WriteJSON(filepath.Join(*out, "trace.json"), t); err != nil {
			return err
		}
		return trace.WriteJSON(filepath.Join(*out, "receipts.json"), t.Receipts())
	case "trials":
		if *n < 1 || *n > 2000 {
			return errors.New("-n must be between 1 and 2000")
		}
		return trials(ctx, url, m, *n)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func setup(ctx context.Context, url string) error {
	admin, err := pgx.Connect(ctx, os.Getenv("RUSH_ADMIN_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	if err := baseline.Setup(ctx, admin, os.Getenv("RUSH_BASELINE_PASSWORD")); err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = store.Migrate(ctx, conn, baseline.Migrations)
	return err
}

func trials(ctx context.Context, url string, m manifest.Manifest, n int) error {
	rig, err := baseline.Open(ctx, url, m)
	if err != nil {
		return err
	}
	defer rig.Close()
	counts := map[string]int{verify.OneWinner: 0, verify.Oversold: 0, verify.Incomplete: 0}
	started := time.Now()
	for range n {
		t, err := rig.Race(ctx, false)
		if err != nil {
			return err
		}
		counts[verify.Trace(t).Verdict]++
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"schema": 1, "source": trace.Measured, "experiment": "baseline without a barrier",
		"recordedAt": time.Now().UTC(), "revision": build.Revision, "manifestSha256": m.SHA256,
		"trials": n, "verdicts": counts, "elapsedMs": time.Since(started).Milliseconds(),
		"limitation": "One machine, two sessions, a shared in-process start signal. The rate depends on this hardware and says nothing about real traffic.",
	})
}
