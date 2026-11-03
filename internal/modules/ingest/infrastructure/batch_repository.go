package infrastructure

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.BatchRepository = (*BatchRepository)(nil)

type BatchRepository struct {
	db postgres.Querier
}

func NewBatchRepository(db postgres.Querier) *BatchRepository {
	return &BatchRepository{db: db}
}

func (r *BatchRepository) Create(ctx context.Context, b *domain.Batch) error {
	// A nil schema_id falls back to the currently active extraction schema.
	return r.db.QueryRow(ctx, `
		INSERT INTO batches (id, name, status, grouping, tags, schema_id, created_by)
		VALUES ($1, $2, $3, $4, $5,
		        COALESCE($6, (SELECT id FROM extraction_schemas WHERE is_active ORDER BY created_at DESC LIMIT 1)),
		        $7)
		RETURNING schema_id, created_at, updated_at`,
		b.ID, b.Name, b.Status, b.Grouping, b.Tags, b.SchemaID, b.CreatedBy,
	).Scan(&b.SchemaID, &b.CreatedAt, &b.UpdatedAt)
}

func (r *BatchRepository) Get(ctx context.Context, id uuid.UUID) (*domain.Batch, error) {
	var b domain.Batch
	err := r.db.QueryRow(ctx, `
		SELECT id, name, status, grouping, tags, schema_id, created_by, created_at, updated_at
		FROM batches WHERE id = $1`, id,
	).Scan(&b.ID, &b.Name, &b.Status, &b.Grouping, &b.Tags, &b.SchemaID, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.ErrNotFound
	}
	return &b, err
}

// Close moves an open batch to processing.
func (r *BatchRepository) Close(ctx context.Context, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx, `UPDATE batches SET status = 'processing', updated_at = now() WHERE id = $1 AND status = 'open'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, gerr := r.Get(ctx, id); gerr != nil {
			return gerr
		}
		return kernel.InvalidState("batch is not open")
	}
	return nil
}

func (r *BatchRepository) CountDocumentsByStatus(ctx context.Context, batchID uuid.UUID) (map[string]int, error) {
	rows, err := r.db.Query(ctx, `SELECT status, count(*) FROM documents WHERE batch_id = $1 GROUP BY status`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

// List returns batch summaries newest-first (MVP: limit-bound; cursor via
// kernel helpers layered in transport when needed).
func (r *BatchRepository) List(ctx context.Context, status string, limit int) ([]domain.Batch, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, name, status, grouping, tags, schema_id, created_by, created_at, updated_at
		FROM batches
		WHERE ($1 = '' OR status = $1)
		ORDER BY created_at DESC
		LIMIT $2`, status, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Batch
	for rows.Next() {
		var b domain.Batch
		if err := rows.Scan(&b.ID, &b.Name, &b.Status, &b.Grouping, &b.Tags, &b.SchemaID, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if out == nil {
		out = []domain.Batch{}
	}
	return out, rows.Err()
}
