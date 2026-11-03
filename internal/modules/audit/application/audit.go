// Package application holds audit use cases: append-only writes + filtered
// reads. It depends on domain + kernel only.
package application

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/modules/audit/domain"
	"docarchive/internal/platform/postgres"
)

// Store persists audit entries.
type Store interface {
	Append(ctx context.Context, tx postgres.Querier, e domain.Entry) error
	List(ctx context.Context, f domain.Filter) ([]domain.Entry, string, error)
}

// Service writes audit entries and serves the filtered list.
type Service struct {
	store Store
}

func NewService(store Store) *Service { return &Service{store: store} }

// Write appends one entry in tx (call from every mutating service).
// requestID threads the caller's X-Request-Id for traceability.
func (s *Service) Write(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	return s.store.Append(ctx, tx, domain.Entry{
		ActorID: actor, Action: action, Entity: entity, EntityID: entityID, Diff: diff,
	})
}

// List returns filtered entries with a next cursor.
func (s *Service) List(ctx context.Context, f domain.Filter) ([]domain.Entry, string, error) {
	return s.store.List(ctx, f)
}
