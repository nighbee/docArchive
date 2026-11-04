// Registry transport tests: in-memory Fiber app.Test with stub services.
// Layer: Interface Adapters (HTTP transport). No Docker/DB. The stub services
// mirror application validation: bad dates -> 422, bad sort -> 400,
// bad has_missing_fields -> 400, malformed UUID -> 404 (BOLA).
package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/httpserver"
)

// --- stubs ---

type caseStubSvc struct {
	// getErr forces Get to fail (e.g. kernel.ErrNotFound for 404 paths).
	getErr error
}

func (s *caseStubSvc) List(_ context.Context, f application.CaseFilter) ([]domain.Case, string, error) {
	if f.Sort == "" {
		f.Sort = "filed_at"
	}
	switch f.Sort {
	case "filed_at", "-filed_at", "case_number":
	default:
		return nil, "", kernel.BadRequest("sort must be filed_at|-filed_at|case_number")
	}
	if f.Outcome != "" {
		switch f.Outcome {
		case "recognized", "rejected", "not_considered", "other":
		default:
			return nil, "", kernel.BadRequest("unknown outcome")
		}
	}
	if f.FiledFrom != nil && f.FiledTo != nil && f.FiledFrom.After(*f.FiledTo) {
		return nil, "", kernel.BadRequest("filed_from must not be after filed_to")
	}
	return []domain.Case{{ID: uuid.New(), CaseNumber: "A-1"}}, "", nil
}

func (s *caseStubSvc) Get(_ context.Context, _ uuid.UUID) (*domain.Case, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return &domain.Case{ID: uuid.New(), CaseNumber: "A-1"}, nil
}

func (s *caseStubSvc) Patch(_ context.Context, in application.PatchCaseInput) (*domain.Case, error) {
	// Validation parity with application.CaseService.Patch: empty fields
	// -> 422, per-value checks (BIN shape, ISO dates, outcome enum) -> 422.
	if len(in.Fields) == 0 {
		return nil, kernel.ValidationFailed("fields is required", []kernel.FieldError{
			{Field: "fields", Code: "required", Message: "at least one field"},
		})
	}
	for name, v := range in.Fields {
		if err := domain.ValidatePatchValue(name, v); err != nil {
			return nil, err
		}
	}
	return &domain.Case{ID: in.CaseID, CaseNumber: "A-1"}, nil
}

type searchStubSvc struct{}

func (s *searchStubSvc) Search(_ context.Context, rawQ string, scope domain.SearchScope, limit int) ([]application.Hit, int, error) {
	q := strings.TrimSpace(rawQ)
	if len([]rune(q)) < 2 {
		return nil, 0, kernel.BadRequest("q must be at least 2 characters")
	}
	switch scope {
	case domain.ScopeCases, domain.ScopePages, domain.ScopeAll, "":
	default:
		return nil, 0, kernel.BadRequest("scope must be cases|pages|all")
	}
	return []application.Hit{{Type: "case", CaseID: uuid.NewString()}}, 1, nil
}

// registryTestHandler mirrors Handler with stub-friendly signatures.
type registryTestHandler struct {
	cases  *caseStubSvc
	search *searchStubSvc
}

func (h *registryTestHandler) Register(r fiber.Router) {
	r.Get("/cases", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.listCases)
	r.Get("/cases/:case_id", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.getCase)
	r.Patch("/cases/:case_id", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.patchCase)
	r.Get("/search", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.searchHandler)
}

func (h *registryTestHandler) listCases(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	filedFrom, err := parseDateParam(c.Query("filed_from"))
	if err != nil {
		return err
	}
	filedTo, err := parseDateParam(c.Query("filed_to"))
	if err != nil {
		return err
	}
	var hasMissing *bool
	if raw := c.Query("has_missing_fields"); raw != "" {
		b := raw == "true" || raw == "1"
		if raw != "true" && raw != "false" && raw != "1" && raw != "0" {
			return kernel.BadRequest("has_missing_fields must be boolean")
		}
		hasMissing = &b
	}
	cases, next, err := h.cases.List(c.UserContext(), application.CaseFilter{
		Outcome: c.Query("outcome"), Circumstance: c.Query("circumstance"),
		ApplicantBIN: c.Query("applicant_bin"), CounterpartyBIN: c.Query("counterparty_bin"),
		Counterparty: c.Query("counterparty"),
		FiledFrom:    filedFrom, FiledTo: filedTo, HasMissing: hasMissing,
		Sort: c.Query("sort"), Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(cases))
	for i := range cases {
		items = append(items, toCaseSummary(&cases[i]))
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (h *registryTestHandler) getCase(c *fiber.Ctx) error {
	id, err := caseIDOf(c, "case_id")
	if err != nil {
		return err
	}
	k, err := h.cases.Get(c.UserContext(), id)
	if err != nil {
		return err
	}
	return c.JSON(toCaseDetail(k))
}

func (h *registryTestHandler) patchCase(c *fiber.Ctx) error {
	id, err := caseIDOf(c, "case_id")
	if err != nil {
		return err
	}
	version, err := kernel.ParseIfMatch(c.Get("If-Match"))
	if err != nil {
		return err
	}
	var body struct {
		Fields map[string]any `json:"fields"`
	}
	if err := c.BodyParser(&body); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	updated, err := h.cases.Patch(c.UserContext(), application.PatchCaseInput{
		CaseID: id, IfMatch: version, ActorID: actor, Fields: body.Fields,
	})
	if err != nil {
		return err
	}
	return c.JSON(toCaseDetail(updated))
}

func (h *registryTestHandler) searchHandler(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	scope := domain.SearchScope(c.Query("scope"))
	hits, total, err := h.search.Search(c.UserContext(), c.Query("q"), scope, limit)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": hits, "next_cursor": nil, "total_estimate": total})
}

func newRegistryFixture() *fiber.App {
	h := &registryTestHandler{cases: &caseStubSvc{}, search: &searchStubSvc{}}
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

func registryErrorHandler(c *fiber.Ctx, err error) error {
	return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
		"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
	})
}

func doRegistry(t *testing.T, app *fiber.App, method, target string, body []byte, headers map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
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
	return resp.StatusCode, buf.String()
}

func TestRegistryList_Defaults200(t *testing.T) {
	app := newRegistryFixture()
	got, body := doRegistry(t, app, http.MethodGet, "/api/v1/cases", nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
}

func TestRegistryList_BadDate422(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases?filed_from=not-a-date", nil, nil)
	if got != 422 {
		t.Fatalf("status = %d want 422", got)
	}
}

func TestRegistryList_InvertedRange400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases?filed_from=2024-02-01&filed_to=2024-01-01", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryList_BadSort400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases?sort=bogus", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryList_BadBool400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases?has_missing_fields=maybe", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryList_BadLimit400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases?limit=zzz", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryGet_BadUUID404(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/cases/not-a-uuid", nil, nil)
	if got != 404 {
		t.Fatalf("BOLA: status = %d want 404", got)
	}
}

func TestRegistrySearch_ShortQuery400(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodGet, "/api/v1/search?q=a", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistrySearch_OK(t *testing.T) {
	app := newRegistryFixture()
	got, body := doRegistry(t, app, http.MethodGet, "/api/v1/search?q=%D1%80%D0%BE%D0%BC%D0%B0%D1%88%D0%BA%D0%B0", nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
}

func TestRegistryPatch_BadUUID404(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodPatch, "/api/v1/cases/xyz",
		[]byte(`{"fields":{"outcome":"recognized"}}`), map[string]string{"If-Match": `"v1"`})
	if got != 404 {
		t.Fatalf("BOLA: status = %d want 404", got)
	}
}

func TestRegistryPatch_MissingIfMatch428(t *testing.T) {
	app := newRegistryFixture()
	got, _ := doRegistry(t, app, http.MethodPatch, "/api/v1/cases/"+uuid.NewString(),
		[]byte(`{"fields":{"outcome":"recognized"}}`), nil)
	if got != 428 {
		t.Fatalf("status = %d want 428", got)
	}
}
