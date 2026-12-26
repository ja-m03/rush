package baseline_test

import (
	"context"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"rush/experiments/baseline"
	"rush/internal/manifest"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) { testdb.Main(m) }

func rig(t *testing.T, database testdb.DB) *baseline.Rig {
	t.Helper()
	m, err := manifest.Load("duel")
	if err != nil {
		t.Fatal(err)
	}
	r, err := baseline.Open(context.Background(), database.URL(store.RoleBaseline), m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

// F01, an expected failure. The run is only useful if the checker fails it,
// and fails it for exactly this reason.
func TestF01ForcedRaceIssuesTwoReceipts(t *testing.T) {
	t.Parallel()
	database := testdb.Shared(t, store.RoleBaseline, baseline.Migrations, store.RoleVerify)
	ctx := context.Background()
	r := rig(t, database)
	for range 25 {
		tr, err := r.Race(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if tr.Replies[0].BackendPID == tr.Replies[1].BackendPID {
			t.Fatal("both buyers shared one database session")
		}
		lastRead, firstWrite := int64(-1), int64(1<<62)
		for _, s := range tr.Steps {
			switch s.Kind {
			case "read.returned":
				if s.SeatState != "AVAILABLE" {
					t.Fatalf("%s read %s", s.BuyerID, s.SeatState)
				}
				lastRead = max(lastRead, s.AtUs)
			case "write.sent":
				firstWrite = min(firstWrite, s.AtUs)
			}
		}
		if lastRead > firstWrite {
			t.Fatalf("a write at %dus preceded a read at %dus, the barrier failed", firstWrite, lastRead)
		}
		// The obvious check sees one occupied seat and is satisfied.
		if tr.Final.OccupiedSeats != 1 || tr.Final.Capacity != 1 {
			t.Fatalf("final seat row: %+v", tr.Final)
		}
		live, err := verify.BaselineLedger(ctx, database.URL(store.RoleVerify), tr.RunID)
		if err != nil {
			t.Fatal(err)
		}
		for name, r := range map[string]verify.Report{"recording": verify.Trace(tr), "ledger": live} {
			if r.Verdict != verify.Oversold || r.ExitCode() != 1 || r.DistinctRefs != 2 {
				t.Fatalf("%s: verdict %s with %d orders", name, r.Verdict, r.DistinctRefs)
			}
			for _, c := range r.Checks {
				if c.OK != (c.ID != "I2") {
					t.Fatalf("%s: check %s ok=%v: %s", name, c.ID, c.OK, c.Detail)
				}
			}
			if !strings.Contains(r.SeatCountAlone, "looks fine") {
				t.Fatalf("%s: the seat count was supposed to miss this: %s", name, r.SeatCountAlone)
			}
			want := []string{tr.Replies[0].Ref, tr.Replies[1].Ref}
			if len(r.ConflictingRef) != 2 || !slices.Contains(r.ConflictingRef, want[0]) || !slices.Contains(r.ConflictingRef, want[1]) {
				t.Fatalf("%s: named %v, buyers hold %v", name, r.ConflictingRef, want)
			}
		}
	}
}

// Missing records are a different failure from an oversell.
func TestLedgerWithMissingRecordsIsIncomplete(t *testing.T) {
	t.Parallel()
	database := testdb.Shared(t, store.RoleBaseline, baseline.Migrations, store.RoleVerify)
	ctx := context.Background()
	race := rig(t, database)
	owner := database.Connect(t, store.RoleBaseline)
	for name, damage := range map[string]string{
		"reply removed":   `DELETE FROM buyer_replies WHERE run_id = $1 AND buyer_id = 'buyer-a'`,
		"receipt removed": `DELETE FROM receipt_ledger WHERE run_id = $1 AND buyer_id = 'buyer-a'`,
		"owner rewritten": `UPDATE receipt_ledger SET buyer_id = 'buyer-b' WHERE run_id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			tr, err := race.Race(ctx, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := owner.Exec(ctx, damage, tr.RunID); err != nil {
				t.Fatal(err)
			}
			r, err := verify.BaselineLedger(ctx, database.URL(store.RoleVerify), tr.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if r.Verdict != verify.Incomplete || r.ExitCode() != 2 {
				t.Fatalf("verdict %s, exit %d", r.Verdict, r.ExitCode())
			}
		})
	}
	r, err := verify.BaselineLedger(ctx, database.URL(store.RoleVerify), "run_nothinghere22222")
	if err != nil || r.Verdict != verify.Incomplete {
		t.Fatalf("unknown run: %s, %v", r.Verdict, err)
	}
}

// The booking role has no way into the experiment, and the reverse.
func TestDatabasesAreMutuallyUnreachable(t *testing.T) {
	t.Parallel()
	unsafe := testdb.Shared(t, store.RoleBaseline, baseline.Migrations, store.RoleVerify)
	protected := testdb.Protected(t)
	for role, database := range map[string]testdb.DB{store.RoleApp: unsafe, store.RoleBaseline: protected} {
		conn, err := pgx.Connect(context.Background(), database.URL(role))
		if err == nil {
			conn.Close(context.Background())
			t.Fatalf("%s entered a database it must not reach", role)
		}
		if !strings.Contains(err.Error(), "42501") {
			t.Fatalf("%s was refused for another reason: %v", role, err)
		}
	}
}

// No package outside this directory may link the flawed code.
func TestNothingImportsTheExperiment(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	for _, dir := range []string{"cmd", "internal", "db", "contracts"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, _ fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				if strings.Contains(spec.Path.Value, "rush/experiments") {
					t.Errorf("%s imports %s", path, spec.Path.Value)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnforcedRunIsNeverIncomplete(t *testing.T) {
	t.Parallel()
	database := testdb.Shared(t, store.RoleBaseline, baseline.Migrations, store.RoleVerify)
	r := rig(t, database)
	for range 20 {
		tr, err := r.Race(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		if tr.Timing.Forced {
			t.Fatal("an unforced run was labeled forced")
		}
		if v := verify.Trace(tr).Verdict; v != verify.OneWinner && v != verify.Oversold {
			t.Fatalf("verdict %s: %+v", v, verify.Trace(tr).Checks)
		}
	}
}
