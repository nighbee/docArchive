// Package application tests the batch use cases with an in-memory repo
// (no Docker, no pgxpool). Pool-backed paths (PatchDocument, Reprocess)
// need a concrete *pgxpool.Pool, so only their unwired guards are covered
// here; the transactions themselves are covered by component tests.
package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
)

// --- fake (usecase-layer BatchRepository port, in-memory) ---

type fakeBatchRepo struct {
	batches     map[uuid.UUID]*domain.Batch
	byStatus    map[uuid.UUID]map[string]int
	byStatusErr error
	getErr      error
	createErr   error
	listErr     error
	listOut     []domain.Batch
	gotStatus   string
	gotLimit    int
	createCalls int
}

func newFakeBatchRepo() *fakeBatchRepo {
	return &fakeBatchRepo{
		batches:  map[uuid.UUID]*domain.Batch{},
		byStatus: map[uuid.UUID]map[string]int{},
	}
}

func (f *fakeBatchRepo) Create(_ context.Context, b *domain.Batch) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *b
	f.batches[b.ID] = &cp
	f.createCalls++
	return nil
}

func (f *fakeBatchRepo) Get(_ context.Context, id uuid.UUID) (*domain.Batch, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	b, ok := f.batches[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *b
	return &cp, nil
}

func (f *fakeBatchRepo) CountDocumentsByStatus(_ context.Context, id uuid.UUID) (map[string]int, error) {
	if f.byStatusErr != nil {
		return nil, f.byStatusErr
	}
	out := map[string]int{}
	for k, v := range f.byStatus[id] {
		out[k] = v
	}
	return out, nil
}

func (f *fakeBatchRepo) List(_ context.Context, status string, limit int) ([]domain.Batch, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	f.gotStatus, f.gotLimit = status, limit
	return append([]domain.Batch(nil), f.listOut...), nil
}

func (f *fakeBatchRepo) Close(_ context.Context, id uuid.UUID) error {
	b, ok := f.batches[id]
	if !ok {
		return kernel.ErrNotFound
	}
	return b.Close()
}

// --- CreateBatch ---

func TestCreateBatch(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	schemaID := uuid.New()

	tests := []struct {
		name string
		in   CreateBatchInput
		code kernel.ErrorCode // "" = success
	}{
		{name: "ok defaults grouping", in: CreateBatchInput{Name: "Q1 intake", Tags: []string{"urgent"}, ActorID: &actor}},
		{name: "ok explicit grouping + schema", in: CreateBatchInput{Name: "folders", Grouping: domain.GroupByFolder, SchemaID: &schemaID}},
		{name: "empty name 422", in: CreateBatchInput{Name: "   "}, code: kernel.CodeValidationFailed},
		{name: "bad grouping 422", in: CreateBatchInput{Name: "x", Grouping: "by_magic"}, code: kernel.CodeValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeBatchRepo()
			svc := NewService(repo)
			got, err := svc.CreateBatch(ctx, tt.in)
			if tt.code != "" {
				if err == nil {
					t.Fatal("want error")
				}
				if code := kernel.CodeOf(err); code != tt.code {
					t.Fatalf("code = %q, want %q (%v)", code, tt.code, err)
				}
				if repo.createCalls != 0 {
					t.Fatalf("repo.Create calls = %d, want 0 on validation failure", repo.createCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.ID == uuid.Nil || got.Status != domain.BatchOpen {
				t.Fatalf("bad batch: %+v", got)
			}
			if _, ok := repo.batches[got.ID]; !ok {
				t.Fatal("batch not persisted in repo")
			}
		})
	}
}

func TestCreateBatchRepoErrorPassthrough(t *testing.T) {
	repo := newFakeBatchRepo()
	boom := errors.New("db down")
	repo.createErr = boom
	svc := NewService(repo)
	if _, err := svc.CreateBatch(context.Background(), CreateBatchInput{Name: "ok"}); !errors.Is(err, boom) {
		t.Fatalf("want repo error passthrough, got %v", err)
	}
}

// --- GetBatch ---

func TestGetBatchAggregates(t *testing.T) {
	ctx := context.Background()
	repo := newFakeBatchRepo()
	svc := NewService(repo)
	id := uuid.New()
	repo.batches[id] = &domain.Batch{ID: id, Name: "b", Status: domain.BatchOpen}
	repo.byStatus[id] = map[string]int{"uploaded": 2, "ocr_done": 3}

	got, err := svc.GetBatch(ctx, id)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Batch == nil || got.Batch.ID != id {
		t.Fatalf("wrong batch: %+v", got)
	}
	if got.DocumentsTotal != 5 {
		t.Fatalf("total = %d, want 5", got.DocumentsTotal)
	}
	if got.ByStatus["uploaded"] != 2 || got.ByStatus["ocr_done"] != 3 || len(got.ByStatus) != 2 {
		t.Fatalf("byStatus = %v", got.ByStatus)
	}
}

func TestGetBatchErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("missing batch 404", func(t *testing.T) {
		svc := NewService(newFakeBatchRepo())
		if _, err := svc.GetBatch(ctx, uuid.New()); kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want not_found, got %v", err)
		}
	})
	t.Run("count error passthrough", func(t *testing.T) {
		repo := newFakeBatchRepo()
		id := uuid.New()
		repo.batches[id] = &domain.Batch{ID: id, Name: "b"}
		boom := errors.New("count failed")
		repo.byStatusErr = boom
		svc := NewService(repo)
		if _, err := svc.GetBatch(ctx, id); !errors.Is(err, boom) {
			t.Fatalf("want count error passthrough, got %v", err)
		}
	})
}

// --- ListBatches ---

func TestListBatchesPassthrough(t *testing.T) {
	ctx := context.Background()
	repo := newFakeBatchRepo()
	repo.listOut = []domain.Batch{{ID: uuid.New(), Name: "a"}, {ID: uuid.New(), Name: "b"}}
	svc := NewService(repo)

	got, err := svc.ListBatches(ctx, "open", 25)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("batches = %d, want 2", len(got))
	}
	if repo.gotStatus != "open" || repo.gotLimit != 25 {
		t.Fatalf("repo got status=%q limit=%d, want open/25", repo.gotStatus, repo.gotLimit)
	}
}

func TestListBatchesRepoError(t *testing.T) {
	repo := newFakeBatchRepo()
	boom := errors.New("db down")
	repo.listErr = boom
	svc := NewService(repo)
	if _, err := svc.ListBatches(context.Background(), "", 10); !errors.Is(err, boom) {
		t.Fatalf("want repo error passthrough, got %v", err)
	}
}

// --- pool-backed guards (no *pgxpool.Pool in unit tests) ---

func TestPatchDocumentUnwired(t *testing.T) {
	svc := NewService(newFakeBatchRepo()) // docs + pool nil
	if _, err := svc.PatchDocument(context.Background(), uuid.New(), 1, "contract", nil); kernel.CodeOf(err) != kernel.CodeInternalError {
		t.Fatalf("want internal_error for unwired store, got %v", err)
	}
}

func TestReprocessUnwired(t *testing.T) {
	svc := NewService(newFakeBatchRepo()) // docs + pool nil
	if _, err := svc.Reprocess(context.Background(), uuid.New(), "ocr"); kernel.CodeOf(err) != kernel.CodeInternalError {
		t.Fatalf("want internal_error for unwired store, got %v", err)
	}
}
