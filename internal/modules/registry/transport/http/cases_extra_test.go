// Registry transport edge cases: full-filter list, get 404, patch 422s,
// search empty q, stats bad group_by, export bad format + get 404.
// Layer: Interface Adapters (HTTP transport). No Docker/DB: case/search
// paths reuse the stubs from cases_test.go; stats/exports use the REAL
// application services backed by tiny stub repositories, so the 400/404
// mapping under test is production logic (bad group_by from StatsService,
// bad format from ExportService.normalizeCreateInput).
package http

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/httpserver"
)

// --- extra app wiring (cases/search with injectable getErr) ---

func newRegistryAppWithCases(cases *caseStubSvc) *fiber.App {
	h := &registryTestHandler{cases: cases, search: &searchStubSvc{}}
	app := fiber.New(fiber.Config{ErrorHandler: registryErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "analyst", Role: "analyst",
			Scopes: []string{identitydomain.ScopeCasesRead, identitydomain.ScopeStatsRead, identitydomain.ScopeExport},
		})
		return c.Next()
	})
	h.Register(app.Group("/api/v1"))
	return app
}

// --- extra handler: stats + exports mounted with REAL services ---

type statsRepoStub struct{}

func (s *statsRepoStub) Summary(_ context.Context, _, _ *time.Time, _ string) (application.StatsSummary, error) {
	return application.StatsSummary{
		Period: map[string]string{}, Totals: map[string]int{},
		ByPeriod: []map[string]any{}, TopCounterparties: []map[string]any{},
		TopCircumstances: []map[string]any{}, Pipeline: map[string]int{},
	}, nil
}

func (s *statsRepoStub) Pipeline(_ context.Context) (map[string]int, error) {
	return map[string]int{}, nil
}

type exportRepoStub struct{ getErr error }

func (s *exportRepoStub) Create(_ context.Context, _ application.DB, _ *application.Export) error {
	return nil
}

func (s *exportRepoStub) Get(_ context.Context, _ uuid.UUID) (*application.Export, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return nil, kernel.ErrNotFound
}

func (s *exportRepoStub) MarkRunning(_ context.Context, _ application.DB, _ uuid.UUID) error {
	return nil
}

func (s *exportRepoStub) MarkDone(_ context.Context, _ application.DB, _ uuid.UUID, _ string, _ int) error {
	return nil
}

func (s *exportRepoStub) MarkFailed(_ context.Context, _ uuid.UUID, _ string) error {
	return nil
}

// registryExtraHandler mirrors Handler.statsSummary/createExport/getExport
// parsing exactly, but is wired with stub-backed real services.
type registryExtraHandler struct {
	stats   *application.StatsService
	exports *application.ExportService
}

func (h *registryExtraHandler) statsSummary(c *fiber.Ctx) error {
	filedFrom, err := parseDateParam(c.Query("filed_from"))
	if err != nil {
		return err
	}
	filedTo, err := parseDateParam(c.Query("filed_to"))
	if err != nil {
		return err
	}
	sum, err := h.stats.Summary(c.UserContext(), filedFrom, filedTo, c.Query("group_by"))
	if err != nil {
		return err
	}
	return c.JSON(sum)
}

func (h *registryExtraHandler) createExport(c *fiber.Ctx) error {
	var req struct {
		Format       string         `json:"format"`
		Filters      map[string]any `json:"filters"`
		Columns      []string       `json:"columns"`
		IncludeLinks *bool          `json:"include_source_links"`
	}
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	e, err := h.exports.Create(c.UserContext(), application.CreateExportInput{
		Format: req.Format, Filters: req.Filters, Columns: req.Columns,
		ActorID: actor, IdemKey: c.Get("Idempotency-Key"),
	})
	if err != nil {
		return err
	}
	c.Status(fiber.StatusAccepted)
	return c.JSON(toExport(e, "", time.Time{}))
}

func (h *registryExtraHandler) getExport(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("export_id"))
	if err != nil {
		return kernel.NotFound("export not found")
	}
	e, url, exp, err := h.exports.Status(c.UserContext(), id)
	if err != nil {
		return err
	}
	return c.JSON(toExport(e, url, exp))
}

func newRegistryExtraApp(exportsGetErr error) *fiber.App {
	h := &registryExtraHandler{
		stats:   application.NewStatsService(&statsRepoStub{}),
		exports: application.NewExportService(&exportRepoStub{getErr: exportsGetErr}, nil, nil, nil, nil),
	}
	app := fiber.New(fiber.Config{ErrorHandler: registryErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "analyst", Role: "analyst",
			Scopes: []string{identitydomain.ScopeCasesRead, identitydomain.ScopeStatsRead, identitydomain.ScopeExport},
		})
		return c.Next()
	})
	g := app.Group("/api/v1")
	g.Get("/stats/summary", httpserver.RequireScope(identitydomain.ScopeStatsRead), h.statsSummary)
	ex := g.Group("/exports", httpserver.RequireScope(identitydomain.ScopeExport))
	ex.Post("/", h.createExport)
	ex.Get("/:export_id", h.getExport)
	return app
}

// --- list: all filters combined ---

func TestRegistryList_AllFiltersCombined(t *testing.T) {
	app := newRegistryFixture()
	target := "/api/v1/cases?outcome=recognized&circumstance=contract" +
		"&applicant_bin=123456789012&counterparty_bin=210987654321&counterparty=Acme" +
		"&filed_from=2024-01-01&filed_to=2024-12-31&has_missing_fields=true" +
		"&sort=-filed_at&limit=10"
	got, body := doRegistry(t, app, http.MethodGet, target, nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, `"items"`) {
		t.Fatalf("body must carry items: %s", body)
	}
}

func TestRegistryList_BoolFalseAndZeroForms(t *testing.T) {
	app := newRegistryFixture()
	for _, q := range []string{
		"/api/v1/cases?has_missing_fields=false",
		"/api/v1/cases?has_missing_fields=0",
		"/api/v1/cases?has_missing_fields=1",
	} {
		if got, _ := doRegistry(t, app, http.MethodGet, q, nil, nil); got != 200 {
			t.Fatalf("%s: status = %d want 200", q, got)
		}
	}
}

// --- getCase: not found ---

func TestRegistryGet_NotFound404(t *testing.T) {
	app := newRegistryAppWithCases(&caseStubSvc{getErr: kernel.ErrNotFound})
	tests := []struct {
		name   string
		target string
	}{
		{name: "unknown uuid", target: "/api/v1/cases/" + uuid.NewString()},
		{name: "nil uuid", target: "/api/v1/cases/00000000-0000-0000-0000-000000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := doRegistry(t, app, http.MethodGet, tt.target, nil, nil)
			if got != 404 {
				t.Fatalf("status = %d want 404", got)
			}
		})
	}
}

// --- patch: empty fields / bad values ---

func TestRegistryPatch_EmptyFields422(t *testing.T) {
	app := newRegistryFixture()
	tests := []struct {
		name string
		body []byte
	}{
		{name: "empty object", body: []byte(`{}`)},
		{name: "empty fields map", body: []byte(`{"fields":{}}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doRegistry(t, app, http.MethodPatch, "/api/v1/cases/"+uuid.NewString(),
				tt.body, map[string]string{"If-Match": `"v1"`})
			if got != 422 {
				t.Fatalf("status = %d want 422 body=%s", got, body)
			}
			if !strings.Contains(body, "validation_failed") {
				t.Fatalf("body must carry validation_failed code: %s", body)
			}
		})
	}
}

func TestRegistryPatch_BadValues422(t *testing.T) {
	app := newRegistryFixture()
	tests := []struct {
		name string
		body string
	}{
		{name: "bad date", body: `{"fields":{"contract_date":"not-a-date"}}`},
		{name: "bad bin", body: `{"fields":{"applicant_bin":"123"}}`},
		{name: "bad outcome", body: `{"fields":{"outcome":"maybe"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := doRegistry(t, app, http.MethodPatch, "/api/v1/cases/"+uuid.NewString(),
				[]byte(tt.body), map[string]string{"If-Match": `"v1"`})
			if got != 422 {
				t.Fatalf("status = %d want 422", got)
			}
		})
	}
}

func TestRegistryPatch_BadJSON400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodPatch, "/api/v1/cases/"+uuid.NewString(),
		[]byte(`{"fields":`), map[string]string{"If-Match": `"v1"`})
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

// --- search: empty q ---

func TestRegistrySearch_EmptyQ400(t *testing.T) {
	app := newRegistryFixture()
	for _, target := range []string{"/api/v1/search?q=", "/api/v1/search"} {
		if got, _ := doRegistry(t, app, http.MethodGet, target, nil, nil); got != 400 {
			t.Fatalf("%s: status = %d want 400", target, got)
		}
	}
}

func TestRegistrySearch_BadScope400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/search?q=roma&scope=bogus", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

// --- stats: bad group_by (real service validation) ---

func TestRegistryStats_BadGroupBy400(t *testing.T) {
	app := newRegistryExtraApp(nil)
	tests := []struct {
		name   string
		target string
		want   int
	}{
		{name: "bogus group", target: "/api/v1/stats/summary?group_by=decade", want: 400},
		{name: "month ok", target: "/api/v1/stats/summary?group_by=month", want: 200},
		{name: "default ok", target: "/api/v1/stats/summary", want: 200},
		{name: "bad date 422", target: "/api/v1/stats/summary?filed_from=nope", want: 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doRegistry(t, app, http.MethodGet, tt.target, nil, nil)
			if got != tt.want {
				t.Fatalf("status = %d want %d body=%s", got, tt.want, body)
			}
		})
	}
}

// --- exports: bad format + get 404 (real service validation) ---

func TestRegistryExportCreate_BadFormat400(t *testing.T) {
	app := newRegistryExtraApp(nil)
	tests := []struct {
		name string
		body string
		want int
	}{
		{name: "pdf rejected", body: `{"format":"pdf"}`, want: 400},
		{name: "blank rejected", body: `{"format":"  "}`, want: 400},
		{name: "unknown column", body: `{"format":"csv","columns":["case_number","nope"]}`, want: 400},
		{name: "bad json", body: `{"format":`, want: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doRegistry(t, app, http.MethodPost, "/api/v1/exports/", []byte(tt.body), nil)
			if got != tt.want {
				t.Fatalf("status = %d want %d body=%s", got, tt.want, body)
			}
		})
	}
}

func TestRegistryExportGet_NotFound404(t *testing.T) {
	app := newRegistryExtraApp(kernel.ErrNotFound)
	tests := []struct {
		name   string
		target string
	}{
		{name: "unknown uuid", target: "/api/v1/exports/" + uuid.NewString()},
		{name: "malformed id", target: "/api/v1/exports/not-a-uuid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := doRegistry(t, app, http.MethodGet, tt.target, nil, nil)
			if got != 404 {
				t.Fatalf("status = %d want 404", got)
			}
		})
	}
}

var _ = domain.ScopeAll // keep domain import if helpers change
