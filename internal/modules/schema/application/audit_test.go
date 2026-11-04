package application

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/domain"
	"docarchive/internal/platform/postgres"
)

type schemaAuditRow struct {
	action   string
	entity   string
	entityID string
	actor    *uuid.UUID
	diff     map[string]any
}

type schemaAuditRec struct{ rows []schemaAuditRow }

func (f *schemaAuditRec) Write(_ context.Context, _ postgres.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	f.rows = append(f.rows, schemaAuditRow{action: action, entity: entity, entityID: entityID, actor: actor, diff: diff})
	return nil
}

type schemaAuditTx struct{}

func (schemaAuditTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (schemaAuditTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (schemaAuditTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (schemaAuditTx) Commit(context.Context) error                            { return nil }
func (schemaAuditTx) Rollback(context.Context) error                          { return nil }

type schemaAuditPool struct{}

func (schemaAuditPool) Begin(context.Context) (postgres.Tx, error) { return schemaAuditTx{}, nil }

func TestSchemaCreateAuditsRow(t *testing.T) {
	actor := uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	rec := &schemaAuditRec{}
	svc := NewService(&fakeSchemaRepo{}, nil, nil).WithAudit(schemaAuditPool{}, rec.Write)

	sch, err := svc.Create(ctx, validInput("fm"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "schema.create" || row.entity != "schema" || row.entityID != sch.ID.String() {
		t.Fatalf("audit row = %+v, want schema.create for %s", row, sch.ID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	if row.diff["name"] != "fm" || row.diff["version"] != sch.Version {
		t.Fatalf("diff = %v, want name fm and version %d", row.diff, sch.Version)
	}
}

func TestSchemaActivateAuditsModeAndJobs(t *testing.T) {
	actor, id := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	sch := &domain.Schema{ID: id, Name: "fm", Version: 2}
	rec := &schemaAuditRec{}
	planner := &fakePlanner{docs: []uuid.UUID{uuid.New(), uuid.New()}}
	enq := &fakeEnqueuer{n: 2}
	svc := NewService(&fakeSchemaRepo{activate: sch}, planner, enq).WithAudit(schemaAuditPool{}, rec.Write)

	if _, n, err := svc.Activate(ctx, id, domain.ReprocessAll); err != nil || n != 2 {
		t.Fatalf("activate: n=%d err=%v", n, err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "schema.activate" || row.entity != "schema" || row.entityID != id.String() {
		t.Fatalf("audit row = %+v, want schema.activate for %s", row, id)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	if row.diff["reprocess_mode"] != "all" || row.diff["jobs_queued"] != 2 {
		t.Fatalf("diff = %v, want reprocess_mode=all jobs_queued=2", row.diff)
	}
}

func TestSchemaActivateFailureWritesNoRow(t *testing.T) {
	rec := &schemaAuditRec{}
	repo := &fakeSchemaRepo{actErr: kernel.ErrNotFound}
	svc := NewService(repo, nil, nil).WithAudit(schemaAuditPool{}, rec.Write)
	if _, _, err := svc.Activate(context.Background(), uuid.New(), domain.ReprocessNone); err == nil {
		t.Fatal("activate must fail when the repository fails")
	}
	if len(rec.rows) != 0 {
		t.Fatalf("failed activation must not journal, rows = %d", len(rec.rows))
	}
}
