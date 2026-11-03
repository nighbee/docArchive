package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/review/application"
	reviewdomain "docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves /review-tasks + PATCH /extractions/:id/fields.
// review:write guards mutations; reads need review:write on operator/analyst
// paths per the spec RBAC matrix (analysts review through the same queue).
type Handler struct {
	svc *application.Service
}

// NewHandler builds the transport. Only internal/app instantiates it.
func NewHandler(svc *application.Service) *Handler { return &Handler{svc: svc} }

// Register mounts the review routes behind scope enforcement.
func (h *Handler) Register(r fiber.Router) {
	tasks := r.Group("/review-tasks", httpserver.RequireScope(domain.ScopeReviewWrite))
	tasks.Get("/", h.list)
	tasks.Post("/:task_id/claim", h.claim)
	tasks.Post("/:task_id/approve", h.approve)
	tasks.Post("/:task_id/release", h.release)

	r.Patch("/extractions/:extraction_id/fields",
		httpserver.RequireScope(domain.ScopeReviewWrite), h.correctFields)
}

type reviewTaskResponse struct {
	ID              uuid.UUID  `json:"id"`
	DocumentID      uuid.UUID  `json:"document_id"`
	ExtractionID    uuid.UUID  `json:"extraction_id"`
	Reasons         []string   `json:"reasons"`
	Status          string     `json:"status"`
	AssigneeID      *uuid.UUID `json:"assignee_id"`
	LeaseExpiresAt  *time.Time `json:"lease_expires_at"`
	OverallConf     *float64   `json:"overall_confidence"`
	CreatedAt       time.Time  `json:"created_at"`
}

func toTask(t reviewdomain.Task) reviewTaskResponse {
	return reviewTaskResponse{
		ID: t.ID, DocumentID: t.DocumentID, ExtractionID: t.ExtractionID,
		Reasons: t.Reasons, Status: string(reviewdomain.NormalizeStatus(string(t.Status))),
		AssigneeID: t.AssigneeID, LeaseExpiresAt: t.LeaseExpiresAt,
		OverallConf: t.OverallConfidence, CreatedAt: t.CreatedAt,
	}
}

func actorOf(c *fiber.Ctx) (uuid.UUID, bool) {
	ac, ok := httpserver.AuthFromContext(c)
	if !ok {
		return uuid.Nil, false
	}
	return ac.UserID, true
}

func isAdmin(c *fiber.Ctx) bool {
	ac, ok := httpserver.AuthFromContext(c)
	return ok && ac.Role == "admin"
}

func (h *Handler) list(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	actor, _ := actorOf(c)
	var batchID *uuid.UUID
	if raw := c.Query("batch_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return kernel.BadRequest("batch_id must be a UUID")
		}
		batchID = &id
	}
	tasks, counts, next, err := h.svc.List(c.UserContext(), application.ListFilter{
		Status: c.Query("status"), Assignee: c.Query("assignee"),
		ActorID: actor, BatchID: batchID, Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		return err
	}
	items := make([]reviewTaskResponse, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, toTask(t))
	}
	var nextAny any
	if next != "" {
		nextAny = next
	}
	return c.JSON(fiber.Map{
		"items": items, "next_cursor": nextAny,
		"counts": fiber.Map{"open": counts.Open, "claimed": counts.Claimed},
	})
}

func taskIDOf(c *fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("task_id"))
	if err != nil {
		// BOLA: unknown/malformed ids read as 404, never 400/403.
		return uuid.Nil, kernel.NotFound("review task not found")
	}
	return id, nil
}

func (h *Handler) claim(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	t, err := h.svc.Claim(c.UserContext(), id, actor)
	if err != nil {
		return err
	}
	return c.JSON(toTask(*t))
}

type approveRequest struct {
	MissingOK []string `json:"missing_ok"`
	Comment   string   `json:"comment"`
}

func (h *Handler) approve(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	var req approveRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return kernel.BadRequest("invalid JSON body")
		}
	}
	t, caseID, err := h.svc.Approve(c.UserContext(), application.ApproveInput{
		TaskID: id, ActorID: actor, IsAdmin: isAdmin(c),
		MissingOK: req.MissingOK, Comment: req.Comment,
	})
	if err != nil {
		return err
	}
	var caseAny any
	if caseID != nil {
		caseAny = caseID.String()
	}
	return c.JSON(fiber.Map{
		"task_id": t.ID.String(), "status": "done",
		"extraction_status": "approved", "document_status": "indexed",
		"case_id": caseAny,
	})
}

func (h *Handler) release(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	t, err := h.svc.Release(c.UserContext(), id, actor, isAdmin(c))
	if err != nil {
		return err
	}
	return c.JSON(toTask(*t))
}

type correctRequest struct {
	Fields  map[string]struct {
		Value   any      `json:"value"`
		Source  *struct {
			PageNo  *int     `json:"page_no"`
			LineIDs []string `json:"line_ids"`
		} `json:"source"`
	} `json:"fields"`
	Comment string `json:"comment"`
}

func (h *Handler) correctFields(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("extraction_id"))
	if err != nil {
		return kernel.NotFound("extraction not found")
	}
	version, err := kernel.ParseIfMatch(c.Get("If-Match"))
	if err != nil {
		// Missing header -> 428 precondition_required; malformed -> 400.
		return err
	}
	var req correctRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	fields := make(map[string]application.CorrectField, len(req.Fields))
	for name, f := range req.Fields {
		cf := application.CorrectField{Value: f.Value}
		if f.Source != nil {
			cf.PageNo = f.Source.PageNo
			cf.LineIDs = f.Source.LineIDs
		}
		fields[name] = cf
	}
	snap, err := h.svc.CorrectFields(c.UserContext(), application.CorrectInput{
		ExtractionID: id, IfMatch: version, ActorID: actor,
		Fields: fields, Comment: req.Comment,
	})
	if err != nil {
		return err
	}
	c.Set("ETag", kernel.FormatVersion(snap.Version))
	out := fiber.Map{}
	for k, v := range snap.Fields {
		out[k] = fiber.Map{
			"value": v.Value, "confidence": v.Confidence,
			"status": v.Status, "source": v.Source,
		}
	}
	return c.JSON(fiber.Map{
		"id": snap.ID.String(), "document_id": snap.DocumentID.String(),
		"status": "pending_review", "fields": out,
	})
}
