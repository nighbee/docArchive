// Package application tests the audit Service passthrough with an
// in-memory store: Write forwards the entry untouched, List forwards the
// filter and the store's page.
package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/modules/audit/domain"
	"docarchive/internal/platform/postgres"
)

type fakeAuditStore struct {
	appended []domain.Entry
	appErr   error
	listOut  []domain.Entry
	listNext string
	listErr  error
	got      domain.Filter
}

// Compile-time guard: the fake must satisfy the Store port.
var _ Store = (*fakeAuditStore)(nil)

func (f *fakeAuditStore) Append(_ context.Context, _ postgres.Querier, e domain.Entry) error {
	if f.appErr != nil {
		return f.appErr
	}
	f.appended = append(f.appended, e)
	return nil
}

func (f *fakeAuditStore) List(_ context.Context, flt domain.Filter) ([]domain.Entry, string, error) {
	f.got = flt
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	return append([]domain.Entry(nil), f.listOut...), f.listNext, nil
}

func TestAuditWritePassthrough(t *testing.T) {
	ctx := context.Background()
	store := &fakeAuditStore{}
	svc := NewService(store)
	actor := uuid.New()
	diff := map[string]any{"status": map[string]any{"new": "done"}}

	// pgx.Tx satisfies postgres.Querier, so a nil tx exercises the
	// passthrough without any database.
	var tx pgx.Tx
	if err := svc.Write(ctx, tx, &actor, "review_task.approve", "review_task", "task-1", diff); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.appended) != 1 {
		t.Fatalf("appended = %d, want 1", len(store.appended))
	}
	got := store.appended[0]
	if got.Action != "review_task.approve" || got.Entity != "review_task" || got.EntityID != "task-1" {
		t.Fatalf("entry mangled: %+v", got)
	}
	if got.ActorID == nil || *got.ActorID != actor {
		t.Fatalf("actor = %v, want %v", got.ActorID, actor)
	}
	if got.Diff["status"] == nil {
		t.Fatalf("diff dropped: %v", got.Diff)
	}
}

func TestAuditWriteNilActor(t *testing.T) {
	store := &fakeAuditStore{}
	svc := NewService(store)
	var tx pgx.Tx
	if err := svc.Write(context.Background(), tx, nil, "login", "session", "s-1", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.appended) != 1 || store.appended[0].ActorID != nil {
		t.Fatalf("nil actor must persist as nil: %+v", store.appended)
	}
}

func TestAuditWriteError(t *testing.T) {
	store := &fakeAuditStore{appErr: errors.New("store down")}
	svc := NewService(store)
	var tx pgx.Tx
	if err := svc.Write(context.Background(), tx, nil, "a", "e", "1", nil); !errors.Is(err, store.appErr) {
		t.Fatalf("want store error passthrough, got %v", err)
	}
}

func TestAuditListPassthrough(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	flt := domain.Filter{ActorID: &actor, Action: "case.correct", Limit: 10}
	store := &fakeAuditStore{
		listOut:  []domain.Entry{{ID: 1, Action: "case.correct"}, {ID: 2, Action: "case.correct"}},
		listNext: "cursor-2",
	}
	svc := NewService(store)
	got, next, err := svc.List(ctx, flt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || next != "cursor-2" {
		t.Fatalf("got %+v next %q", got, next)
	}
	if store.got.Action != "case.correct" || store.got.Limit != 10 {
		t.Fatalf("filter mangled: %+v", store.got)
	}
	if store.got.ActorID == nil || *store.got.ActorID != actor {
		t.Fatalf("actor filter dropped: %+v", store.got)
	}
}

func TestAuditListError(t *testing.T) {
	store := &fakeAuditStore{listErr: errors.New("store down")}
	svc := NewService(store)
	if _, _, err := svc.List(context.Background(), domain.Filter{}); !errors.Is(err, store.listErr) {
		t.Fatalf("want store error passthrough, got %v", err)
	}
}
