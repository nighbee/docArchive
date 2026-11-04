// Schema transport tests: in-memory Fiber app.Test with a real
// *application.Service backed by stub ports. No Docker/DB.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/application"
	schemadomain "docarchive/internal/modules/schema/domain"
	"docarchive/internal/platform/httpserver"
)

// --- fakes (application ports, in-memory) ---

type schemaFakeRepo struct {
	schemas []schemadomain.Schema
	byID    map[uuid.UUID]*schemadomain.Schema
	nextErr error
}

func (f *schemaFakeRepo) MaxVersion(_ context.Context, name string) (int, error) {
	max := 0
	for i := range f.schemas {
		if f.schemas[i].Name == name && f.schemas[i].Version > max {
			max = f.schemas[i].Version
		}
	}
	return max, nil
}

func (f *schemaFakeRepo) Create(_ context.Context, s *schemadomain.Schema) error {
	if f.byID == nil {
		f.byID = map[uuid.UUID]*schemadomain.Schema{}
	}
	cp := *s
	f.schemas = append(f.schemas, cp)
	f.byID[cp.ID] = &f.schemas[len(f.schemas)-1]
	return nil
}

func (f *schemaFakeRepo) Get(_ context.Context, id uuid.UUID) (*schemadomain.Schema, error) {
	if f.nextErr != nil {
		err := f.nextErr
		f.nextErr = nil
		return nil, err
	}
	if s, ok := f.byID[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, kernel.ErrNotFound
}

func (f *schemaFakeRepo) List(_ context.Context, limit int) ([]schemadomain.Schema, error) {
	out := append([]schemadomain.Schema(nil), f.schemas...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *schemaFakeRepo) Activate(_ context.Context, id uuid.UUID) (*schemadomain.Schema, error) {
	if f.nextErr != nil {
		err := f.nextErr
		f.nextErr = nil
		return nil, err
	}
	return f.Get(context.Background(), id)
}

type schemaFakePlanner struct {
	docs []uuid.UUID
	err  error
}

func (f *schemaFakePlanner) PlanReprocess(_ context.Context, _ uuid.UUID, _ schemadomain.ReprocessMode) ([]uuid.UUID, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]uuid.UUID(nil), f.docs...), nil
}

type schemaFakeEnqueuer struct {
	n   int
	err error
}

func (f *schemaFakeEnqueuer) EnqueueExtracts(_ context.Context, docs []uuid.UUID, _ uuid.UUID) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	if f.n > 0 {
		return f.n, nil
	}
	return len(docs), nil
}

// --- fixture ---

func schemaTestApp(repo *schemaFakeRepo, planner *schemaFakePlanner, enq *schemaFakeEnqueuer) *fiber.App {
	svc := application.NewService(repo, planner, enq)
	h := NewHandler(svc)
	app := fiber.New(fiber.Config{ErrorHandler: func(c *fiber.Ctx, err error) error {
		return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
			"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
		})
	}})
	// Handler mounts its own schemas:write|apikeys:write scope gate; satisfy it.
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "admin", Role: "admin",
			Scopes: []string{"schemas:write"},
		})
		return c.Next()
	})
	h.Register(app.Group("/api/v1"))
	return app
}

func doSchema(t *testing.T, app *fiber.App, method, target string, body []byte) (int, string) {
	t.Helper()
	var r *bytes.Reader
	if body == nil {
		r = bytes.NewReader(nil)
	} else {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	out := buf.String()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, out
}

func schemaSeedJSON(t *testing.T, repo *schemaFakeRepo, name string) uuid.UUID {
	t.Helper()
	s, err := schemadomain.NewSchema(1, schemadomain.NewSchemaInput{
		Name:       name,
		JSONSchema: json.RawMessage(`{"properties":{"inn":{"type":"string"}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func TestSchemaList_200(t *testing.T) {
	repo := &schemaFakeRepo{}
	schemaSeedJSON(t, repo, "contracts")
	app := schemaTestApp(repo, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, body := doSchema(t, app, http.MethodGet, "/api/v1/schemas/", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(body), &items); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	if len(items) != 1 || items[0]["name"] != "contracts" {
		t.Fatalf("items = %s", body)
	}
}

func TestSchemaCreate_InvalidJSON400(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, _ := doSchema(t, app, http.MethodPost, "/api/v1/schemas/", []byte(`{not-json`))
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestSchemaCreate_ValidationPassthrough(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	// Missing json_schema object -> domain validation error (422 per toProblem mapping).
	got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/", []byte(`{"name":"x"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
}

func TestSchemaCreate_Happy201(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/",
		[]byte(`{"name":"contracts","json_schema":{"properties":{"inn":{"type":"string"}}}}`))
	if got != 201 {
		t.Fatalf("status = %d want 201 body=%s", got, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out["version"] != float64(1) {
		t.Fatalf("version = %v want 1", out["version"])
	}
}

func TestSchemaActivate_BadUUID404(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, _ := doSchema(t, app, http.MethodPost, "/api/v1/schemas/not-a-uuid/activate", []byte(`{}`))
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestSchemaActivate_BadReprocessMode422(t *testing.T) {
	repo := &schemaFakeRepo{}
	id := schemaSeedJSON(t, repo, "contracts")
	app := schemaTestApp(repo, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/"+id.String()+"/activate",
		[]byte(`{"reprocess":"everything"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
}

func TestSchemaActivate_Happy202(t *testing.T) {
	repo := &schemaFakeRepo{}
	id := schemaSeedJSON(t, repo, "contracts")
	enq := &schemaFakeEnqueuer{}
	planner := &schemaFakePlanner{docs: []uuid.UUID{uuid.New(), uuid.New()}}
	app := schemaTestApp(repo, planner, enq)
	got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/"+id.String()+"/activate",
		[]byte(`{"reprocess":"all"}`))
	if got != 202 {
		t.Fatalf("status = %d want 202 body=%s", got, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out["jobs_queued"] != float64(2) {
		t.Fatalf("jobs_queued = %v want 2", out["jobs_queued"])
	}
}
