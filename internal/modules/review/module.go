// Package review wires the review queue: repository, service and HTTP transport.
// Only internal/app instantiates the adapters.
package review

import (
	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/registry"
	"docarchive/internal/modules/review/application"
	"docarchive/internal/modules/review/infrastructure"
	reviewhttp "docarchive/internal/modules/review/transport/http"
	"docarchive/internal/platform/postgres"
)

// Module is the wired review queue.
type Module struct {
	Service *application.Service
	http    *reviewhttp.Handler
}

// Deps are the platform pieces review needs beyond the pool.
type Deps struct {
	Pool  *pgxpool.Pool
	Audit application.Auditor
	// Cases refreshes the registry row after approve. It defaults to the
	// registry module's RefreshAfterExtraction (same signature via the
	// CaseRepository port), so callers normally leave it nil.
	Cases application.CaseRefresher
	Stats application.StatsInvalidator
}

// New wires the repository, service and transport. Pass the registry module's
// StatsInvalidator so approve clears the cached stats summary, and its
// CaseRefresher so approve updates the registry row.
func New(d Deps, reg *registry.Module) *Module {
	repo := infrastructure.NewReviewRepository(d.Pool)
	stats := d.Stats
	cases := d.Cases
	if reg != nil {
		if stats == nil {
			stats = reg.StatsInvalidator()
		}
		if cases == nil {
			cases = reg.CaseRefresher()
		}
	}
	svc := application.NewService(repo, postgres.BeginPool(d.Pool), d.Audit, cases, stats)
	return &Module{Service: svc, http: reviewhttp.NewHandler(svc)}
}

// RegisterProtected mounts /review-tasks + PATCH /extractions/:id/fields.
func (m *Module) RegisterProtected(r fiber.Router) { m.http.Register(r) }
