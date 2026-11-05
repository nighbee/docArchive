package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves /cases, /search, /stats/summary and /exports.
type Handler struct {
	cases   *application.CaseService
	search  *application.SearchService
	stats   *application.StatsService
	exports *application.ExportService
}

// NewHandler builds the transport. Only internal/app instantiates it.
func NewHandler(casesSvc *application.CaseService, searchSvc *application.SearchService, statsSvc *application.StatsService, exportsSvc *application.ExportService) *Handler {
	return &Handler{cases: casesSvc, search: searchSvc, stats: statsSvc, exports: exportsSvc}
}

// Register mounts registry routes with scope enforcement:
// cases:read for list/get/search, stats:read for summary, export for exports.
func (h *Handler) Register(r fiber.Router) {
	r.Get("/cases", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.listCases)
	r.Get("/cases/:case_id", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.getCase)
	r.Patch("/cases/:case_id", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.patchCase)
	r.Get("/search", httpserver.RequireScope(identitydomain.ScopeCasesRead), h.searchHandler)
	r.Get("/stats/summary", httpserver.RequireScope(identitydomain.ScopeStatsRead), h.statsSummary)
	exports := r.Group("/exports", httpserver.RequireScope(identitydomain.ScopeExport))
	exports.Post("/", h.createExport)
	exports.Get("/:export_id", h.getExport)
}

func actorOf(c *fiber.Ctx) (uuid.UUID, bool) {
	ac, ok := httpserver.AuthFromContext(c)
	if !ok {
		return uuid.Nil, false
	}
	return ac.UserID, true
}

func parseDateParam(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil, kernel.ValidationFailed("invalid date", []kernel.FieldError{
			{Field: "date", Code: "date", Message: "want YYYY-MM-DD"},
		})
	}
	return &t, nil
}

func (h *Handler) listCases(c *fiber.Ctx) error {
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
	var nextAny any
	if next != "" {
		nextAny = next
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": nextAny})
}

func caseIDOf(c *fiber.Ctx, param string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(param))
	if err != nil {
		// BOLA: malformed ids read as 404, never 400/403.
		return uuid.Nil, kernel.NotFound("case not found")
	}
	return id, nil
}

func (h *Handler) getCase(c *fiber.Ctx) error {
	id, err := caseIDOf(c, "case_id")
	if err != nil {
		return err
	}
	k, err := h.cases.Get(c.UserContext(), id)
	if err != nil {
		return err
	}
	c.Set("ETag", k.ETag())
	return c.JSON(toCaseDetail(k))
}

func (h *Handler) patchCase(c *fiber.Ctx) error {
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
	// Accept both {"fields": {...}} and a bare object for operator ergonomics.
	if err := c.BodyParser(&body); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	fields := body.Fields
	if fields == nil {
		var flat map[string]any
		if err := c.BodyParser(&flat); err != nil {
			return kernel.BadRequest("invalid JSON body")
		}
		delete(flat, "fields")
		fields = flat
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	updated, err := h.cases.Patch(c.UserContext(), application.PatchCaseInput{
		CaseID: id, IfMatch: version, ActorID: actor, Fields: fields,
	})
	if err != nil {
		return err
	}
	c.Set("ETag", updated.ETag())
	return c.JSON(toCaseDetail(updated))
}

func (h *Handler) searchHandler(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	scope := domain.SearchScope(c.Query("scope"))
	hits, total, err := h.search.Search(c.UserContext(), c.Query("q"), scope, limit)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(hits))
	for _, hit := range hits {
		m := fiber.Map{"type": hit.Type, "score": hit.Score, "highlight": hit.Highlight}
		if hit.CaseID != "" {
			m["case_id"] = hit.CaseID
		}
		if hit.DocumentID != "" {
			m["document_id"] = hit.DocumentID
		}
		if hit.PageNo != nil {
			m["page_no"] = *hit.PageNo
		}
		items = append(items, m)
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": nil, "total_estimate": total})
}

func (h *Handler) statsSummary(c *fiber.Ctx) error {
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

func (h *Handler) createExport(c *fiber.Ctx) error {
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

func (h *Handler) getExport(c *fiber.Ctx) error {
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

// ---- response shapes (openapi Export/Case) ----

func toExport(e *application.Export, url string, exp time.Time) fiber.Map {
	var durl any
	var eexp any
	if url != "" {
		durl = url
		eexp = exp.UTC().Format(time.RFC3339)
	}
	return fiber.Map{
		"id": e.ID.String(), "status": exportStatus(e.Status),
		"rows": e.Rows, "download_url": durl, "expires_at": eexp,
	}
}

// exportStatus maps DB values to the API enum: done -> ready per openapi.
func exportStatus(db string) string {
	if db == "done" {
		return "ready"
	}
	return db
}

func toCaseSummary(k *domain.Case) fiber.Map {
	return fiber.Map{
		"id": k.ID.String(), "case_number": k.CaseNumber,
		"filed_at":  formatDate(k.FiledAt),
		"applicant": toOrg(k.Applicant), "counterparty": toOrg(k.Counterparty),
		"contract": fiber.Map{
			"number": k.Contract.Number, "date": strOrNil(k.Contract.Date),
			"subject": k.Contract.Subject,
		},
		"circumstance": k.Circumstance, "outcome": strOrEmpty(k.Outcome),
		"documents_count": k.DocumentsCount,
		"completeness":    k.Completeness(nil),
	}
}

func toCaseDetail(k *domain.Case) fiber.Map {
	m := toCaseSummary(k)
	fields := fiber.Map{}
	for name, fv := range k.Fields {
		fields[name] = fiber.Map{
			"value": fv.Value, "source_document_id": uuidOrNil(fv.SourceDocumentID),
			"page_no": fv.PageNo, "status": fv.Status,
		}
	}
	m["fields"] = fields
	docs := make([]fiber.Map, 0, len(k.Documents))
	for _, d := range k.Documents {
		docs = append(docs, fiber.Map{
			"id": d.ID.String(), "batch_id": d.BatchID.String(),
			"case_id": uuidOrNil(d.CaseID), "title": d.Title,
			"doc_type": d.DocType, "status": d.Status,
			"page_count": d.PageCount, "overall_confidence": d.OverallConfidence,
			"created_at": d.CreatedAt,
		})
	}
	m["documents"] = docs
	m["updated_at"] = k.UpdatedAt
	return m
}

func toOrg(o *domain.Organization) any {
	if o == nil {
		return nil
	}
	return fiber.Map{"name": o.Name, "bin": o.BIN}
}

func formatDate(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format("2006-01-02")
}

func strOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func strOrEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func uuidOrNil(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return id.String()
}
