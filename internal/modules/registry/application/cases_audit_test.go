package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/registry/domain"
)

// caseAuditRecorder captures case.correct rows for assertions.
type caseAuditRecorder struct {
	actions  []string
	entities []string
	ids      []string
	actors   []*uuid.UUID
	diffs    []map[string]any
	err      error
}

func (f *caseAuditRecorder) Write(_ context.Context, _ DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	if f.err != nil {
		return f.err
	}
	f.actions = append(f.actions, action)
	f.entities = append(f.entities, entity)
	f.ids = append(f.ids, entityID)
	f.actors = append(f.actors, actor)
	f.diffs = append(f.diffs, diff)
	return nil
}

func TestCasePatchWritesAuditRow(t *testing.T) {
	ctx := context.Background()
	actor, id := uuid.New(), uuid.New()
	repo := &casesFakeRepo{patchOut: &domain.Case{CaseNumber: "A-1", Version: 2}}
	pool := &casesFakePool{tx: &casesFakeTx{}}
	rec := &caseAuditRecorder{}
	svc := NewCaseService(repo, pool, rec)
	if _, err := svc.Patch(ctx, PatchCaseInput{
		CaseID: id, IfMatch: 1, ActorID: actor,
		Fields: map[string]any{"circumstance": "паводок"},
	}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if len(rec.actions) != 1 || rec.actions[0] != "case.correct" {
		t.Fatalf("audit actions = %v, want [case.correct]", rec.actions)
	}
	if rec.entities[0] != "case" || rec.ids[0] != id.String() {
		t.Fatalf("audit target = %s/%s, want case/%s", rec.entities[0], rec.ids[0], id)
	}
	if rec.actors[0] == nil || *rec.actors[0] != actor {
		t.Fatalf("audit actor = %v, want %s", rec.actors[0], actor)
	}
	if _, ok := rec.diffs[0]["circumstance"]; !ok {
		t.Fatalf("diff must carry the patched field, got %v", rec.diffs[0])
	}
	if pool.tx.committed != 1 {
		t.Fatalf("patch and audit must commit together, commits = %d", pool.tx.committed)
	}
}

func TestCasePatchAuditFailureDoesNotCommit(t *testing.T) {
	ctx := context.Background()
	repo := &casesFakeRepo{patchOut: &domain.Case{CaseNumber: "A-1"}}
	pool := &casesFakePool{tx: &casesFakeTx{}}
	svc := NewCaseService(repo, pool, &caseAuditRecorder{err: errors.New("audit down")})
	_, err := svc.Patch(ctx, PatchCaseInput{
		CaseID: uuid.New(), IfMatch: 1, ActorID: uuid.New(),
		Fields: map[string]any{"circumstance": "x"},
	})
	if err == nil {
		t.Fatal("patch must fail when the audit row cannot be written")
	}
	if pool.tx.committed != 0 {
		t.Fatalf("tx must not commit without its audit row (commits=%d)", pool.tx.committed)
	}
}
