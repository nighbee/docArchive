// Package schema wires extraction-schema versioning: immutable create,
// newest-first list, and activate with reprocess fan-out. Only internal/app
// instantiates the infrastructure adapters.
package schema

import (
	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/schema/application"
	"docarchive/internal/modules/schema/infrastructure"
	schemahttp "docarchive/internal/modules/schema/transport/http"
)

// Module is the schema composition unit.
type Module struct {
	Service *application.Service
	http    *schemahttp.Handler
}

// New builds the schema module on the shared pool.
func New(pool *pgxpool.Pool) *Module {
	repo := infrastructure.NewSchemaRepository(pool)
	svc := application.NewService(repo, repo, infrastructure.NewExtractEnqueuer(pool))
	return &Module{Service: svc, http: schemahttp.NewHandler(svc)}
}

// RegisterProtected mounts /schemas behind the auth resolver.
func (m *Module) RegisterProtected(r fiber.Router) { m.http.Register(r) }
