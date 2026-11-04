package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/ingest/application"
	ingestdomain "docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves batches, uploads, documents, pages, extraction reads and
// reprocess. documents:write guards mutations, documents:read guards reads
// (spec RBAC matrix; BOLA hides existence via RequireScope 404).
type Handler struct {
	svc       *application.Service
	uploads   *application.UploadService
	docs      application.DocumentRepository
	extractOf application.ExtractionReader
}

func NewHandler(svc *application.Service) *Handler {
	return &Handler{svc: svc}
}

// NewHandlerFull wires uploads + documents alongside batches.
func NewHandlerFull(svc *application.Service, uploads *application.UploadService, docs application.DocumentRepository, extractOf application.ExtractionReader) *Handler {
	return &Handler{svc: svc, uploads: uploads, docs: docs, extractOf: extractOf}
}

// Register mounts the ingest routes on the /api/v1 router.
func (h *Handler) Register(r fiber.Router) {
	r.Post("/batches", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.createBatch)
	r.Get("/batches", httpserver.RequireScope(domain.ScopeDocumentsRead), h.listBatches)
	r.Get("/batches/:batch_id", httpserver.RequireScope(domain.ScopeDocumentsRead), h.getBatch)
	r.Post("/batches/:batch_id/uploads", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.requestUploads)
	r.Post("/batches/:batch_id/uploads/complete", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.completeUploads)
	r.Post("/batches/:batch_id/files", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.uploadMultipart)
	r.Post("/batches/:batch_id/archive", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.uploadZipArchive)
	r.Post("/batches/:batch_id/registry-import", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.registryImport)

	r.Get("/documents", httpserver.RequireScope(domain.ScopeDocumentsRead), h.listDocuments)
	r.Get("/documents/:document_id", httpserver.RequireScope(domain.ScopeDocumentsRead), h.getDocument)
	r.Patch("/documents/:document_id", httpserver.RequireScope(domain.ScopeReviewWrite), h.patchDocument)
	r.Get("/documents/:document_id/pages/:page_no", httpserver.RequireScope(domain.ScopeDocumentsRead), h.getPage)
	r.Get("/documents/:document_id/extraction", httpserver.RequireScope(domain.ScopeDocumentsRead), h.getExtraction)
	r.Post("/documents/:document_id/reprocess", httpserver.RequireScope(domain.ScopeDocumentsWrite), h.reprocess)
}

type createBatchRequest struct {
	Name     string     `json:"name"`
	SchemaID *uuid.UUID `json:"schema_id"`
	Grouping string     `json:"grouping"`
	Tags     []string   `json:"tags"`
}

type batchResponse struct {
	ID        uuid.UUID     `json:"id"`
	Name      string        `json:"name"`
	Status    string        `json:"status"`
	SchemaID  *uuid.UUID    `json:"schema_id"`
	Progress  *progressBody `json:"progress,omitempty"`
	CreatedBy *uuid.UUID    `json:"created_by,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

type progressBody struct {
	DocumentsTotal int            `json:"documents_total"`
	ByStatus       map[string]int `json:"by_status"`
}

func (h *Handler) createBatch(c *fiber.Ctx) error {
	var req createBatchRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	ac, _ := httpserver.AuthFromContext(c)
	var actor *uuid.UUID
	if ac != nil {
		actor = &ac.UserID
	}
	b, err := h.svc.CreateBatch(c.UserContext(), application.CreateBatchInput{
		Name:     req.Name,
		Grouping: ingestdomain.Grouping(req.Grouping),
		Tags:     req.Tags,
		SchemaID: req.SchemaID,
		ActorID:  actor,
	})
	if err != nil {
		return err
	}
	c.Location("/api/v1/batches/" + b.ID.String())
	return c.Status(fiber.StatusCreated).JSON(toResponse(b))
}

func (h *Handler) listBatches(c *fiber.Ctx) error {
	status := c.Query("status", "")
	limit := c.QueryInt("limit", 50)
	batches, err := h.svc.ListBatches(c.UserContext(), status, limit)
	if err != nil {
		return err
	}
	items := make([]batchResponse, 0, len(batches))
	for _, b := range batches {
		items = append(items, toResponse(&b))
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": nil})
}

func (h *Handler) getBatch(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	p, err := h.svc.GetBatch(c.UserContext(), id)
	if err != nil {
		return err
	}
	resp := toResponse(p.Batch)
	resp.Progress = &progressBody{DocumentsTotal: p.DocumentsTotal, ByStatus: p.ByStatus}
	return c.JSON(resp)
}

func toResponse(b *ingestdomain.Batch) batchResponse {
	return batchResponse{
		ID:        b.ID,
		Name:      b.Name,
		Status:    string(b.Status),
		SchemaID:  b.SchemaID,
		CreatedBy: b.CreatedBy,
		CreatedAt: b.CreatedAt,
		UpdatedAt: b.UpdatedAt,
	}
}
