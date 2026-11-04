// Queue SQL-level tests with in-memory fakes (no Docker/pool/network).
// Layer: Infrastructure (job queue), pure SQL + hook surface only.
//
// What this covers: Enqueue (free function over postgres.Querier) and
// Complete (over pgx.Tx, an interface) via recording fakes: SQL shape, arg
// order, dedup-key passthrough, hook gating on RowsAffected, and error paths.
//
// What it deliberately skips: Claim, Fail, ReclaimStuck. They call methods
// on the concrete *pgxpool.Pool, which cannot be faked in-memory; they need
// a live Postgres. The backoff formula is mirrored in queue_test.go.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// --- recording fakes (implement postgres.Querier / pgx.Tx in-memory) ---

type fakeQuerier struct {
	sql  string
	args []any
	tag  pgconn.CommandTag
	err  error
}

func (f *fakeQuerier) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sql = sql
	f.args = append([]any(nil), args...)
	return f.tag, f.err
}

func (f *fakeQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not used in unit tests")
}

func (f *fakeQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

type fakeTx struct {
	pgx.Tx // embedded nil: only Exec is exercised
	sql    string
	args   []any
	tag    pgconn.CommandTag
	err    error
	calls  int
}

func (f *fakeTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sql = sql
	f.args = append([]any(nil), args...)
	f.calls++
	return f.tag, f.err
}

// --- Enqueue ---

func TestEnqueueSQLShapeAndArgs(t *testing.T) {
	ctx := context.Background()
	q := &fakeQuerier{tag: pgconn.NewCommandTag("INSERT 0 1")}
	payload := map[string]string{"document_id": "d1"}

	if err := Enqueue(ctx, q, KindOCR, payload, "dedup-1"); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !strings.Contains(q.sql, "INSERT INTO jobs") || !strings.Contains(q.sql, "ON CONFLICT (dedup_key) DO NOTHING") {
		t.Fatalf("unexpected SQL: %q", q.sql)
	}
	if len(q.args) != 3 {
		t.Fatalf("args = %v, want 3", q.args)
	}
	if q.args[0] != KindOCR {
		t.Fatalf("arg0 (kind) = %v, want %v", q.args[0], KindOCR)
	}
	var body map[string]string
	if err := json.Unmarshal(q.args[1].([]byte), &body); err != nil {
		t.Fatalf("payload must be JSON bytes: %v", err)
	}
	if body["document_id"] != "d1" {
		t.Fatalf("payload lost: %v", body)
	}
	if q.args[2] != "dedup-1" {
		t.Fatalf("arg2 (dedup) = %v, want dedup-1", q.args[2])
	}
}

func TestEnqueueStructPayload(t *testing.T) {
	q := &fakeQuerier{tag: pgconn.NewCommandTag("INSERT 0 1")}
	type P struct {
		DocumentID string `json:"document_id"`
	}
	if err := Enqueue(context.Background(), q, KindExtract, P{DocumentID: "x"}, ""); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Empty dedup key passes through (SQL NULLIF turns it into NULL).
	if q.args[2] != "" {
		t.Fatalf("empty dedup must pass through, got %v", q.args[2])
	}
}

func TestEnqueueMarshalError(t *testing.T) {
	q := &fakeQuerier{}
	err := Enqueue(context.Background(), q, KindOCR, map[string]any{"fn": func() {}}, "d")
	if err == nil || !strings.Contains(err.Error(), "queue: marshal payload") {
		t.Fatalf("want marshal error, got %v", err)
	}
	if q.sql != "" {
		t.Fatal("marshal failure must not reach Exec")
	}
}

func TestEnqueueExecError(t *testing.T) {
	boom := errors.New("db down")
	q := &fakeQuerier{err: boom}
	if err := Enqueue(context.Background(), q, KindOCR, map[string]string{}, "d"); !errors.Is(err, boom) {
		t.Fatalf("want %v, got %v", boom, err)
	}
}

func TestEnqueueObservesOnlyOnInsert(t *testing.T) {
	tests := []struct {
		name       string
		tag        pgconn.CommandTag
		wantCalled bool
	}{
		{name: "insert fires hook", tag: pgconn.NewCommandTag("INSERT 0 1"), wantCalled: true},
		{name: "dedup no-op skips hook", tag: pgconn.NewCommandTag("INSERT 0 0"), wantCalled: false},
		{name: "zero tag skips hook", tag: pgconn.CommandTag{}, wantCalled: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restore := SetHooks(Hooks{Enqueued: func(string) {}})
			defer restore()
			var got string
			restore2 := SetHooks(Hooks{Enqueued: func(kind string) { got = kind }})
			defer restore2()
			q := &fakeQuerier{tag: tt.tag}
			if err := Enqueue(context.Background(), q, KindClassify, map[string]string{}, "d"); err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			if tt.wantCalled && got != string(KindClassify) {
				t.Fatalf("hook got %q, want %q", got, KindClassify)
			}
			if !tt.wantCalled && got != "" {
				t.Fatalf("hook must not fire on no-op, got %q", got)
			}
		})
	}
}

// --- Complete ---

func TestCompleteSQLAndJobID(t *testing.T) {
	tx := &fakeTx{}
	if err := Complete(context.Background(), tx, 42); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if tx.calls != 1 {
		t.Fatalf("Exec calls = %d, want 1", tx.calls)
	}
	if !strings.Contains(tx.sql, "UPDATE jobs") || !strings.Contains(tx.sql, "'done'") {
		t.Fatalf("unexpected SQL: %q", tx.sql)
	}
	if len(tx.args) != 1 || tx.args[0] != int64(42) {
		t.Fatalf("args = %v, want [42]", tx.args)
	}
}

func TestCompleteExecError(t *testing.T) {
	boom := errors.New("tx broken")
	tx := &fakeTx{err: boom}
	if err := Complete(context.Background(), tx, 1); !errors.Is(err, boom) {
		t.Fatalf("want boom, got %v", err)
	}
}
