package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/postgres"
)

// idAuditRow is one journal entry captured by idAuditRec.
type idAuditRow struct {
	action   string
	entity   string
	entityID string
	actor    *uuid.UUID
	diff     map[string]any
}

// idAuditRec records audit writes; err makes the write fail.
type idAuditRec struct {
	rows []idAuditRow
	err  error
}

func (f *idAuditRec) Write(_ context.Context, _ postgres.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	if f.err != nil {
		return f.err
	}
	f.rows = append(f.rows, idAuditRow{action: action, entity: entity, entityID: entityID, actor: actor, diff: diff})
	return nil
}

// idAuditTx is a no-op transaction: the audit row is the only statement.
type idAuditTx struct{ committed int }

func (*idAuditTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (*idAuditTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (*idAuditTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (t *idAuditTx) Commit(context.Context) error {
	t.committed++
	return nil
}
func (*idAuditTx) Rollback(context.Context) error { return nil }

type idAuditPool struct {
	tx     *idAuditTx
	begins int
}

func (p *idAuditPool) Begin(context.Context) (postgres.Tx, error) {
	p.begins++
	return p.tx, nil
}

func newIdAuditPool() *idAuditPool { return &idAuditPool{tx: &idAuditTx{}} }

func requireOneIdentityRow(t *testing.T, rec *idAuditRec, action, entity, entityID string, actor uuid.UUID) idAuditRow {
	t.Helper()
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1: %+v", len(rec.rows), rec.rows)
	}
	row := rec.rows[0]
	if row.action != action || row.entity != entity || row.entityID != entityID {
		t.Fatalf("audit row = %s %s/%s, want %s %s/%s", row.action, row.entity, row.entityID, action, entity, entityID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	return row
}

func TestUserCreateAuditsActorWithoutPassword(t *testing.T) {
	actor := uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	pool := newIdAuditPool()
	rec := &idAuditRec{}
	svc := NewUserService(&fakeUserStore{}, &fakeHasher{}).WithAudit(pool, rec.Write)

	res, err := svc.Create(ctx, CreateUserInput{
		Login: "Ann", FullName: "Ann A", Role: domain.RoleOperator, Provider: "local",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	row := requireOneIdentityRow(t, rec, "user.create", "user", res.User.ID.String(), actor)
	if row.diff["login"] != "ann" {
		t.Fatalf("diff login = %v, want normalized login", row.diff["login"])
	}
	if strings.Contains(fmt.Sprint(row.diff), res.TemporaryPasswd) {
		t.Fatal("audit diff must never carry the temporary password")
	}
	if pool.tx.committed != 1 {
		t.Fatalf("audit row must commit (commits=%d)", pool.tx.committed)
	}
}

func TestUserCreateAuditFailureSurfaces(t *testing.T) {
	ctx := kernel.WithActor(context.Background(), uuid.New())
	svc := NewUserService(&fakeUserStore{}, &fakeHasher{}).WithAudit(newIdAuditPool(), (&idAuditRec{err: errors.New("audit down")}).Write)
	if _, err := svc.Create(ctx, CreateUserInput{Login: "ann", FullName: "Ann", Role: domain.RoleOperator, Provider: "local"}); err == nil {
		t.Fatal("create must report an audit failure")
	}
}

func TestUserUpdateAuditsRoleAndStatusChanges(t *testing.T) {
	actor, target := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	store := &fakeUserStore{byID: map[uuid.UUID]*domain.User{
		target: {ID: target, Login: "bob", Role: domain.RoleOperator},
	}}
	pool := newIdAuditPool()
	rec := &idAuditRec{}
	svc := NewUserService(store, &fakeHasher{}).WithAudit(pool, rec.Write)

	role := domain.RoleManager
	status := "blocked"
	if _, err := svc.Update(ctx, target, UpdateUserInput{Role: &role, Status: &status}); err != nil {
		t.Fatalf("update: %v", err)
	}
	row := requireOneIdentityRow(t, rec, "user.update", "user", target.String(), actor)
	role1, ok := row.diff["role"].(map[string]any)
	if !ok || role1["old"] != "operator" || role1["new"] != "manager" {
		t.Fatalf("role diff = %v, want operator -> manager", row.diff["role"])
	}
	status1, ok := row.diff["status"].(map[string]any)
	if !ok || status1["old"] != "active" || status1["new"] != "blocked" {
		t.Fatalf("status diff = %v, want active -> blocked", row.diff["status"])
	}
}

func TestAPIKeyCreateAuditsWithoutSecret(t *testing.T) {
	actor, owner := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	pool := newIdAuditPool()
	rec := &idAuditRec{}
	svc := NewAPIKeyService(&fakeKeyStore{}).WithAudit(pool, rec.Write)

	res, err := svc.Create(ctx, CreateKeyInput{
		Name: "ingest-bot", Scopes: []string{domain.ScopeDocumentsWrite}, OwnerID: owner,
	})
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	row := requireOneIdentityRow(t, rec, "apikey.create", "api_key", res.Key.ID.String(), actor)
	if strings.Contains(fmt.Sprint(row.diff), res.Secret) {
		t.Fatal("audit diff must never carry the plaintext key")
	}
	if pool.tx.committed != 1 {
		t.Fatalf("audit row must commit (commits=%d)", pool.tx.committed)
	}
}

func TestAPIKeyRevokeAudits(t *testing.T) {
	actor, keyID := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	rec := &idAuditRec{}
	svc := NewAPIKeyService(&fakeKeyStore{}).WithAudit(newIdAuditPool(), rec.Write)
	if err := svc.Revoke(ctx, keyID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	requireOneIdentityRow(t, rec, "apikey.revoke", "api_key", keyID.String(), actor)
}
