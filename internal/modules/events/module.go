// Package events wires the SSE hub + single-use tickets + stream handler.
// Only internal/app instantiates the ticket store.
package events

import (
	"github.com/gofiber/fiber/v2"

	"docarchive/internal/modules/events/hub"
	eventshttp "docarchive/internal/modules/events/transport/http"
)

// Module is the events composition unit.
type Module struct {
	Hub     *hub.Hub
	Tickets *hub.TicketStore
	http    *eventshttp.Handler
}

// New builds the events module around the process hub.
func New() *Module {
	return NewWithHub(hub.DefaultHub)
}

// NewWithHub builds the events module on an explicit hub (tests).
func NewWithHub(h *hub.Hub) *Module {
	tickets := hub.NewTicketStore()
	return &Module{Hub: h, Tickets: tickets, http: eventshttp.NewHandler(h, tickets)}
}

// RegisterStream mounts GET /events (call with NO auth resolver: the ticket
// is the credential).
func (m *Module) RegisterStream(r fiber.Router) { m.http.RegisterStream(r) }

// RegisterProtected mounts POST /events/ticket (call behind the auth resolver).
func (m *Module) RegisterProtected(r fiber.Router) { m.http.Register(r) }
