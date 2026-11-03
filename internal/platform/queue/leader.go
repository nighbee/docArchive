package queue

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// schedulerLockID is the pg_advisory_lock key that elects a single scheduler.
const schedulerLockID int64 = 0x646f6361 // "doca"

// RunAsLeader blocks until this process holds the scheduler advisory lock, then
// runs fn. The lock lives as long as the dedicated connection does.
func RunAsLeader(ctx context.Context, pool *pgxpool.Pool, retry time.Duration, fn func(ctx context.Context) error) error {
	for {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			return err
		}
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, schedulerLockID).Scan(&ok); err != nil {
			conn.Release()
			return err
		}
		if ok {
			defer func() {
				_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, schedulerLockID)
				conn.Release()
			}()
			return fn(ctx)
		}
		conn.Release()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(retry):
		}
	}
}
