// Package application tests the review Service transaction branches not
// covered in review_test.go: Claim/Release happy paths, pool wiring guards,
// Approve lease-expiry + case-refresher + statsBus integration, and the
// SweepExpiredClaims backstop. Fakes are self-contained in this file.
package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/postgres"
)

// --- fakes (usecase-layer ports, in-memory) ---

type branchReviewTx struct {
	postgres.Tx
	committed int
	commitErr error
}

func (f *branchReviewTx) Commit(context.Context) error {
	f.committed++
	return f.commitErr
}

func (f *branchReviewTx) Rollback(context.Context) error { return nil }

func (f *branchReviewTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag(""), nil
}

type branchReviewPool struct {
	tx         *branchReviewTx
	beginErr   error
	beginCalls int
}

func (f *branchReviewPool) Begin(context.Context) (postgres.Tx, error) {
	f.beginCalls++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return f.tx, nil
}

type branchReviewRepo struct {
	detail     *TaskDetail
	getErr     error
	claimOut   *domain.Task
	claimErr   error
	claimAsk   uuid.UUID
	saved      []*domain.Task
	saveErr    error
	snap       *domain.ExtractionSnapshot
	snapErr    error
	approveN   int
	approveOut *domain.Task
	approveErr error
	sweepN     int64
	sweepErr   error
}

func (f *branchReviewRepo) List(context.Context, ListFilter) ([]domain.Task, domain.Counts, string, error) {
	return nil, domain.Counts{}, "", nil
}

func (f *branchReviewRepo) Get(_ context.Context, id uuid.UUID) (*TaskDetail, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.detail == nil {
		return nil, kernel.ErrNotFound
	}
	cp := *f.detail
	return &cp, nil
}

func (f *branchReviewRepo) Claim(_ context.Context, _ DB, id, userID uuid.UUID, _ time.Time) (*domain.Task, error) {
	f.claimAsk = id
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	return f.claimOut, nil
}

func (f *branchReviewRepo) Save(_ context.Context, _ DB, t *domain.Task) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = append(f.saved, t)
	return nil
}

func (f *branchReviewRepo) GetExtraction(context.Context, DB, uuid.UUID) (*domain.ExtractionSnapshot, error) {
	if f.snapErr != nil {
		return nil, f.snapErr
	}
	return f.snap, nil
}

func (f *branchReviewRepo) SaveExtraction(context.Context, DB, *domain.ExtractionSnapshot, uuid.UUID) error {
	return nil
}

func (f *branchReviewRepo) RecordCorrections(context.Context, DB, uuid.UUID, []domain.FieldCorrection) error {
	return nil
}

func (f *branchReviewRepo) Approve(_ context.Context, _ DB, t *domain.Task) error {
	f.approveN++
	f.approveOut = t
	return f.approveErr
}

func (f *branchReviewRepo) SweepExpired(_ context.Context, _ time.Time) (int64, error) {
	return f.sweepN, f.sweepErr
}

// Compile-time guard: SweepExpiredClaims type-asserts this method set.
var _ interface {
	SweepExpired(ctx context.Context, now time.Time) (int64, error)
} = (*branchReviewRepo)(nil)

type branchReviewAuditor struct {
	calls int
	err   error
}

func (f *branchReviewAuditor) Write(_ context.Context, _ DB, _ *uuid.UUID, _, _, _ string, _ map[string]any) error {
	f.calls++
	return f.err
}

type branchCaseRefresher struct {
	id    *uuid.UUID
	err   error
	calls int
}

func (f *branchCaseRefresher) RefreshAfterExtraction(_ context.Context, _ DB, _ uuid.UUID) (*uuid.UUID, error) {
	f.calls++
	return f.id, f.err
}

type branchStatsBus struct {
	calls int
}

func (f *branchStatsBus) Invalidate() { f.calls++ }

func branchHarness(repo *branchReviewRepo) (*Service, *branchReviewPool, *branchReviewAuditor, *branchStatsBus) {
	pool := &branchReviewPool{tx: &branchReviewTx{}}
	audit := &branchReviewAuditor{}
	stats := &branchStatsBus{}
	svc := NewService(repo, pool, audit, nil, stats)
	svc.clock = func() time.Time { return time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC) }
	return svc, pool, audit, stats
}

func branchClaimed(actor uuid.UUID) *domain.Task {
	lease := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	return &domain.Task{
		ID: uuid.New(), ExtractionID: uuid.New(), DocumentID: uuid.New(),
		Status: domain.StatusClaimed, AssigneeID: &actor, LeaseExpiresAt: &lease,
	}
}

// --- Claim ---

func TestReviewClaimHappy(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	want := &domain.Task{ID: uuid.New(), Status: domain.StatusClaimed, AssigneeID: &actor}
	repo := &branchReviewRepo{claimOut: want}
	svc, pool, audit, _ := branchHarness(repo)
	got, err := svc.Claim(ctx, want.ID, actor)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != want || repo.claimAsk != want.ID {
		t.Fatalf("must return the claimed task (ask=%v)", repo.claimAsk)
	}
	if pool.beginCalls != 1 || pool.tx.committed != 1 {
		t.Fatalf("begin=%d commits=%d, want 1/1", pool.beginCalls, pool.tx.committed)
	}
	if audit.calls != 1 {
		t.Fatalf("audit calls = %d, want 1", audit.calls)
	}
}

func TestReviewClaimGuards(t *testing.T) {
	ctx := context.Background()
	t.Run("not found 404", func(t *testing.T) {
		svc, _, _, _ := branchHarness(&branchReviewRepo{claimErr: kernel.ErrNotFound})
		if _, err := svc.Claim(ctx, uuid.New(), uuid.New()); kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want not_found, got %v", err)
		}
	})
	t.Run("no pool wired 500", func(t *testing.T) {
		svc := NewService(&branchReviewRepo{}, nil, nil, nil, nil)
		if _, err := svc.Claim(ctx, uuid.New(), uuid.New()); kernel.CodeOf(err) != kernel.CodeInternalError {
			t.Fatalf("want internal_error, got %v", err)
		}
	})
	t.Run("begin fails 503", func(t *testing.T) {
		pool := &branchReviewPool{beginErr: errors.New("conn refused")}
		svc := NewService(&branchReviewRepo{}, pool, nil, nil, nil)
		if _, err := svc.Claim(ctx, uuid.New(), uuid.New()); kernel.CodeOf(err) != kernel.CodeDependencyUnavailable {
			t.Fatalf("want dependency_unavailable, got %v", err)
		}
	})
}

// --- Release ---

func TestReviewReleaseHappy(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	task := branchClaimed(actor)
	repo := &branchReviewRepo{detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()}}
	svc, _, audit, _ := branchHarness(repo)
	got, err := svc.Release(ctx, task.ID, actor, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusOpen || got.AssigneeID != nil {
		t.Fatalf("released task = %+v, want open/unassigned", got)
	}
	if len(repo.saved) != 1 || audit.calls != 1 {
		t.Fatalf("Save calls = %d audit = %d, want 1/1", len(repo.saved), audit.calls)
	}
}

func TestReviewReleaseForeignAdmin(t *testing.T) {
	ctx := context.Background()
	other, admin := uuid.New(), uuid.New()
	task := branchClaimed(other)
	repo := &branchReviewRepo{detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()}}
	svc, _, _, _ := branchHarness(repo)
	if _, err := svc.Release(ctx, task.ID, admin, true); err != nil {
		t.Fatalf("admin must release foreign tasks: %v", err)
	}
}

func TestReviewReleaseGuards(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	tests := []struct {
		name string
		task *domain.Task
		code kernel.ErrorCode
	}{
		{name: "open nothing to release 409", task: &domain.Task{ID: uuid.New(), Status: domain.StatusOpen}, code: kernel.CodeInvalidState},
		{name: "foreign claim 409", task: branchClaimed(uuid.New()), code: kernel.CodeTaskNotClaimedByYou},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &branchReviewRepo{detail: &TaskDetail{Task: *tt.task, ExtractionID: uuid.New(), DocumentID: uuid.New()}}
			svc, _, _, _ := branchHarness(repo)
			if _, err := svc.Release(ctx, tt.task.ID, actor, false); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

// --- Approve branches ---

func TestReviewApproveExpiredLeaseSavesAndRejects(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	actor := uuid.New()
	expired := now.Add(-time.Minute)
	task := &domain.Task{ID: uuid.New(), Status: domain.StatusClaimed, AssigneeID: &actor, LeaseExpiresAt: &expired}
	repo := &branchReviewRepo{
		detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()},
		snap:   &domain.ExtractionSnapshot{Fields: map[string]domain.FieldValue{}},
	}
	svc, _, _, stats := branchHarness(repo)
	_, _, err := svc.Approve(ctx, ApproveInput{TaskID: task.ID, ActorID: actor})
	if kernel.CodeOf(err) != kernel.CodeTaskNotClaimedByYou {
		t.Fatalf("code = %q, want task_not_claimed_by_you (%v)", kernel.CodeOf(err), err)
	}
	if len(repo.saved) != 1 {
		t.Fatalf("expired lease must be persisted back to open (Save calls = %d)", len(repo.saved))
	}
	if repo.approveN != 0 || stats.calls != 0 {
		t.Fatalf("no approve and no stats invalidate on expiry (approve=%d stats=%d)", repo.approveN, stats.calls)
	}
}

func TestReviewApproveRefreshesCaseAndInvalidatesStats(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	task := branchClaimed(actor)
	caseID := uuid.New()
	refresher := &branchCaseRefresher{id: &caseID}
	repo := &branchReviewRepo{
		detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()},
		snap: &domain.ExtractionSnapshot{
			RequiredFields: []string{"applicant"},
			Fields:         map[string]domain.FieldValue{"applicant": {Value: "ТОО Ромашка", Status: "extracted"}},
		},
	}
	pool := &branchReviewPool{tx: &branchReviewTx{}}
	stats := &branchStatsBus{}
	svc := NewService(repo, pool, &branchReviewAuditor{}, refresher, stats)
	svc.clock = func() time.Time { return time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC) }

	done, gotCase, err := svc.Approve(ctx, ApproveInput{TaskID: task.ID, ActorID: actor})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if done.Status != domain.StatusDone {
		t.Fatalf("status = %q, want done", done.Status)
	}
	if gotCase == nil || *gotCase != caseID || refresher.calls != 1 {
		t.Fatalf("case refresher must run once (case=%v calls=%d)", gotCase, refresher.calls)
	}
	if stats.calls != 1 {
		t.Fatalf("stats invalidate calls = %d, want 1", stats.calls)
	}
}

func TestReviewApproveRefresherError(t *testing.T) {
	ctx := context.Background()
	actor := uuid.New()
	task := branchClaimed(actor)
	refresher := &branchCaseRefresher{err: errors.New("registry down")}
	repo := &branchReviewRepo{
		detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()},
		snap:   &domain.ExtractionSnapshot{Fields: map[string]domain.FieldValue{}},
	}
	svc := NewService(repo, &branchReviewPool{tx: &branchReviewTx{}}, nil, refresher, &branchStatsBus{})
	svc.clock = func() time.Time { return time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC) }
	if _, _, err := svc.Approve(ctx, ApproveInput{TaskID: task.ID, ActorID: actor}); err == nil {
		t.Fatal("want refresher error")
	}
}

// --- Sweep ---

func TestReviewSweepExpiredClaims(t *testing.T) {
	t.Run("happy count", func(t *testing.T) {
		svc, _, _, _ := branchHarness(&branchReviewRepo{sweepN: 3})
		n, err := svc.SweepExpiredClaims(context.Background())
		if err != nil || n != 3 {
			t.Fatalf("n = %d err = %v, want 3/<nil>", n, err)
		}
	})
	t.Run("repo error", func(t *testing.T) {
		svc, _, _, _ := branchHarness(&branchReviewRepo{sweepErr: errors.New("db down")})
		if n, err := svc.SweepExpiredClaims(context.Background()); err == nil || n != 0 {
			t.Fatalf("n = %d err = %v, want 0/error", n, err)
		}
	})
}
