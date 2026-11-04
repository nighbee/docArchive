// RunAsLeader documents its Docker/DB requirement: the advisory lock needs
// a live pgxpool, which fakes cannot provide (see runner_test.go for the
// in-memory Runner coverage). Layer: Infrastructure (job queue).
package queue

import "testing"

// TestLeaderNeedsPool is the explicit stop marker: RunAsLeader blocks
// on pool.Acquire + pg_try_advisory_lock, so unit tests must not call it
// without a live Postgres. It is covered by integration tests (Docker).
func TestLeaderNeedsPool(t *testing.T) {
	t.Skip("RunAsLeader needs a live pgxpool (pg_advisory_lock): integration-only, no Docker/DB here.")
}
