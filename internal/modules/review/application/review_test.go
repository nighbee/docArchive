// Package application tests the review Service validation-only paths with a
// fake ReviewRepository (in-memory, no Docker) plus a fake TxBeginner.
package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/postgres"
)

type fakeReviewTx struct {
	postgres.Tx
	committed  bool
	rolledBack bool
}

func (f *fakeReviewTx) Commit(_ context.Context) error   { f.committed = true; return nil }
func (f *fakeReviewTx) Rollback(_ context.Context) error { f.rolledBack = true; return nil }
func (f *fakeReviewTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag(""), nil
}

type fakeReviewPool struct {
	txs []*fakeReviewTx
}

func (f *fakeReviewPool) Begin(_ context.Context) (postgres.Tx, error) {
	tx := &fakeReviewTx{}
	f.txs = append(f.txs, tx)
	return tx, nil
}

type fakeReviewRepo struct {
	tasks       map[uuid.UUID]TaskDetail
	extractions map[uuid.UUID]*domain.ExtractionSnapshot
	listOut     []domain.Task
	listCounts  domain.Counts
	approved    []uuid.UUID
}

func (f *fakeReviewRepo) List(_ context.Context, fl ListFilter) ([]domain.Task, domain.Counts, string, error) {
	return append([]domain.Task(nil), f.listOut...), f.listCounts, "", nil
}

func (f *fakeReviewRepo) Get(_ context.Context, id uuid.UUID) (*TaskDetail, error) {
	d, ok := f.tasks[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := d
	return &cp, nil
}

func (f *fakeReviewRepo) Claim(_ context.Context, _ DB, id, userID uuid.UUID, now time.Time) (*domain.Task, error) {
	d, ok := f.tasks[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	if err := d.Task.Claim(userID, now); err != nil {
		return nil, err
	}
	f.tasks[id] = d
	cp := d.Task
	return &cp, nil
}

func (f *fakeReviewRepo) Touch(_ context.Context, _ DB, t *domain.Task) error { return nil }

func (f *fakeReviewRepo) Save(_ context.Context, _ DB, t *domain.Task) error {
	for id, d := range f.tasks {
		if d.Task.ID == t.ID {
			d.Task = *t
			f.tasks[id] = d
		}
	}
	return nil
}

func (f *fakeReviewRepo) GetExtraction(_ context.Context, _ DB, id uuid.UUID) (*domain.ExtractionSnapshot, error) {
	e, ok := f.extractions[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *e
	cp.Fields = map[string]domain.FieldValue{}
	for k, v := range e.Fields {
		cp.Fields[k] = v
	}
	return &cp, nil
}

func (f *fakeReviewRepo) SaveExtraction(_ context.Context, _ DB, e *domain.ExtractionSnapshot, _ uuid.UUID) error {
	f.extractions[e.ID] = e
	return nil
}

func (f *fakeReviewRepo) RecordCorrections(_ context.Context, _ DB, _ uuid.UUID, _ []domain.FieldCorrection) error {
	return nil
}

func (f *fakeReviewRepo) Approve(_ context.Context, _ DB, t *domain.Task) error {
	f.approved = append(f.approved, t.ID)
	return nil
}

func newReviewHarness() (*Service, *fakeReviewRepo, *fakeReviewPool) {
	repo := &fakeReviewRepo{tasks: map[uuid.UUID]TaskDetail{}, extractions: map[uuid.UUID]*domain.ExtractionSnapshot{}}
	pool := &fakeReviewPool{}
	return NewService(repo, pool, nil, nil, nil), repo, pool
}

func extractionWith(required []string, fields map[string]domain.FieldValue) *domain.ExtractionSnapshot {
	return &domain.ExtractionSnapshot{
		ID: uuid.New(), DocumentID: uuid.New(),
		Fields: fields, Status: "extracted", Version: 3, RequiredFields: required,
	}
}

func TestReviewListValidation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newReviewHarness()
	if _, _, _, err := svc.List(ctx, ListFilter{Status: "bogus"}); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf("bad status must be 400, got %v", err)
	}
	if _, _, _, err := svc.List(ctx, ListFilter{Assignee: "not-a-uuid"}); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf("bad assignee must be 400, got %v", err)
	}
	// Lease expiry is lazy: claimed rows past lease read back as open.
	expired := time.Now().Add(-time.Hour)
	repo := &fakeReviewRepo{tasks: map[uuid.UUID]TaskDetail{}, extractions: map[uuid.UUID]*domain.ExtractionSnapshot{}}
	repo.listOut = []domain.Task{{ID: uuid.New(), Status: domain.StatusClaimed, LeaseExpiresAt: &expired}}
	svc2 := NewService(repo, &fakeReviewPool{}, nil, nil, nil)
	tasks, _, _, err := svc2.List(ctx, ListFilter{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Status != domain.StatusOpen {
		t.Fatalf("expired lease must release to open, got %+v", tasks)
	}
	if tasks[0].AssigneeID != nil {
		t.Fatalf("released task must drop assignee")
	}
}

func TestReviewCorrectFieldsValidationOnly(t *testing.T) {
	ctx := context.Background()
	t.Run("empty fields rejected", func(t *testing.T) {
		svc, _, _ := newReviewHarness()
		_, err := svc.CorrectFields(ctx, CorrectInput{ExtractionID: uuid.New()})
		if kernel.CodeOf(err) != kernel.CodeValidationFailed {
			t.Fatalf("want validation_failed, got %v", err)
		}
	})
	t.Run("invalid field value rejected", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		ex := extractionWith(nil, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		_, err := svc.CorrectFields(ctx, CorrectInput{
			ExtractionID: ex.ID, IfMatch: ex.Version, ActorID: uuid.New(),
			Fields: map[string]CorrectField{"applicant_bin": {Value: "123"}},
		})
		if kernel.CodeOf(err) != kernel.CodeValidationFailed {
			t.Fatalf("bad BIN must be validation_failed, got %v", err)
		}
	})
	t.Run("version mismatch 412", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		ex := extractionWith(nil, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		_, err := svc.CorrectFields(ctx, CorrectInput{
			ExtractionID: ex.ID, IfMatch: ex.Version + 1, ActorID: uuid.New(),
			Fields: map[string]CorrectField{"case_number": {Value: "A-1"}},
		})
		if kernel.CodeOf(err) != kernel.CodePreconditionFailed {
			t.Fatalf("want precondition_failed, got %v", err)
		}
	})
	t.Run("happy path bumps version", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		ex := extractionWith(nil, map[string]domain.FieldValue{"case_number": {Value: "A-0", Confidence: 0.5}})
		repo.extractions[ex.ID] = ex
		updated, err := svc.CorrectFields(ctx, CorrectInput{
			ExtractionID: ex.ID, IfMatch: ex.Version, ActorID: uuid.New(),
			Fields: map[string]CorrectField{"case_number": {Value: "A-1"}},
		})
		if err != nil {
			t.Fatalf("CorrectFields: %v", err)
		}
		if updated.Version != 4 {
			t.Fatalf("version = %d, want 4", updated.Version)
		}
		if updated.Fields["case_number"].Confidence != 1.0 || updated.Fields["case_number"].Status != "corrected" {
			t.Fatalf("corrected field wrong: %+v", updated.Fields["case_number"])
		}
	})
}

func TestReviewApproveValidationOnly(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	now := time.Now()
	lease := now.Add(time.Hour)
	claimedBy := func(owner uuid.UUID) domain.Task {
		return domain.Task{ID: uuid.New(), Status: domain.StatusClaimed, AssigneeID: &owner, ClaimedAt: &now, LeaseExpiresAt: &lease}
	}
	t.Run("missing required blocks approve", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		task := claimedBy(actor)
		taskID := task.ID
		ex := extractionWith([]string{"case_number"}, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		repo.tasks[taskID] = TaskDetail{
			Task:         task,
			ExtractionID: ex.ID, DocumentID: ex.DocumentID,
		}
		_, _, err := svc.Approve(ctx, ApproveInput{TaskID: taskID, ActorID: actor})
		if kernel.CodeOf(err) != kernel.CodeRequiredFieldsMissing {
			t.Fatalf("want required_fields_missing, got %v", err)
		}
	})
	t.Run("missing_ok accepts absent fields", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		task := claimedBy(actor)
		taskID := task.ID
		ex := extractionWith([]string{"case_number"}, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		repo.tasks[taskID] = TaskDetail{
			Task:         task,
			ExtractionID: ex.ID, DocumentID: ex.DocumentID,
		}
		done, _, err := svc.Approve(ctx, ApproveInput{TaskID: taskID, ActorID: actor, MissingOK: []string{"case_number"}})
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if done.Status != domain.StatusDone {
			t.Fatalf("status = %q, want done", done.Status)
		}
		if len(repo.approved) != 1 {
			t.Fatalf("repo.Approve not called")
		}
	})
	t.Run("unclaimed task rejected", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		taskID := uuid.New()
		ex := extractionWith(nil, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		repo.tasks[taskID] = TaskDetail{
			Task:         domain.Task{ID: taskID, Status: domain.StatusOpen},
			ExtractionID: ex.ID, DocumentID: ex.DocumentID,
		}
		if _, _, err := svc.Approve(ctx, ApproveInput{TaskID: taskID, ActorID: actor}); kernel.CodeOf(err) != kernel.CodeInvalidState {
			t.Fatalf("want invalid_state for open task, got %v", err)
		}
	})
	t.Run("other operator rejected", func(t *testing.T) {
		svc, repo, _ := newReviewHarness()
		other := uuid.New()
		task := claimedBy(other)
		taskID := task.ID
		ex := extractionWith(nil, map[string]domain.FieldValue{})
		repo.extractions[ex.ID] = ex
		repo.tasks[taskID] = TaskDetail{
			Task:         task,
			ExtractionID: ex.ID, DocumentID: ex.DocumentID,
		}
		if _, _, err := svc.Approve(ctx, ApproveInput{TaskID: taskID, ActorID: actor}); kernel.CodeOf(err) != kernel.CodeTaskNotClaimedByYou {
			t.Fatalf("want task_not_claimed_by_you, got %v", err)
		}
	})
}
