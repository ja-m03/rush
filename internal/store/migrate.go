package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type migration struct {
	version int
	name    string
	sql     string
	digest  string
}

var migrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// migrationLock serializes concurrent migrators on one database.
const migrationLock = 0x52555348 // "RUSH"

func load(files fs.FS) ([]migration, error) {
	paths, err := fs.Glob(files, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []migration
	for i, path := range paths {
		name := path[len("migrations/"):]
		m := migrationName.FindStringSubmatch(name)
		if m == nil {
			return nil, fmt.Errorf("migration %q is misnamed", name)
		}
		version, _ := strconv.Atoi(m[1])
		if version != i+1 {
			return nil, fmt.Errorf("migration %q is out of sequence, expected version %d", name, i+1)
		}
		body, err := fs.ReadFile(files, path)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(body)
		out = append(out, migration{version, name, string(body), hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// LatestVersion is the schema version this binary was built against.
func LatestVersion(files fs.FS) (int, error) {
	all, err := load(files)
	return len(all), err
}

// Migrate applies pending migrations, each in its own transaction. Running it
// again is a no-op. An already applied file whose content changed is an error.
func Migrate(ctx context.Context, conn *pgx.Conn, files fs.FS) (applied []string, err error) {
	all, err := load(files)
	if err != nil {
		return nil, err
	}
	if _, err = conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return nil, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrationLock)

	_, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    integer PRIMARY KEY,
		name       text NOT NULL,
		sha256     text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`)
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		var recorded string
		err := conn.QueryRow(ctx, `SELECT sha256 FROM schema_migrations WHERE version = $1`, m.version).Scan(&recorded)
		switch {
		case err == nil && recorded == m.digest:
			continue
		case err == nil:
			return applied, fmt.Errorf("migration %s changed after it was applied", m.name)
		case err != pgx.ErrNoRows:
			return applied, err
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name, sha256) VALUES ($1, $2, $3)`,
				m.version, m.name, m.digest)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", m.name, err)
		}
		applied = append(applied, m.name)
	}
	return applied, nil
}
