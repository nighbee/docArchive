// Package http exposes the events use cases as REST/SSE handlers under /api/v1.
package http

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/events/hub"
	"docarchive/internal/platform/httpserver"
)

// Handler serves POST /events/ticket + GET /events (SSE).
type Handler struct {
	hub     *hub.Hub
	tickets *hub.TicketStore
}

// NewHandler binds the hub and ticket store to HTTP.
func NewHandler(h *hub.Hub, tickets *hub.TicketStore) *Handler {
	return &Handler{hub: h, tickets: tickets}
}

// Register mounts the event routes. Ticket issuance sits behind the auth
// resolver; the stream itself authenticates via the single-use ticket only.
func (h *Handler) Register(r fiber.Router) {
	r.Post("/events/ticket", h.mintTicket)
}

// RegisterStream mounts GET /events on a router that has NO auth resolver:
// the single-use ticket is the credential (JWT never appears in SSE URLs or
// proxy logs). Mount it on the same group before Resolver() in api.go, or on
// a group that skips the resolver.
func (h *Handler) RegisterStream(r fiber.Router) {
	r.Get("/events", h.stream)
}

func (h *Handler) mintTicket(c *fiber.Ctx) error {
	ac, ok := httpserver.AuthFromContext(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	t := h.tickets.Mint(ac.UserID, ac.Role)
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"ticket":     t.Token,
		"expires_at": t.ExpiresAt.UTC().Format(time.RFC3339Nano),
	})
}

// stream upgrades to text/event-stream after burning the ticket. It uses
// fasthttp SetBodyStreamWriter (the supported Fiber v2 streaming primitive):
// the writer flushes each frame, emits :ping every 15s, and stops when the
// client disconnects or ctx ends. Headers disable nginx buffering downstream
// (X-Accel-Buffering: no) and client caching.
func (h *Handler) stream(c *fiber.Ctx) error {
	raw := c.Query("ticket")
	if raw == "" {
		return kernel.Unauthorized("ticket query param is required")
	}
	t, ok := h.tickets.Consume(raw)
	if !ok {
		return kernel.Unauthorized("invalid or expired ticket")
	}
	resume := c.Get("Last-Event-ID")
	if resume == "" {
		// Convenience for EventSource clients that cannot set headers.
		resume = c.Query("last_event_id")
	}

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no")

	hub := h.hub
	role := t.Role
	userCtx := c.UserContext()

	c.Context().SetBodyStreamWriter(func(w *bufio.Writer) {
		ctx, cancel := context.WithCancel(userCtx)
		defer cancel()
		go func() {
			select {
			case <-userCtx.Done():
				cancel()
			case <-ctx.Done():
			}
		}()

		ch, unsubscribe, replay := hub.Subscribe(role, resume)
		defer unsubscribe()

		for _, e := range replay {
			writeEvent(w, e)
		}
		_ = w.Flush()

		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-ch:
				writeEvent(w, e)
				_ = w.Flush()
			case <-heartbeat.C:
				_, _ = w.WriteString(":ping\n\n")
				_ = w.Flush()
			}
		}
	})
	return nil
}

// writeEvent renders one SSE frame: id + event + data lines.
//
// Data is the JSON envelope {id, type, created_at, data} — the same shape
// webhooks POST, so consumers share one parser.
func writeEvent(w *bufio.Writer, e hub.Event) {
	body, err := json.Marshal(map[string]any{
		"id": e.ID, "type": e.Type,
		"created_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
		"data":       e.Data,
	})
	if err != nil {
		body = []byte(`{"data":{}}`)
	}
	_, _ = w.WriteString("id: " + e.ID + "\n")
	_, _ = w.WriteString("event: " + e.Type + "\n")
	for _, line := range strings.Split(string(body), "\n") {
		_, _ = w.WriteString("data: " + line + "\n")
	}
	_, _ = w.WriteString("\n")
}
