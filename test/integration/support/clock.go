//go:build integration

package support

import (
	"testing"
	"time"
)

// NewClock returns a FakeClock pinned at time.Now (UTC) for tests
// that need now/advance semantics without wall-clock flakiness.
func NewClock(t *testing.T) *FakeClock {
	t.Helper()
	return NewFakeClock(time.Now().UTC())
}
