// Queue math tests: pure backoff progression, Kind distinctness, hooks.
// Layer: Infrastructure (job queue), but these tests cover only pure math
// and in-memory hooks — no Docker/DB. Fail()/Claim() need a pool and are skipped.
package queue

import (
	"testing"
	"time"
)

// backoffFor mirrors Queue.Fail's formula: (1<<min(attempts,10)) * 30s.
// Tested here as the contract; Fail itself needs a live pool.
func backoffFor(attempts int) time.Duration {
	a := attempts
	if a > 10 {
		a = 10
	}
	if a < 0 {
		a = 0
	}
	return time.Duration(1<<a) * 30 * time.Second
}

func TestBackoffProgression(t *testing.T) {
	tests := []struct {
		attempts int
		want     time.Duration
	}{
		{0, 30 * time.Second},
		{1, 60 * time.Second},
		{2, 120 * time.Second},
		{3, 240 * time.Second},
		{4, 480 * time.Second},
		{5, 960 * time.Second},
		{10, 30720 * time.Second},
		{11, 30720 * time.Second}, // capped at 10
		{100, 30720 * time.Second},
	}
	for _, tt := range tests {
		t.Run("", func(t *testing.T) {
			if got := backoffFor(tt.attempts); got != tt.want {
				t.Fatalf("backoff(%d) = %v want %v", tt.attempts, got, tt.want)
			}
		})
	}
}

func TestBackoffDoublesEachAttempt(t *testing.T) {
	for a := 0; a < 5; a++ {
		if backoffFor(a+1) != 2*backoffFor(a) {
			t.Fatalf("backoff must double: attempt %d -> %v, %d -> %v",
				a, backoffFor(a), a+1, backoffFor(a+1))
		}
	}
}

func TestKindConstantsDistinct(t *testing.T) {
	kinds := []Kind{
		KindPreprocess, KindOCR, KindClassify, KindExtract,
		KindLinkCase, KindExport, KindRegistryImport,
	}
	seen := map[Kind]bool{}
	for _, k := range kinds {
		if k == "" {
			t.Fatal("Kind must not be empty")
		}
		if seen[k] {
			t.Fatalf("duplicate Kind %q", k)
		}
		seen[k] = true
	}
	if len(seen) != 7 {
		t.Fatalf("want 7 distinct Kinds, got %d", len(seen))
	}
}

func TestHooksSetAndRestore(t *testing.T) {
	restore := SetHooks(Hooks{})
	defer restore()
	var gotEnqueue, gotClaim string
	restore2 := SetHooks(Hooks{
		Enqueued: func(kind string) { gotEnqueue = kind },
		Claimed:  func(kind string) { gotClaim = kind },
	})
	defer restore2()
	observeEnqueue(string(KindOCR))
	observeClaim(string(KindExport))
	if gotEnqueue != string(KindOCR) {
		t.Fatalf("Enqueued hook got %q want %q", gotEnqueue, KindOCR)
	}
	if gotClaim != string(KindExport) {
		t.Fatalf("Claimed hook got %q want %q", gotClaim, KindExport)
	}
}

func TestHooksNilSafe(t *testing.T) {
	restore := SetHooks(Hooks{})
	defer restore()
	// Must not panic with nil hooks.
	observeEnqueue("x")
	observeClaim("x")
	observeJobDone("x", time.Second)
	observeJobDead("x")
	observeReclaimed("x", 1)
}

func TestNewQueue(t *testing.T) {
	q := New(nil, 5)
	if q == nil {
		t.Fatal("New must not return nil")
	}
}
