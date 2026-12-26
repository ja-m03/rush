// Package testdb gives each test its own database on a disposable cluster.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/db"
	"rush/internal/id"
	"rush/internal/store"

	"github.com/jackc/pgx/v5"
)

// Password is shared by every synthetic role on the test cluster.
const Password = "test-only"

type DB struct {
	Name string
	base url.URL
}

// Superuser is the role to pass for administrative sessions.
const Superuser = "postgres"

// URL returns a connection string for one role.
func (d DB) URL(role string) string {
	u := d.base // carries the superuser's own credentials
	if role != Superuser {
		u.User = url.UserPassword(role, Password)
	}
	u.Path = "/" + d.Name
	return u.String()
}

// New creates a migrated database that is dropped with the test. Most tests
// should use Shared: creating a database is slow and runs are isolated anyway.
func New(t *testing.T, owner string, files fs.FS, guests ...string) DB {
	t.Helper()
	d, err := create(cluster(t), owner, files, guests)
	must(t, err)
	t.Cleanup(func() { must(t, d.drop()) })
	return d
}

// Protected creates a private database with the real booking schema.
func Protected(t *testing.T) DB {
	t.Helper()
	return New(t, store.RoleOwner, db.Migrations, store.RoleApp, store.RoleVerify)
}

var shared struct {
	sync.Mutex
	databases map[string]DB
}

// Shared returns one database per set of guest roles for the whole test
// package. The package must call Main from TestMain.
func Shared(t *testing.T, owner string, files fs.FS, guests ...string) DB {
	t.Helper()
	admin := cluster(t)
	shared.Lock()
	defer shared.Unlock()
	key := strings.Join(guests, " ")
	if d, ok := shared.databases[key]; ok {
		return d
	}
	d, err := create(admin, owner, files, guests)
	must(t, err)
	if shared.databases == nil {
		shared.databases = map[string]DB{}
	}
	shared.databases[key] = d
	return d
}

// Main runs a package's tests and drops its shared databases.
func Main(m *testing.M) {
	code := m.Run()
	for _, d := range shared.databases {
		if err := d.drop(); err != nil {
			fmt.Fprintln(os.Stderr, "testdb:", err)
			code = 1
		}
	}
	os.Exit(code)
}

// cluster finds the server. `rush integration` supplies it. Set
// RUSH_REQUIRE_DB=1 to turn a missing server into a failure, not a skip.
func cluster(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("RUSH_TEST_ADMIN_URL")
	if raw == "" {
		if os.Getenv("RUSH_REQUIRE_DB") == "1" {
			t.Fatal("RUSH_TEST_ADMIN_URL is required")
		}
		t.Skip("needs PostgreSQL, run: rush integration")
	}
	return raw
}

func create(raw, owner string, files fs.FS, guests []string) (DB, error) {
	base, err := url.Parse(raw)
	if err != nil {
		return DB{}, errors.New("RUSH_TEST_ADMIN_URL is not a URL")
	}
	d := DB{Name: id.New("t"), base: *base}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		return d, err
	}
	defer admin.Close(ctx)
	// Packages test in parallel and roles are cluster-wide, so take turns.
	if _, err := admin.Exec(ctx, `SELECT pg_advisory_lock(1)`); err != nil {
		return d, err
	}
	for _, role := range []string{store.RoleOwner, store.RoleApp, store.RoleVerify, store.RoleProvider, store.RoleBaseline} {
		if err := store.EnsureRole(ctx, admin, role, Password); err != nil {
			return d, err
		}
	}
	if _, err := admin.Exec(ctx, `SELECT pg_advisory_unlock(1)`); err != nil {
		return d, err
	}
	if err := store.EnsureDatabase(ctx, admin, d.Name, owner, guests...); err != nil {
		return d, err
	}
	conn, err := pgx.Connect(ctx, d.URL(owner))
	if err != nil {
		return d, err
	}
	defer conn.Close(ctx)
	_, err = store.Migrate(ctx, conn, files)
	return d, err
}

// drop removes the database now, or leaves that to the caller of the tests. Each
// drop waits until PostgreSQL has synced every new file, so `rush integration`
// does it once for all of them, after the tests.
func (d DB) drop() error {
	if os.Getenv("RUSH_TEST_SWEEP") == "1" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, d.base.String())
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+pgx.Identifier{d.Name}.Sanitize()+` WITH (FORCE)`)
	return err
}

// Connect opens one session that closes with the test.
func (d DB) Connect(t *testing.T, role string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), d.URL(role))
	must(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
