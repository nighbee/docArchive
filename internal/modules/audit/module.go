// Package audit wires the append-only audit log writer + GET /audit-log.
// Only internal/app instantiates the infrastructure adapter.
package audit

import (
	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/audit/application"
	"docarchive/internal/modules/audit/infrastructure"
	audithttp "docarchive/internal/modules/audit/transport/http"
)

type Module struct {
	Service *application.Service
	http    *audithttp.Handler
}

func New(pool *pgxpool.Pool) *Module {
	svc := application.NewService(infrastructure.NewAuditRepository(pool))
	return &Module{Service: svc, http: audithttp.NewHandler(svc)}
}

// RegisterProtected mounts GET /audit-log (call behind the auth resolver).
func (m *Module) RegisterProtected(r fiber.Router) { m.http.Register(r) }
