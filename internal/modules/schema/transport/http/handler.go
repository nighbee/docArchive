// Package http exposes the schema use cases as REST handlers under /api/v1.
package http

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/schema/application"
	schemadomain "docarchive/internal/modules/schema/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves /schemas. Mounted in schema.Module behind schemas:write
// (+ apikeys:write per spec — both scopes accepted; either key unlocks it).
type Handler struct {
	svc *application.Service
}

// NewHandler binds the schema use case to HTTP.
func NewHandler(svc *application.Service) *Handler { return &Handler{svc: svc} }

// Register mounts the three schema routes. There is deliberately no PUT or
// DELETE: schemas are immutable, only create + activate.
func (h *Handler) Register(r fiber.Router) {
	g := r.Group("/schemas", requireSchemaScope())
	g.Get("/", h.list)
	g.Post("/", h.create)
	g.Post("/:schema_id/activate", h.activate)
}

// requireSchemaScope accepts schemas:write OR apikeys:write (spec §13: the
// admin surface covers schemas and webhooks; schemas additionally carry the
// schemas:write scope, so either key unlocks it — same BOLA posture as the
// standard RequireScope).
func requireSchemaScope() fiber.Handler {
	return func(c *fiber.Ctx) error {
		ac, ok := httpserver.AuthFromContext(c)
		if !ok {
			return kernel.Unauthorized("authentication required")
		}
		if ac.HasScope(identitydomain.ScopeSchemasWrite) || ac.HasScope(identitydomain.ScopeAPIKeysWrite) {
			return c.Next()
		}
		return kernel.NotFound("resource not found")
	}
}

type schemaResponse struct {
	ID                  uuid.UUID         `json:"id"`
	Name                string            `json:"name"`
	Version             int               `json:"version"`
	Description         string            `json:"description,omitempty"`
	DocTypes            []string          `json:"doc_types"`
	ConfidenceThreshold float64           `json:"confidence_threshold"`
	RequiredFields      []string          `json:"required_fields"`
	JSONSchema          map[string]any    `json:"json_schema"`
	FieldHints          map[string]string `json:"field_hints"`
	IsActive            bool              `json:"is_active"`
	CreatedAt           time.Time         `json:"created_at"`
}

func toResponse(s *schemadomain.Schema) schemaResponse {
	return schemaResponse{
		ID: s.ID, Name: s.Name, Version: s.Version,
		Description: s.Description, DocTypes: nonNil(s.DocTypes),
		ConfidenceThreshold: s.ConfidenceThreshold,
		RequiredFields:      nonNil(s.RequiredFields),
		JSONSchema:          s.JSONSchema, FieldHints: nonNilMap(s.FieldHints),
		IsActive: s.IsActive, CreatedAt: s.CreatedAt,
	}
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilMap(in map[string]string) map[string]string {
	if in == nil {
		return map[string]string{}
	}
	return in
}

func (h *Handler) list(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	out, err := h.svc.List(c.UserContext(), limit)
	if err != nil {
		return err
	}
	items := make([]schemaResponse, 0, len(out))
	for i := range out {
		items = append(items, toResponse(&out[i]))
	}
	return c.JSON(items)
}

type createRequest struct {
	Name                string            `json:"name"`
	Description         string            `json:"description"`
	DocTypes            []string          `json:"doc_types"`
	ConfidenceThreshold *float64          `json:"confidence_threshold"`
	RequiredFields      []string          `json:"required_fields"`
	JSONSchema          json.RawMessage   `json:"json_schema"`
	FieldHints          map[string]string `json:"field_hints"`
}

func (h *Handler) create(c *fiber.Ctx) error {
	var req createRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	ac, _ := httpserver.AuthFromContext(c)
	var actor uuid.UUID
	if ac != nil {
		actor = ac.UserID
	}
	s, err := h.svc.Create(c.UserContext(), schemadomain.NewSchemaInput{
		Name: req.Name, JSONSchema: req.JSONSchema,
		Description: req.Description, DocTypes: req.DocTypes,
		ConfidenceThreshold: req.ConfidenceThreshold,
		RequiredFields:      req.RequiredFields,
		FieldHints:          req.FieldHints,
		CreatedBy:           application.CreatedBy(actor),
	})
	if err != nil {
		return err
	}
	c.Location("/api/v1/schemas/" + s.ID.String())
	return c.Status(fiber.StatusCreated).JSON(toResponse(s))
}

type activateRequest struct {
	Reprocess string `json:"reprocess"`
}

func (h *Handler) activate(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("schema_id"))
	if err != nil {
		return kernel.NotFound("schema not found")
	}
	var req activateRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return kernel.BadRequest("invalid JSON body")
		}
	}
	mode, err := schemadomain.ParseReprocessMode(req.Reprocess)
	if err != nil {
		return err
	}
	if _, n, err := h.svc.Activate(c.UserContext(), id, mode); err != nil {
		return err
	} else {
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"jobs_queued": n})
	}
}
