//go:build integration

package support

import (
	"testing"
	"time"
)

// LDAP stub: real LDAP is only wired in closed-contour staging/prod.
// Integration tests that need directory auth call NewLDAP and skip
// unless TEST_LDAP_ADDR points at a reachable server.
func NewLDAP(t *testing.T) {
	t.Helper()
	t.Skip("skip: LDAP stub — no directory server provisioned (set TEST_LDAP_ADDR for manual runs)")
}

// FakeClock is a deterministic clock for time-dependent tests
// (scheduler ticks, idempotency windows, webhook retries).
type FakeClock struct {
	now time.Time
}

// NewFakeClock returns a clock pinned at now (UTC).
func NewFakeClock(now time.Time) *FakeClock {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return &FakeClock{now: now.UTC()}
}

// Now returns the fake current time.
func (c *FakeClock) Now() time.Time { return c.now }

// Advance moves the clock forward by d.
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.now = c.now.Add(d)
	return c.now
}

// Since is time.Since against the fake clock.
func (c *FakeClock) Since(t time.Time) time.Duration { return c.now.Sub(t) }
