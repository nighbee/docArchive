//go:build integration

// Package support provides shared fixtures for integration tests.
// Every Docker-backed helper skips gracefully (t.Skip) when its
// guard env var is unset or the backend is unreachable, so
// `go test ./...` stays green without Docker.
package support

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestDB is a live PostgreSQL connection for integration tests.
// Provisioned in CI by testcontainers postgres:16-alpine; locally
// point DATABASE_URL at `task infra:up` postgres.
type TestDB struct {
	DSN  string
	Conn *pgx.Conn
}

// NewDB connects to DATABASE_URL and pings it.
// Skips when DATABASE_URL is unset or postgres is unreachable
// (testcontainers / Docker not provisioned).
func NewDB(t *testing.T) *TestDB {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("needs Docker: DATABASE_URL unset (postgres:16-alpine not provisioned)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("needs Docker: postgres unreachable: %v", err)
	}
	if err := conn.Ping(ctx); err != nil {
		_ = conn.Close(context.Background())
		t.Skipf("needs Docker: postgres ping failed: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &TestDB{DSN: dsn, Conn: conn}
}

// Ping re-checks liveness inside a test.
func (d *TestDB) Ping(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Conn.Ping(ctx); err != nil {
		t.Fatalf("postgres ping: %v", err)
	}
}
