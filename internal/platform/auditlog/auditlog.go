// Package auditlog lets module services append audit rows without importing
// the audit module. Services that mutate data inside their own transaction
// call the Write func with that tx; services whose repositories are not
// transaction-aware use Record, which opens a short transaction for the row.
package auditlog

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/platform/postgres"
)

// WriteFunc matches audit.Service.Write: it appends one row in tx.
type WriteFunc func(ctx context.Context, tx postgres.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error

// Record appends one audit row in its own transaction. The actor is taken
// from ctx (kernel.ActorFrom). A nil write func disables auditing, matching
// the other modules' nil-auditor test stand-ins.
//
// Limitation: the mutation this row describes was already committed by its
// repository, so the row is not atomic with it. Prefer passing the tx to the
// write func when the repository allows it.
func Record(ctx context.Context, pool postgres.Beginner, write WriteFunc, action, entity, entityID string, diff map[string]any) error {
	if write == nil {
		return nil
	}
	return postgres.WithTx(ctx, pool, func(tx postgres.Tx) error {
		return write(ctx, tx, kernel.ActorFrom(ctx), action, entity, entityID, diff)
	})
}
