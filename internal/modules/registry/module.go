// Package registry wires cases, search, stats and exports: repositories,
// use cases and HTTP handlers plus the export job handler for the LLM worker.
// Only internal/app instantiates the adapters.
package registry

import (
	"context"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/infrastructure"
	registryhttp "docarchive/internal/modules/registry/transport/http"
	"docarchive/internal/modules/registry/transport/jobs"
	"docarchive/internal/platform/postgres"
)

// Module is the wired registry.
type Module struct {
	Cases   *application.CaseService
	Search  *application.SearchService
	Stats   *application.StatsService
	Exports *application.ExportService

	handler   *registryhttp.Handler
	jobs      *jobs.Handler
	casesRepo application.CaseRepository
}

// Deps are the platform pieces the registry needs beyond the pool.
type Deps struct {
	Pool  *pgxpool.Pool
	Audit application.Auditor
	Queue application.Enqueuer
	Store application.ObjectStore
}

// New wires repositories, services and transports.
func New(d Deps) *Module {
	cases := infrastructure.NewCaseRepository(d.Pool)
	search := infrastructure.NewSearchRepository(d.Pool)
	stats := infrastructure.NewStatsRepository(d.Pool)
	exports := infrastructure.NewExportRepository(d.Pool)

	caseSvc := application.NewCaseService(cases, postgres.BeginPool(d.Pool), d.Audit)
	searchSvc := application.NewSearchService(search)
	statsSvc := application.NewStatsService(stats)
	exportSvc := application.NewExportService(exports, cases, postgres.BeginPool(d.Pool), d.Queue, d.Store).WithAudit(d.Audit)
	return &Module{
		Cases: caseSvc, Search: searchSvc, Stats: statsSvc, Exports: exportSvc,
		handler: registryhttp.NewHandler(caseSvc, searchSvc, statsSvc, exportSvc),
		jobs:    jobs.NewHandler(exportSvc), casesRepo: cases,
	}
}

// RegisterProtected mounts /cases, /search, /stats/summary, /exports.
func (m *Module) RegisterProtected(r fiber.Router) { m.handler.Register(r) }

// ExportJobHandler serves queue.KindExport in the LLM worker.
func (m *Module) ExportJobHandler() *jobs.Handler { return m.jobs }

// CaseRefresher is the review-facing port: refresh denormalized case columns
// after approve. Exported so Module.CaseRefresher can return it without
// leaking the unexported adapter (revive unexported-return).
type CaseRefresher interface {
	RefreshAfterExtraction(ctx context.Context, tx application.DB, extractionID uuid.UUID) (*uuid.UUID, error)
}

// CaseRefresher adapts the registry repository to the review port.
func (m *Module) CaseRefresher() CaseRefresher {
	return &caseRefresher{repo: m.casesRepo}
}

type caseRefresher struct {
	repo application.CaseRepository
}

// RefreshAfterExtraction implements review CaseRefresher via the repository.
func (c *caseRefresher) RefreshAfterExtraction(ctx context.Context, tx application.DB, extractionID uuid.UUID) (*uuid.UUID, error) {
	return c.repo.RefreshAfterExtraction(ctx, tx, extractionID)
}

// StatsInvalidator is the review-facing cache-reset port, exported so
// Module.StatsInvalidator does not leak the unexported adapter.
type StatsInvalidator interface {
	Invalidate()
}

// StatsInvalidator exposes the stats cache reset for review approval.
func (m *Module) StatsInvalidator() StatsInvalidator {
	return &statsInvalidator{svc: m.Stats}
}

type statsInvalidator struct {
	svc *application.StatsService
}

// Invalidate clears the cached stats summary.
func (s *statsInvalidator) Invalidate() { s.svc.Invalidate() }
