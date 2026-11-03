// Package webhooks wires subscription CRUD + the HMAC delivery dispatcher.
//
// Test double note: the dispatcher takes an application.HTTPDoer —
// *http.Client in prod, a stub in tests. tools/webhook-receiver (tests
// track) asserts the X-Signature header against the same domain.Sign helper
// the dispatcher uses, so contract drift fails loudly.
package webhooks

import (
	"net/http"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/events/hub"
	"docarchive/internal/modules/webhooks/application"
	"docarchive/internal/modules/webhooks/infrastructure"
	webhookhttp "docarchive/internal/modules/webhooks/transport/http"
)

// Module is the webhooks composition unit.
type Module struct {
	Service    *application.Service
	Dispatcher *application.Dispatcher
	http       *webhookhttp.Handler
}

// New builds the webhook module. hub is the process events hub (dispatcher
// subscribes to it). isProd gates http URLs. onDelivery is the metrics hook
// (nil disables reporting).
func New(pool *pgxpool.Pool, h *hub.Hub, isProd bool, onDelivery func(eventType string, delivered bool)) *Module {
	repo := infrastructure.NewWebhookRepository(pool)
	svc := application.NewService(repo, isProd)
	dispatcher := application.NewDispatcher(repo, h, &http.Client{Timeout: 10 * time.Second}, application.DispatcherConfig{
		OnDelivery: onDelivery,
	})
	return &Module{Service: svc, Dispatcher: dispatcher, http: webhookhttp.NewHandler(svc)}
}

// RegisterProtected mounts /webhooks behind the auth resolver.
func (m *Module) RegisterProtected(r fiber.Router) { m.http.Register(r) }
