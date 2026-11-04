// Audit transport tests: in-memory Fiber app.Test with a stub Store.
// Layer: Interface Adapters (HTTP transport). No Docker/DB.
package http

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/audit/application"
	"docarchive/internal/modules/audit/domain"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/httpserver"
	"docarchive/internal/platform/postgres"
)

// --- fakes ---

type auditFakeStore struct {
	entries []domain.Entry
	next    string
	err     error
	lastF   domain.Filter
}

func (f *auditFakeStore) Append(_ context.Context, _ postgres.Querier, _ domain.Entry) error {
	return nil
}

func (f *auditFakeStore) List(_ context.Context, flt domain.Filter) ([]domain.Entry, string, error) {
	f.lastF = flt
	if f.err != nil {
		return nil, "", f.err
	}
	return append([]domain.Entry(nil), f.entries...), f.next, nil
}

// --- fixture ---

func auditTestApp(store *auditFakeStore) *fiber.App {
	svc := application.NewService(store)
	h := NewHandler(svc)
	app := fiber.New(fiber.Config{ErrorHandler: auditTestErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "mgr", Role: "manager",
			Scopes: []string{identitydomain.ScopeAuditRead},
		})
		return c.Next()
	})
	h.Register(app)
	return app
}

func auditTestErrorHandler(c *fiber.Ctx, err error) error {
	return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
		"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
	})
}

func doAudit(t *testing.T, app *fiber.App, target string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = io.Copy(buf, resp.Body)
	return resp.StatusCode, buf.String()
}

func TestAuditList_Defaults200(t *testing.T) {
	store := &auditFakeStore{entries: []domain.Entry{
		{ID: 1, At: time.Now().UTC(), Action: "case.update", Entity: "case", EntityID: "1"},
		{ID: 2, At: time.Now().UTC(), Action: "doc.upload", Entity: "document", EntityID: "2"},
	}}
	app := auditTestApp(store)
	got, body := doAudit(t, app, "/audit-log")
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !bytes.Contains([]byte(body), []byte("items")) {
		t.Fatalf("body must contain items: %s", body)
	}
	if store.lastF.Limit != kernel.DefaultPageLimit {
		t.Fatalf("default limit = %d want %d", store.lastF.Limit, kernel.DefaultPageLimit)
	}
}

func TestAuditList_BadLimit400(t *testing.T) {
	app := auditTestApp(&auditFakeStore{})
	for _, q := range []string{"/audit-log?limit=zzz", "/audit-log?limit=0", "/audit-log?limit=999", "/audit-log?limit=10x"} {
		if got, body := doAudit(t, app, q); got != 400 {
			t.Fatalf("%s: status = %d want 400 body=%s", q, got, body)
		}
	}
}

func TestAuditList_BadCursor400(t *testing.T) {
	app := auditTestApp(&auditFakeStore{})
	if got, _ := doAudit(t, app, "/audit-log?cursor=!!!not-base64!!!"); got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestAuditList_BadActorUUID400(t *testing.T) {
	app := auditTestApp(&auditFakeStore{})
	if got, _ := doAudit(t, app, "/audit-log?actor_id=not-a-uuid"); got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestAuditList_BadFromTo400(t *testing.T) {
	app := auditTestApp(&auditFakeStore{})
	if got, _ := doAudit(t, app, "/audit-log?from=not-a-date"); got != 400 {
		t.Fatalf("from: status = %d want 400", got)
	}
	if got, _ := doAudit(t, app, "/audit-log?to=yesterday"); got != 400 {
		t.Fatalf("to: status = %d want 400", got)
	}
}

func TestAuditList_FiltersPassThrough(t *testing.T) {
	store := &auditFakeStore{}
	app := auditTestApp(store)
	actor := uuid.NewString()
	got, _ := doAudit(t, app, "/audit-log?action=case.update&entity=case&entity_id=1&actor_id="+actor)
	if got != 200 {
		t.Fatalf("status = %d want 200", got)
	}
	if store.lastF.Action != "case.update" || store.lastF.Entity != "case" || store.lastF.EntityID != "1" {
		t.Fatalf("filters not passed through: %+v", store.lastF)
	}
	if store.lastF.ActorID == nil || store.lastF.ActorID.String() != actor {
		t.Fatalf("actor_id not parsed: %+v", store.lastF.ActorID)
	}
}
