// Runner construction/cancellation tests: no Docker/DB. RunAsLeader needs a
// live pgxpool (advisory lock), so it is intentionally NOT covered here — see
// the note on TestRunAsLeader_NeedsPool below.
package queue

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewRunner_NonNil(t *testing.T) {
	r := NewRunner(nil, New(nil, 5), discardLogger(), 2, 50*time.Millisecond)
	if r == nil {
		t.Fatal("NewRunner must not return nil")
	}
	if len(r.handlers) != 0 {
		t.Fatalf("fresh runner must have no handlers, got %d", len(r.handlers))
	}
}

func TestRunnerHandle_Registers(t *testing.T) {
	r := NewRunner(nil, New(nil, 5), discardLogger(), 1, time.Millisecond)
	called := false
	r.Handle(KindExport, func(_ context.Context, _ Job) (Commit, error) {
		called = true
		return nil, nil
	})
	h, ok := r.handlers[KindExport]
	if !ok || h == nil {
		t.Fatal("Handle must register the handler for the kind")
	}
	// The registered handler is directly invocable (no pool needed).
	if _, err := h(context.Background(), Job{ID: 1, Kind: KindExport}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if !called {
		t.Fatal("registered handler must run")
	}
}

func TestRunnerRun_NoHandlersCancelsFast(t *testing.T) {
	r := NewRunner(nil, New(nil, 5), discardLogger(), 1, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run with no handlers must return nil on cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run with no handlers must return promptly after ctx cancel")
	}
}

func TestRunAsLeader_NeedsPool(t *testing.T) {
	t.Skip("RunAsLeader acquires a pg_advisory_lock via pgxpool: needs a live Postgres; not covered in unit tests (no Docker/DB).")
}
