// Package application implements the schema use cases and declares the ports (interfaces) it needs from infrastructure.
package application

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
)

// SchemaRepository persists extraction schemas. Implemented in infrastructure.
type SchemaRepository interface {
	MaxVersion(ctx context.Context, name string) (int, error)
	Create(ctx context.Context, s *domain.Schema) error
	Get(ctx context.Context, id uuid.UUID) (*domain.Schema, error) // kernel.ErrNotFound if absent
	List(ctx context.Context, limit int) ([]domain.Schema, error)  // newest first
	Activate(ctx context.Context, id uuid.UUID) (*domain.Schema, error)
}

// ReprocessPlanner selects documents that need fresh extract jobs after a
// schema activation. Implemented in infrastructure.
type ReprocessPlanner interface {
	PlanReprocess(ctx context.Context, schemaID uuid.UUID, mode domain.ReprocessMode) ([]uuid.UUID, error)
}

// ExtractEnqueuer schedules one extract job per document.
type ExtractEnqueuer interface {
	EnqueueExtracts(ctx context.Context, docs []uuid.UUID, schemaID uuid.UUID) (int, error)
}

// Service orchestrates schema versioning + activate fan-out.
type Service struct {
	repo     SchemaRepository
	planner  ReprocessPlanner
	enqueuer ExtractEnqueuer

	auditPool postgres.Beginner
	audit     auditlog.WriteFunc
}

// NewService wires the schema use case. enqueuer is required for activate;
// pass nil only in read-only test doubles that never activate.
func NewService(repo SchemaRepository, planner ReprocessPlanner, enqueuer ExtractEnqueuer) *Service {
	return &Service{repo: repo, planner: planner, enqueuer: enqueuer}
}

// WithAudit enables the schema journal (schema.create / schema.activate).
func (s *Service) WithAudit(pool postgres.Beginner, w auditlog.WriteFunc) *Service {
	s.auditPool = pool
	s.audit = w
	return s
}

// Create validates input and persists the next version (max+1 per name).
func (s *Service) Create(ctx context.Context, in domain.NewSchemaInput) (*domain.Schema, error) {
	name := in.Name
	maxV, err := s.repo.MaxVersion(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("schema: max version of %q: %w", name, err)
	}
	schema, err := domain.NewSchema(maxV+1, in)
	if err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, schema); err != nil {
		return nil, fmt.Errorf("schema: create version %d of %q: %w", schema.Version, schema.Name, err)
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "schema.create", "schema", schema.ID.String(),
		map[string]any{"name": schema.Name, "version": schema.Version}); err != nil {
		return nil, err
	}
	return schema, nil
}

// List returns schemas newest-first (is_active flag included).
func (s *Service) List(ctx context.Context, limit int) ([]domain.Schema, error) {
	limit = kernel.ClampLimit(limit)
	out, err := s.repo.List(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("schema: list: %w", err)
	}
	if out == nil {
		out = []domain.Schema{}
	}
	return out, nil
}

// Activate flips is_active (partial unique index guards concurrency) and,
// unless mode is none, enqueues extract jobs with dedup keys that carry the
// new schema version so reruns are never skipped as duplicates.
func (s *Service) Activate(ctx context.Context, id uuid.UUID, mode domain.ReprocessMode) (*domain.Schema, int, error) {
	activated, n, err := s.activate(ctx, id, mode)
	if err != nil {
		return nil, 0, err
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "schema.activate", "schema", activated.ID.String(),
		map[string]any{"name": activated.Name, "version": activated.Version, "reprocess_mode": string(mode), "jobs_queued": n}); err != nil {
		return nil, 0, err
	}
	return activated, n, nil
}

func (s *Service) activate(ctx context.Context, id uuid.UUID, mode domain.ReprocessMode) (activated *domain.Schema, jobsQueued int, err error) {
	activated, err = s.repo.Activate(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	if mode == domain.ReprocessNone {
		return activated, 0, nil
	}
	if s.planner == nil || s.enqueuer == nil {
		return nil, 0, kernel.Internal("schema: reprocess planner not configured")
	}
	docs, err := s.planner.PlanReprocess(ctx, activated.ID, mode)
	if err != nil {
		return nil, 0, fmt.Errorf("schema: plan reprocess %s: %w", mode, err)
	}
	if len(docs) == 0 {
		return activated, 0, nil
	}
	n, err := s.enqueuer.EnqueueExtracts(ctx, docs, activated.ID)
	if err != nil {
		return nil, 0, fmt.Errorf("schema: enqueue %d extracts: %w", len(docs), err)
	}
	return activated, n, nil
}

// CreatedBy converts the auth caller into the schema creator FK. A nil
// actor means "no creator recorded".
func CreatedBy(actorID uuid.UUID) *uuid.UUID {
	if actorID == uuid.Nil {
		return nil
	}
	return &actorID
}

// SchemaJSON is a helper for tests seeding json_schema payloads.
func SchemaJSON(t string) json.RawMessage { return json.RawMessage(t) }
