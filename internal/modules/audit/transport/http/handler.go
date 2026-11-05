package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/audit/application"
	"docarchive/internal/modules/audit/domain"
	"docarchive/internal/modules/audit/infrastructure"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves GET /audit-log. Mounted in audit.Module behind audit:read.
type Handler struct {
	svc *application.Service
}

func NewHandler(svc *application.Service) *Handler { return &Handler{svc: svc} }

// Register mounts the audit route with scope enforcement (manager, admin).
func (h *Handler) Register(r fiber.Router) {
	r.Get("/audit-log", httpserver.RequireScope(identitydomain.ScopeAuditRead), h.list)
}

func (h *Handler) list(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	cur, err := infrastructure.DecodeCursor(c.Query("cursor"))
	if err != nil {
		return err
	}
	f := domain.Filter{
		Action: c.Query("action"), Entity: c.Query("entity"), EntityID: c.Query("entity_id"),
		Limit: limit, Cursor: cur,
	}
	if raw := c.Query("actor_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return kernel.BadRequest("actor_id must be a UUID")
		}
		f.ActorID = &id
	}
	if raw := c.Query("from"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return kernel.BadRequest("from must be RFC3339")
		}
		f.From = &t
	}
	if raw := c.Query("to"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return kernel.BadRequest("to must be RFC3339")
		}
		f.To = &t
	}
	entries, next, err := h.svc.List(c.UserContext(), f)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(entries))
	for _, e := range entries {
		items = append(items, fiber.Map{
			"id": e.ID, "at": e.At,
			"actor":  fiber.Map{"id": e.ActorID, "login": e.ActorLogin},
			"action": e.Action, "entity": e.Entity, "entity_id": e.EntityID,
			"diff": e.Diff, "ip": e.IP,
		})
	}
	var nextAny any
	if next != "" {
		nextAny = next
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": nextAny})
}
