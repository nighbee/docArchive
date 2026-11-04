package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/review/domain"
)

// auditRow is one Write call captured by recordingAuditor.
type auditRow struct {
	actor    *uuid.UUID
	action   string
	entity   string
	entityID string
}

// recordingAuditor keeps every audit row so tests can assert the journal
// contents (action, entity, entityID, actor), not just the call count.
type recordingAuditor struct {
	rows []auditRow
}

func (f *recordingAuditor) Write(_ context.Context, _ DB, actor *uuid.UUID, action, entity, entityID string, _ map[string]any) error {
	f.rows = append(f.rows, auditRow{actor: actor, action: action, entity: entity, entityID: entityID})
	return nil
}

func assertOneAuditRow(t *testing.T, rec *recordingAuditor, action, entity, entityID string, actor uuid.UUID) {
	t.Helper()
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1: %+v", len(rec.rows), rec.rows)
	}
	got := rec.rows[0]
	if got.action != action || got.entity != entity || got.entityID != entityID {
		t.Fatalf("audit row = %+v, want action=%s entity=%s id=%s", got, action, entity, entityID)
	}
	if got.actor == nil || *got.actor != actor {
		t.Fatalf("audit actor = %v, want %s", got.actor, actor)
	}
}

func TestAuditClaimWritesRow(t *testing.T) {
	actor := uuid.New()
	want := &domain.Task{ID: uuid.New(), Status: domain.StatusClaimed, AssigneeID: &actor}
	repo := &branchReviewRepo{claimOut: want}
	svc, _, _, _ := branchHarness(repo)
	rec := &recordingAuditor{}
	svc.audit = rec
	if _, err := svc.Claim(context.Background(), want.ID, actor); err != nil {
		t.Fatalf("claim: %v", err)
	}
	assertOneAuditRow(t, rec, "review_task.claim", "review_task", want.ID.String(), actor)
}

func TestAuditReleaseWritesRow(t *testing.T) {
	actor := uuid.New()
	task := branchClaimed(actor)
	repo := &branchReviewRepo{detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()}}
	svc, _, _, _ := branchHarness(repo)
	rec := &recordingAuditor{}
	svc.audit = rec
	if _, err := svc.Release(context.Background(), task.ID, actor, false); err != nil {
		t.Fatalf("release: %v", err)
	}
	assertOneAuditRow(t, rec, "review_task.release", "review_task", task.ID.String(), actor)
}

func TestAuditApproveWritesRow(t *testing.T) {
	actor := uuid.New()
	task := branchClaimed(actor)
	repo := &branchReviewRepo{
		detail: &TaskDetail{Task: *task, ExtractionID: uuid.New(), DocumentID: uuid.New()},
		snap:   &domain.ExtractionSnapshot{Fields: map[string]domain.FieldValue{}},
	}
	svc, _, _, _ := branchHarness(repo)
	rec := &recordingAuditor{}
	svc.audit = rec
	if _, _, err := svc.Approve(context.Background(), ApproveInput{TaskID: task.ID, ActorID: actor}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	assertOneAuditRow(t, rec, "review_task.approve", "review_task", task.ID.String(), actor)
}

func TestAuditCorrectFieldsWritesRow(t *testing.T) {
	actor := uuid.New()
	extID := uuid.New()
	repo := &branchReviewRepo{
		snap: &domain.ExtractionSnapshot{
			ID: extID, Version: 3,
			Fields: map[string]domain.FieldValue{"contract_no": {Value: "old", Confidence: 0.4}},
		},
	}
	svc, pool, _, _ := branchHarness(repo)
	rec := &recordingAuditor{}
	svc.audit = rec
	_, err := svc.CorrectFields(context.Background(), CorrectInput{
		ExtractionID: extID, IfMatch: 3, ActorID: actor,
		Fields: map[string]CorrectField{"contract_no": {Value: "C-2"}},
	})
	if err != nil {
		t.Fatalf("correct: %v", err)
	}
	if pool.beginCalls != 1 || pool.tx.committed != 1 {
		t.Fatalf("correction must commit in one tx, begin=%d commits=%d", pool.beginCalls, pool.tx.committed)
	}
	assertOneAuditRow(t, rec, "extraction.correct", "extraction", extID.String(), actor)
}

func TestAuditFailureRollsBackClaim(t *testing.T) {
	// The audit row lives in the same transaction as the state change: when
	// the write fails the service must not report success.
	actor := uuid.New()
	want := &domain.Task{ID: uuid.New(), Status: domain.StatusClaimed, AssigneeID: &actor}
	repo := &branchReviewRepo{claimOut: want}
	svc, pool, _, _ := branchHarness(repo)
	svc.audit = &failingAuditor{}
	if _, err := svc.Claim(context.Background(), want.ID, actor); err == nil {
		t.Fatal("claim must fail when the audit write fails")
	}
	if pool.tx.committed != 0 {
		t.Fatalf("tx must not commit when audit fails (commits=%d)", pool.tx.committed)
	}
}

type failingAuditor struct{}

func (failingAuditor) Write(context.Context, DB, *uuid.UUID, string, string, string, map[string]any) error {
	return errors.New("audit down")
}
