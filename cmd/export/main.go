// Command export turns finished runs into recordings, and checks recordings.
// It only reads the databases. It exits 0 if the recording is good and 2 if it
// is damaged or was refused.
//
//	export run RUN -out DIR    write a protected run from the databases
//	export seal DIR            index a trace and a report that lie in DIR already
//	export check DIR...        check recordings, without any database
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"rush/internal/recording"
	"rush/internal/store"
	"rush/internal/verify"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	good, err := run(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
	}
	if err != nil || !good {
		os.Exit(2)
	}
}

var usage = errors.New("usage: export run RUN -out DIR [-name NAME] [-journal FILE] [-expect VERDICT] [-replace] | seal DIR [-name NAME] | check DIR...")

func run(ctx context.Context, args []string) (bool, error) {
	if len(args) < 2 {
		return false, usage
	}
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	o := recording.Options{RunID: args[1]}
	flags.StringVar(&o.Dir, "out", "", "directory to write, it must not exist")
	flags.StringVar(&o.Name, "name", "export", "what the page calls it, for example audience-smoke")
	flags.StringVar(&o.Journal, "journal", "", "a crowd's own account of the run")
	flags.StringVar(&o.Expected, "expect", verify.OneWinner, "the verdict this recording is meant to show")
	flags.BoolVar(&o.Replace, "replace", false, "write over an older recording")
	switch args[0] {
	case "run":
		if err := flags.Parse(args[2:]); err != nil || o.Dir == "" || flags.NArg() > 0 {
			return false, usage
		}
		bookings, err := store.Open(ctx, os.Getenv("RUSH_VERIFY_DATABASE_URL"), 2, "rush-export")
		if err != nil {
			return false, err
		}
		defer bookings.Close()
		payments, err := store.Open(ctx, os.Getenv("RUSH_PROVIDER_VERIFY_DATABASE_URL"), 1, "rush-export")
		if err != nil {
			return false, err
		}
		defer payments.Close()
		return done(recording.Export(ctx, recording.Source{Bookings: bookings, Payments: payments}, o))
	case "seal":
		if err := flags.Parse(args[2:]); err != nil || flags.NArg() > 0 {
			return false, usage
		}
		return done(recording.Seal(args[1], o.Name))
	case "check":
		good := true
		for _, dir := range args[1:] {
			r := recording.Check(dir)
			good = good && r.Verdict == recording.Valid
			show(r)
		}
		return good, nil
	}
	return false, usage
}

func done(x recording.Index, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	show(x)
	return true, nil
}

func show(v any) {
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	out.Encode(v)
}
