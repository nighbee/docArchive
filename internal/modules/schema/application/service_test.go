// Package application tests the schema use cases with in-memory fakes
// (no Docker, no pgxpool). The package exposes no update/delete methods,
// so immutability is asserted by construction: only Create/List/Activate
// exist; activation reprocess modes are covered here end to end.
package application

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/domain"
)

// --- fakes (usecase-layer ports, in-memory) ---

type fakeSchemaRepo struct {
	maxV      int
	maxErr    error
	maxAsk    string
	created   []*domain.Schema
	createErr error
	activate  *domain.Schema
	actErr    error
	actAsk    uuid.UUID
	listOut   []domain.Schema
	listErr   error
	gotLimit  int
}

func (f *fakeSchemaRepo) MaxVersion(_ context.Context, name string) (int, error) {
	f.maxAsk = name
	if f.maxErr != nil {
		return 0, f.maxErr
	}
	return f.maxV, nil
}

func (f *fakeSchemaRepo) Create(_ context.Context, s *domain.Schema) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, s)
	return nil
}

func (f *fakeSchemaRepo) Get(context.Context, uuid.UUID) (*domain.Schema, error) {
	return nil, kernel.ErrNotFound
}

func (f *fakeSchemaRepo) List(_ context.Context, limit int) ([]domain.Schema, error) {
	f.gotLimit = limit
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]domain.Schema(nil), f.listOut...), nil
}

func (f *fakeSchemaRepo) Activate(_ context.Context, id uuid.UUID) (*domain.Schema, error) {
	f.actAsk = id
	if f.actErr != nil {
		return nil, f.actErr
	}
	return f.activate, nil
}

type fakePlanner struct {
	docs []uuid.UUID
	err  error
	mode domain.ReprocessMode
	id   uuid.UUID
}

func (f *fakePlanner) PlanReprocess(_ context.Context, id uuid.UUID, mode domain.ReprocessMode) ([]uuid.UUID, error) {
	f.id, f.mode = id, mode
	if f.err != nil {
		return nil, f.err
	}
	return append([]uuid.UUID(nil), f.docs...), nil
}

type fakeEnqueuer struct {
	n      int
	err    error
	docs   []uuid.UUID
	schema uuid.UUID
	calls  int
}

func (f *fakeEnqueuer) EnqueueExtracts(_ context.Context, docs []uuid.UUID, schemaID uuid.UUID) (int, error) {
	f.calls++
	f.docs, f.schema = docs, schemaID
	if f.err != nil {
		return 0, f.err
	}
	return f.n, nil
}

func validInput(name string) domain.NewSchemaInput {
	return domain.NewSchemaInput{
		Name:           name,
		JSONSchema:     SchemaJSON(`{"type":"object","properties":{"applicant":{"type":"string"}}}`),
		RequiredFields: []string{"applicant"},
		DocTypes:       []string{"contract"},
	}
}

// --- Create ---

func TestSchemaCreateVersionIncrement(t *testing.T) {
	ctx := context.Background()
	repo := &fakeSchemaRepo{maxV: 2}
	svc := NewService(repo, nil, nil)
	got, err := svc.Create(ctx, validInput("force-majeure"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Version != 3 {
		t.Fatalf("version = %d, want max+1 = 3", got.Version)
	}
	if repo.maxAsk != "force-majeure" {
		t.Fatalf("MaxVersion asked for %q", repo.maxAsk)
	}
	if len(repo.created) != 1 || repo.created[0].Version != 3 {
		t.Fatalf("created = %+v", repo.created)
	}
	if got.ConfidenceThreshold != domain.DefaultConfidenceThreshold {
		t.Fatalf("threshold = %v, want default %v", got.ConfidenceThreshold, domain.DefaultConfidenceThreshold)
	}
}

func TestSchemaCreateValidation(t *testing.T) {
	ctx := context.Background()
	bad := validInput("")
	bad.JSONSchema = SchemaJSON(`{"type":"object"}`) // applicant not declared
	repo := &fakeSchemaRepo{}
	svc := NewService(repo, nil, nil)
	if _, err := svc.Create(ctx, bad); kernel.CodeOf(err) != kernel.CodeValidationFailed {
		t.Fatalf("want validation_failed, got %v", err)
	}
	if len(repo.created) != 0 {
		t.Fatal("invalid schema must not be persisted")
	}
}

func TestSchemaCreateErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("max version error", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{maxErr: errors.New("db down")}, nil, nil)
		if _, err := svc.Create(ctx, validInput("x")); err == nil {
			t.Fatal("want max version error")
		}
	})
	t.Run("persist error", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{createErr: errors.New("db down")}, nil, nil)
		if _, err := svc.Create(ctx, validInput("x")); err == nil {
			t.Fatal("want persist error")
		}
	})
}

func TestSchemaJSONHelper(t *testing.T) {
	raw := SchemaJSON(`{"a":1}`)
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil || v["a"] != float64(1) {
		t.Fatalf("SchemaJSON must be valid JSON: %v", raw)
	}
}

// --- List ---

func TestSchemaList(t *testing.T) {
	ctx := context.Background()
	t.Run("passthrough + clamp", func(t *testing.T) {
		repo := &fakeSchemaRepo{listOut: []domain.Schema{{Version: 2}, {Version: 1}}}
		svc := NewService(repo, nil, nil)
		got, err := svc.List(ctx, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 || repo.gotLimit != kernel.DefaultPageLimit {
			t.Fatalf("got %+v limit %d", got, repo.gotLimit)
		}
	})
	t.Run("nil becomes empty", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{}, nil, nil)
		got, err := svc.List(ctx, 10)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("nil repo output must become empty slice, got %#v", got)
		}
	})
	t.Run("repo error wrapped", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{listErr: errors.New("db down")}, nil, nil)
		if _, err := svc.List(ctx, 10); err == nil {
			t.Fatal("want repo error")
		}
	})
}

// --- Activate ---

func TestActivateNoneSkipsPlanner(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	sch := &domain.Schema{ID: id, Name: "fm", Version: 2}
	repo := &fakeSchemaRepo{activate: sch}
	planner := &fakePlanner{}
	enq := &fakeEnqueuer{}
	svc := NewService(repo, planner, enq)

	got, n, err := svc.Activate(ctx, id, domain.ReprocessNone)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != sch || n != 0 {
		t.Fatalf("got %+v n=%d, want schema + 0 jobs", got, n)
	}
	if repo.actAsk != id {
		t.Fatalf("Activate asked for %v", repo.actAsk)
	}
	if len(planner.docs) != 0 && planner.mode != "" {
		t.Fatal("mode=none must not plan")
	}
	if enq.calls != 0 {
		t.Fatalf("mode=none must not enqueue (calls = %d)", enq.calls)
	}
}

func TestActivateReprocessModes(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	sch := &domain.Schema{ID: id, Name: "fm", Version: 3}
	docIDs := []uuid.UUID{uuid.New(), uuid.New()}
	tests := []struct {
		name string
		mode domain.ReprocessMode
	}{
		{name: "missing_only", mode: domain.ReprocessMissingOnly},
		{name: "all", mode: domain.ReprocessAll},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeSchemaRepo{activate: sch}
			planner := &fakePlanner{docs: docIDs}
			enq := &fakeEnqueuer{n: len(docIDs)}
			svc := NewService(repo, planner, enq)
			_, n, err := svc.Activate(ctx, id, tt.mode)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if n != len(docIDs) {
				t.Fatalf("jobs = %d, want %d", n, len(docIDs))
			}
			if planner.mode != tt.mode || planner.id != id {
				t.Fatalf("planner got id=%v mode=%q", planner.id, planner.mode)
			}
			if len(enq.docs) != len(docIDs) || enq.schema != id {
				t.Fatalf("enqueuer got docs=%v schema=%v", enq.docs, enq.schema)
			}
		})
	}
}

func TestActivateEmptyPlanNoEnqueue(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	svc := NewService(
		&fakeSchemaRepo{activate: &domain.Schema{ID: id}},
		&fakePlanner{docs: nil},
		&fakeEnqueuer{},
	)
	got, n, err := svc.Activate(ctx, id, domain.ReprocessAll)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 || got == nil {
		t.Fatalf("empty plan must return schema + 0 jobs, got %+v n=%d", got, n)
	}
}

func TestActivateErrors(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	t.Run("repo activate error", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{actErr: kernel.ErrNotFound}, nil, nil)
		if _, _, err := svc.Activate(ctx, id, domain.ReprocessNone); kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want not_found, got %v", err)
		}
	})
	t.Run("planner error", func(t *testing.T) {
		svc := NewService(
			&fakeSchemaRepo{activate: &domain.Schema{ID: id}},
			&fakePlanner{err: errors.New("plan down")},
			&fakeEnqueuer{},
		)
		if _, _, err := svc.Activate(ctx, id, domain.ReprocessAll); err == nil {
			t.Fatal("want planner error")
		}
	})
	t.Run("enqueue error", func(t *testing.T) {
		svc := NewService(
			&fakeSchemaRepo{activate: &domain.Schema{ID: id}},
			&fakePlanner{docs: []uuid.UUID{uuid.New()}},
			&fakeEnqueuer{err: errors.New("queue down")},
		)
		if _, _, err := svc.Activate(ctx, id, domain.ReprocessAll); err == nil {
			t.Fatal("want enqueue error")
		}
	})
	t.Run("missing planner 500", func(t *testing.T) {
		svc := NewService(&fakeSchemaRepo{activate: &domain.Schema{ID: id}}, nil, nil)
		if _, _, err := svc.Activate(ctx, id, domain.ReprocessAll); kernel.CodeOf(err) != kernel.CodeInternalError {
			t.Fatalf("want internal_error, got %v", err)
		}
	})
}

// --- CreatedBy ---

func TestCreatedBy(t *testing.T) {
	if CreatedBy(uuid.Nil) != nil {
		t.Fatal("nil actor must yield no creator")
	}
	actor := uuid.New()
	got := CreatedBy(actor)
	if got == nil || *got != actor {
		t.Fatalf("creator = %v, want %v", got, actor)
	}
}

// --- ParseReprocessMode ---

func TestParseReprocessMode(t *testing.T) {
	tests := []struct {
		raw     string
		want    domain.ReprocessMode
		wantErr bool
	}{
		{raw: "", want: domain.ReprocessNone},
		{raw: "none", want: domain.ReprocessNone},
		{raw: "missing_only", want: domain.ReprocessMissingOnly},
		{raw: "all", want: domain.ReprocessAll},
		{raw: "everything", wantErr: true},
	}
	for _, tt := range tests {
		t.Run("raw="+tt.raw, func(t *testing.T) {
			got, err := domain.ParseReprocessMode(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("mode = %q, want %q", got, tt.want)
			}
		})
	}
}
