// Package http exposes the webhook use cases as REST handlers under /api/v1.
package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/webhooks/application"
	webhookdomain "docarchive/internal/modules/webhooks/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves /webhooks. Mounted in webhooks.Module behind apikeys:write
// per spec (the only scope accepted here).
type Handler struct {
	svc *application.Service
}

// NewHandler binds the webhook use case to HTTP.
func NewHandler(svc *application.Service) *Handler { return &Handler{svc: svc} }

// Register mounts webhook CRUD. No PUT: rotate via DELETE + POST.
func (h *Handler) Register(r fiber.Router) {
	g := r.Group("/webhooks", httpserver.RequireScope(identitydomain.ScopeAPIKeysWrite))
	g.Get("/", h.list)
	g.Post("/", h.create)
	g.Delete("/:webhook_id", h.remove)
}

type webhookResponse struct {
	ID                 string    `json:"id"`
	URL                string    `json:"url"`
	Events             []string  `json:"events"`
	CreatedAt          time.Time `json:"created_at"`
	LastDeliveryStatus *int      `json:"last_delivery_status"`
}

func toResponse(w *webhookdomain.Webhook) webhookResponse {
	return webhookResponse{
		ID: w.ID.String(), URL: w.URL, Events: nonNil(w.Events),
		CreatedAt: w.CreatedAt, LastDeliveryStatus: w.LastDeliveryStatus,
	}
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (h *Handler) list(c *fiber.Ctx) error {
	out, err := h.svc.List(c.UserContext())
	if err != nil {
		return err
	}
	items := make([]webhookResponse, 0, len(out))
	for i := range out {
		items = append(items, toResponse(&out[i]))
	}
	return c.JSON(items)
}

type createRequest struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
	Secret string   `json:"secret"`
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
	w, err := h.svc.Create(c.UserContext(), webhookdomain.NewWebhookInput{
		URL: req.URL, Events: req.Events, Secret: req.Secret, CreatedBy: actor,
	})
	if err != nil {
		return err
	}
	c.Location("/api/v1/webhooks/" + w.ID.String())
	return c.Status(fiber.StatusCreated).JSON(toResponse(w))
}

func (h *Handler) remove(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("webhook_id"))
	if err != nil {
		return kernel.NotFound("webhook not found")
	}
	if err := h.svc.Delete(c.UserContext(), id); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
