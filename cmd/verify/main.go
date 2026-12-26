// Command verify is a read-only check that exits 0 for one winner, 1 for an
// oversell and 2 for evidence that proves nothing.
//
//	verify trace FILE       check a recording on its own
//	verify run RUN          query a protected run and its payments directly
//	verify protected FILE   query a protected run and compare it with a recording
//	verify audience FILE    query a crowd's run and compare it with the crowd's journal
//	verify stream RUN       compare what spectators were shown with what was booked
//	verify baseline RUN     query the experiment's ledger directly
//	verify complete [-journal FILE] [-before FILE] RUN
//	                        all eight invariants, a replay, random jumps and every unresolved payment
//	verify keep RUN         write down what a run has, for -before after a restart
//	verify every [-journals DIR] [N]
//	                        the newest N runs, each on its own. The exit code is the worst of them
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	report, err := run(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		os.Exit(2)
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	out.Encode(report)
	os.Exit(report.ExitCode())
}

func run(ctx context.Context, args []string) (interface{ ExitCode() int }, error) {
	if len(args) == 2 && args[0] == "stream" {
		conn, err := pgx.Connect(ctx, os.Getenv("RUSH_VERIFY_DATABASE_URL"))
		if err != nil {
			return nil, err
		}
		defer conn.Close(ctx)
		return verify.Stream(ctx, conn, args[1])
	}
	if len(args) > 0 && (args[0] == "complete" || args[0] == "keep" || args[0] == "every") {
		return complete(ctx, args[0], args[1:])
	}
	return ownership(ctx, args)
}

type notes struct{ verify.Kept }

func (notes) ExitCode() int { return 0 }

func complete(ctx context.Context, what string, args []string) (interface{ ExitCode() int }, error) {
	flags := flag.NewFlagSet(what, flag.ContinueOnError)
	journal := flags.String("journal", "", "a crowd's own account of itself")
	before := flags.String("before", "", "what verify keep wrote before a restart")
	folder := flags.String("journals", "", "where the accounts of crowds are, for every")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 1 && (what != "every" || flags.NArg() > 1) {
		return nil, fmt.Errorf("usage: verify complete [-journal FILE] [-before FILE] RUN | keep RUN | every [-journals DIR] [N]")
	}
	bookings, err := pgx.Connect(ctx, os.Getenv("RUSH_VERIFY_DATABASE_URL"))
	if err != nil {
		return nil, err
	}
	defer bookings.Close(ctx)
	payments, err := pgx.Connect(ctx, os.Getenv("RUSH_PROVIDER_VERIFY_DATABASE_URL"))
	if err != nil {
		return nil, err
	}
	defer payments.Close(ctx)
	switch what {
	case "every":
		limit := 50
		if flags.NArg() == 1 {
			if limit, err = strconv.Atoi(flags.Arg(0)); err != nil || limit < 1 {
				return nil, fmt.Errorf("%q is not a number of runs", flags.Arg(0))
			}
		}
		journals := map[string]trace.Audience{}
		if *folder != "" {
			if err := filepath.WalkDir(*folder, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "journal") {
					return err
				}
				j, err := trace.ReadAudience(path)
				if err != nil {
					return fmt.Errorf("%s: %w", path, err)
				}
				journals[j.RunID] = j
				return nil
			}); err != nil {
				return nil, err
			}
		}
		return verify.Every(ctx, bookings, payments, limit, journals)
	case "keep":
		kept, err := verify.Keep(ctx, bookings, payments, flags.Arg(0))
		return notes{kept}, err
	}
	var o verify.Options
	if *journal != "" {
		j, err := trace.ReadAudience(*journal)
		if err != nil {
			return nil, err
		}
		o.Journal = &j
	}
	if *before != "" {
		raw, err := os.ReadFile(*before)
		if err != nil {
			return nil, err
		}
		o.Before = &verify.Kept{}
		if err := json.Unmarshal(raw, o.Before); err != nil {
			return nil, fmt.Errorf("%s: %w", *before, err)
		}
	}
	return verify.Complete(ctx, bookings, payments, flags.Arg(0), o)
}

func ownership(ctx context.Context, args []string) (verify.Report, error) {
	if len(args) != 2 {
		return verify.Report{}, fmt.Errorf("usage: verify trace FILE | run RUN | protected FILE | audience FILE | stream RUN | baseline RUN | complete RUN | keep RUN | every [N]")
	}
	switch args[0] {
	case "trace":
		t, err := trace.Read(args[1])
		if err != nil {
			return verify.Report{}, err
		}
		return verify.Trace(t), nil
	case "run", "protected", "audience":
		conn, err := pgx.Connect(ctx, os.Getenv("RUSH_VERIFY_DATABASE_URL"))
		if err != nil {
			return verify.Report{}, err
		}
		defer conn.Close(ctx)
		payments, err := pgx.Connect(ctx, os.Getenv("RUSH_PROVIDER_VERIFY_DATABASE_URL"))
		if err != nil {
			return verify.Report{}, err
		}
		defer payments.Close(ctx)
		if args[0] == "run" {
			return verify.Run(ctx, conn, payments, args[1])
		}
		if args[0] == "audience" {
			j, err := trace.ReadAudience(args[1])
			if err != nil {
				return verify.Report{}, err
			}
			return verify.Audience(ctx, conn, payments, j)
		}
		t, err := trace.Read(args[1])
		if err != nil {
			return verify.Report{}, err
		}
		return verify.Protected(ctx, conn, payments, t)
	case "baseline":
		return verify.BaselineLedger(ctx, os.Getenv("RUSH_BASELINE_VERIFY_DATABASE_URL"), args[1])
	}
	return verify.Report{}, fmt.Errorf("unknown target %q", args[0])
}
