package application

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/platform/postgres"
)

type whAuditRow struct {
	action   string
	entity   string
	entityID string
	actor    *uuid.UUID
	diff     map[string]any
}

type whAuditRec struct{ rows []whAuditRow }

func (f *whAuditRec) Write(_ context.Context, _ postgres.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	f.rows = append(f.rows, whAuditRow{action: action, entity: entity, entityID: entityID, actor: actor, diff: diff})
	return nil
}

type whAuditTx struct{}

func (whAuditTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (whAuditTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (whAuditTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (whAuditTx) Commit(context.Context) error                            { return nil }
func (whAuditTx) Rollback(context.Context) error                          { return nil }

type whAuditPool struct{}

func (whAuditPool) Begin(context.Context) (postgres.Tx, error) { return whAuditTx{}, nil }

func TestWebhookCreateAuditsWithoutSecret(t *testing.T) {
	actor := uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	rec := &whAuditRec{}
	svc := NewService(&fakeWebhookRepo{}, false).WithAudit(whAuditPool{}, rec.Write)

	in := validWebhookInput()
	w, err := svc.Create(ctx, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "webhook.create" || row.entity != "webhook" || row.entityID != w.ID.String() {
		t.Fatalf("audit row = %+v, want webhook.create for %s", row, w.ID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	if row.diff["url"] != in.URL {
		t.Fatalf("diff url = %v, want %s", row.diff["url"], in.URL)
	}
	if strings.Contains(fmt.Sprint(row.diff), in.Secret) {
		t.Fatal("audit diff must never carry the signing secret")
	}
}

func TestWebhookDeleteAudits(t *testing.T) {
	actor, id := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	rec := &whAuditRec{}
	svc := NewService(&fakeWebhookRepo{}, false).WithAudit(whAuditPool{}, rec.Write)
	if err := svc.Delete(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(rec.rows) != 1 || rec.rows[0].action != "webhook.delete" ||
		rec.rows[0].entity != "webhook" || rec.rows[0].entityID != id.String() {
		t.Fatalf("audit rows = %+v, want one webhook.delete for %s", rec.rows, id)
	}
	if rec.rows[0].actor == nil || *rec.rows[0].actor != actor {
		t.Fatalf("audit actor = %v, want %s", rec.rows[0].actor, actor)
	}
}

func TestWebhookDeleteMissingWritesNoRow(t *testing.T) {
	rec := &whAuditRec{}
	repo := &fakeWebhookRepo{deleteErr: kernel.ErrNotFound}
	svc := NewService(repo, false).WithAudit(whAuditPool{}, rec.Write)
	if err := svc.Delete(context.Background(), uuid.New()); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("delete code = %q, want not_found", kernel.CodeOf(err))
	}
	if len(rec.rows) != 0 {
		t.Fatalf("missing webhook must not journal, rows = %d", len(rec.rows))
	}
}
