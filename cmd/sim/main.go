// Command sim sends simulated buyers to a local RUSH service over HTTP. It has
// no other way in, and no way to be pointed at another computer.
//
//	sim -preset duel                    two buyers, one seat
//	sim -preset smoke -out DIR          a mixed crowd, journal in DIR/journal.json
//	sim -preset soak -rounds 20 -budget 5m
//	sim -generate DIR                   write all six frozen input files
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"rush/internal/audience"
	"rush/internal/manifest"
	"rush/internal/race"
	"rush/internal/trace"
)

type flags struct {
	url, provider, preset, out, stopFile, generate string
	seed                                           int64
	rounds                                         int
	budget                                         time.Duration
	heavy                                          bool
}

// errCutShort is a run with a journal that says what is missing.
var errCutShort = errors.New("the run was cut short, its journal says what was still open")

func main() {
	var f flags
	flag.StringVar(&f.url, "url", "http://127.0.0.1:8090", "booking service, loopback only")
	flag.StringVar(&f.provider, "provider", "http://127.0.0.1:8092", "synthetic payment provider, loopback only")
	flag.StringVar(&f.preset, "preset", "duel", "duel, collision, waiting-room, smoke, soak, show, rung-2500, rung-5000 or release")
	flag.StringVar(&f.out, "out", "", "directory for the recording")
	flag.StringVar(&f.stopFile, "stop-file", "", "end the run when this file appears. Ctrl+C does the same")
	flag.StringVar(&f.generate, "generate", "", "write the input files into this directory and stop")
	flag.Int64Var(&f.seed, "seed", audience.Seed, "seed for -generate")
	flag.IntVar(&f.rounds, "rounds", 1, "how many runs in a row, 1 to 1000")
	flag.DurationVar(&f.budget, "budget", 10*time.Minute, "start no further round after this long, at most 8h")
	flag.BoolVar(&f.heavy, "heavy", false, "allow a crowd that can slow the whole computer down")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, f); err != nil {
		fmt.Fprintln(os.Stderr, "sim:", err)
		if errors.Is(err, errCutShort) {
			os.Exit(3)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, f flags) error {
	if f.generate != "" {
		return generate(f.generate, f.seed)
	}
	m, err := manifest.Load(f.preset)
	if err != nil {
		return err
	}
	if m.Clients != nil {
		return crowds(ctx, f, m)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if m.Queue != nil {
		t, err := race.Crowd(ctx, f.url, m)
		if err != nil || f.out == "" {
			fmt.Println(t.RunID)
			return err
		}
		return trace.WriteJSON(filepath.Join(f.out, "trace.json"), t)
	}
	t, err := race.Run(ctx, f.url, m)
	if err != nil {
		return err
	}
	fmt.Print(t.Explain())
	if f.out == "" {
		return nil
	}
	if err := trace.WriteJSON(filepath.Join(f.out, "trace.json"), t); err != nil || len(t.Buyers) != 2 {
		return err
	}
	return trace.WriteJSON(filepath.Join(f.out, "receipts.json"), t.Receipts())
}

func generate(dir string, seed int64) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, preset := range audience.Presets() {
		raw, err := audience.Generate(preset, seed)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, preset+".json"), raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// crowds runs the same input once or several times, each on a fresh inventory.
func crowds(ctx context.Context, f flags, m manifest.Manifest) error {
	if f.rounds < 1 || f.rounds > 1000 || f.budget <= 0 || f.budget > 8*time.Hour {
		return errors.New("between 1 and 1000 rounds, with a budget of at most 8 hours")
	}
	stop := make(chan struct{})
	if f.stopFile != "" {
		go func() {
			for range time.Tick(100 * time.Millisecond) {
				if _, err := os.Stat(f.stopFile); err == nil {
					close(stop)
					return
				}
			}
		}()
	}
	started := time.Now()
	for round := 1; round <= f.rounds; round++ {
		if round > 1 && time.Since(started) > f.budget {
			fmt.Printf("budget of %s used up after %d of %d rounds\n", f.budget, round-1, f.rounds)
			return nil
		}
		j, err := audience.Run(ctx, audience.Options{Service: f.url, Provider: f.provider, Manifest: m, Heavy: f.heavy, Stop: stop})
		if err != nil && j.RunID == "" {
			return err
		}
		name := "journal.json"
		if f.rounds > 1 {
			name = fmt.Sprintf("journal-%03d.json", round)
		}
		if f.out != "" {
			err = errors.Join(err, trace.WriteJSON(filepath.Join(f.out, name), j))
		}
		fmt.Print(j.Explain())
		if err != nil {
			return err
		}
		if j.Stopped != nil {
			return errCutShort
		}
	}
	return nil
}
