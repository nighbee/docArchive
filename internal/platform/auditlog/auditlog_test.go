package auditlog

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/platform/postgres"
)

type fakeTx struct{ committed, rolledBack int }

func (*fakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (*fakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (*fakeTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (f *fakeTx) Commit(context.Context) error {
	f.committed++
	return nil
}
func (f *fakeTx) Rollback(context.Context) error {
	f.rolledBack++
	return nil
}

type fakeBeginner struct {
	tx    *fakeTx
	err   error
	calls int
}

func (f *fakeBeginner) Begin(context.Context) (postgres.Tx, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.tx, nil
}

func TestRecordNilWriteIsNoop(t *testing.T) {
	pool := &fakeBeginner{tx: &fakeTx{}}
	if err := Record(context.Background(), pool, nil, "a", "e", "id", nil); err != nil {
		t.Fatalf("nil write must be a no-op, got %v", err)
	}
	if pool.calls != 0 {
		t.Fatalf("nil write must not open a tx (begin calls = %d)", pool.calls)
	}
}

func TestRecordWritesWithCallerAndCommits(t *testing.T) {
	actor := uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	tx := &fakeTx{}
	pool := &fakeBeginner{tx: tx}
	var gotActor *uuid.UUID
	var gotAction, gotEntity, gotID string
	write := func(_ context.Context, got postgres.Tx, a *uuid.UUID, action, entity, entityID string, _ map[string]any) error {
		if got != tx {
			t.Fatal("write must receive the tx opened by Record")
		}
		gotActor, gotAction, gotEntity, gotID = a, action, entity, entityID
		return nil
	}
	if err := Record(ctx, pool, write, "webhook.delete", "webhook", "w-1", nil); err != nil {
		t.Fatalf("record: %v", err)
	}
	if gotActor == nil || *gotActor != actor || gotAction != "webhook.delete" || gotEntity != "webhook" || gotID != "w-1" {
		t.Fatalf("write got actor=%v action=%s entity=%s id=%s", gotActor, gotAction, gotEntity, gotID)
	}
	if tx.committed != 1 {
		t.Fatalf("commits = %d, want 1", tx.committed)
	}
}

func TestRecordWriteErrorRollsBack(t *testing.T) {
	tx := &fakeTx{}
	pool := &fakeBeginner{tx: tx}
	write := func(context.Context, postgres.Tx, *uuid.UUID, string, string, string, map[string]any) error {
		return errors.New("boom")
	}
	if err := Record(context.Background(), pool, write, "a", "e", "id", nil); err == nil {
		t.Fatal("write error must surface")
	}
	if tx.committed != 0 {
		t.Fatalf("commits = %d, want 0 on write error", tx.committed)
	}
}

func TestRecordBeginErrorSurfaces(t *testing.T) {
	pool := &fakeBeginner{err: errors.New("no db")}
	write := func(context.Context, postgres.Tx, *uuid.UUID, string, string, string, map[string]any) error {
		t.Fatal("write must not run without a tx")
		return nil
	}
	if err := Record(context.Background(), pool, write, "a", "e", "id", nil); err == nil {
		t.Fatal("begin error must surface")
	}
}
