// Command migrate provisions roles and databases, then applies migrations.
// Every step is safe to repeat.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"time"

	"rush/db"
	"rush/internal/provider"
	"rush/internal/store"

	"github.com/jackc/pgx/v5"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	started := time.Now()
	admin, err := connect(ctx, "RUSH_ADMIN_DATABASE_URL")
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	for _, role := range []struct{ name, secret string }{
		{store.RoleOwner, "RUSH_OWNER_PASSWORD"},
		{store.RoleApp, "RUSH_APP_PASSWORD"},
		{store.RoleVerify, "RUSH_VERIFY_PASSWORD"},
		{store.RoleProvider, "RUSH_PROVIDER_PASSWORD"},
	} {
		password := os.Getenv(role.secret)
		if password == "" {
			return fmt.Errorf("%s is required", role.secret)
		}
		if err := store.EnsureRole(ctx, admin, role.name, password); err != nil {
			return fmt.Errorf("role %s: %w", role.name, err)
		}
	}
	if err := store.EnsureDatabase(ctx, admin, "rush", store.RoleOwner, store.RoleApp, store.RoleVerify); err != nil {
		return fmt.Errorf("database rush: %w", err)
	}
	if err := store.EnsureDatabase(ctx, admin, provider.Database, store.RoleOwner, store.RoleProvider, store.RoleVerify); err != nil {
		return fmt.Errorf("database %s: %w", provider.Database, err)
	}
	applied, err := migrate(ctx, "RUSH_OWNER_DATABASE_URL", db.Migrations)
	if err != nil {
		return err
	}
	payments, err := migrate(ctx, "RUSH_PROVIDER_OWNER_DATABASE_URL", provider.Migrations)
	if err != nil {
		return err
	}
	for _, name := range payments {
		applied = append(applied, "provider/"+name)
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"applied": applied, "elapsedMs": time.Since(started).Milliseconds(),
	})
}

func migrate(ctx context.Context, urlKey string, files fs.FS) ([]string, error) {
	conn, err := connect(ctx, urlKey)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	applied, err := store.Migrate(ctx, conn, files)
	if applied == nil {
		applied = []string{}
	}
	return applied, err
}

func connect(ctx context.Context, key string) (*pgx.Conn, error) {
	url := os.Getenv(key)
	if url == "" {
		return nil, fmt.Errorf("%s is required", key)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return conn, nil
}
