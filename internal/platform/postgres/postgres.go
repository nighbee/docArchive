// Package postgres owns the connection pool, migrations and transaction helper.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Querier is satisfied by *pgxpool.Pool and pgx.Tx, so repositories can run
// inside or outside a transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Tx is a unit-of-work transaction. pgx.Tx satisfies it structurally, so
// application code names this interface instead of importing the driver.
type Tx interface {
	Querier
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// Beginner starts transactions. Use BeginPool to wrap a concrete pool:
// Go interfaces are invariant on return types, so *pgxpool.Pool cannot
// satisfy Beginner directly (its Begin returns pgx.Tx, not Tx).
type Beginner interface {
	Begin(ctx context.Context) (Tx, error)
}

// Pool is the full database port for use cases: queries plus transactions.
// Application services depend on this interface, never on the driver.
type Pool interface {
	Querier
	Beginner
}

// poolAdapter adapts *pgxpool.Pool to Pool (single adaptation point).
type poolAdapter struct {
	pool *pgxpool.Pool
}

// Exec implements Querier via delegation.
func (a poolAdapter) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return a.pool.Exec(ctx, sql, args...)
}

// Query implements Querier via delegation.
func (a poolAdapter) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return a.pool.Query(ctx, sql, args...)
}

// QueryRow implements Querier via delegation.
func (a poolAdapter) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return a.pool.QueryRow(ctx, sql, args...)
}

// Begin implements Beginner.
func (a poolAdapter) Begin(ctx context.Context) (Tx, error) {
	return a.pool.Begin(ctx)
}

// BeginPool wraps a concrete pool as a Pool for application services.
func BeginPool(pool *pgxpool.Pool) Pool {
	return poolAdapter{pool: pool}
}

func Connect(ctx context.Context, url string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse url: %w", err)
	}
	cfg.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return pool, nil
}

// WithTx runs fn in a transaction, committing on nil error and rolling back otherwise.
// It accepts the Beginner port so application code never names the driver.
func WithTx(ctx context.Context, pool Beginner, fn func(Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
