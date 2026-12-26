package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Role names are fixed because migrations grant privileges to them.
const (
	RoleOwner    = "rush_owner"    // owns the protected schema, runs migrations
	RoleApp      = "rush_app"      // the booking service: no DDL, no rewriting history
	RoleVerify   = "rush_verify"   // read-only second opinion
	RoleProvider = "rush_provider" // the payment provider, append-only in its own database
	RoleBaseline = "rush_baseline" // the flawed experiment, confined to its own database
)

// EnsureRole creates or updates a login role.
func EnsureRole(ctx context.Context, admin *pgx.Conn, role, password string) error {
	verb := "CREATE"
	var exists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
		return err
	}
	if exists {
		verb = "ALTER"
	}
	literal, err := admin.PgConn().EscapeString(password)
	if err != nil {
		return err
	}
	_, err = admin.Exec(ctx, fmt.Sprintf(`%s ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD '%s'`,
		verb, ident(role), literal))
	return err
}

// EnsureDatabase creates a database that only the named roles can enter.
// PostgreSQL lets every role connect to every database by default. Revoking
// that is what keeps the booking service and the unsafe experiment apart.
func EnsureDatabase(ctx context.Context, admin *pgx.Conn, name, owner string, guests ...string) error {
	_, err := admin.Exec(ctx, fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, ident(name), ident(owner)))
	if pg, ok := err.(*pgconn.PgError); ok && pg.Code == "42P04" { // duplicate_database
		err = nil
	}
	if err != nil {
		return err
	}
	if _, err = admin.Exec(ctx, fmt.Sprintf(`REVOKE ALL ON DATABASE %s FROM PUBLIC`, ident(name))); err != nil {
		return err
	}
	for _, guest := range guests {
		if _, err = admin.Exec(ctx, fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, ident(name), ident(guest))); err != nil {
			return err
		}
	}
	return nil
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }
