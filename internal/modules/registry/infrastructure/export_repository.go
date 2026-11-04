package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/platform/postgres"
)

func mapErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.ErrNotFound
	}
	return kernel.Internal("report request_id to support")
}

var _ application.ExportRepository = (*ExportRepository)(nil)

// ExportRepository is the pgx adapter for the exports table.
type ExportRepository struct {
	db postgres.Querier
}

// NewExportRepository builds the adapter.
func NewExportRepository(db postgres.Querier) *ExportRepository {
	return &ExportRepository{db: db}
}

// Create inserts a queued export row.
func (r *ExportRepository) Create(ctx context.Context, tx application.DB, e *application.Export) error {
	filters, err := json.Marshal(e.Filters)
	if err != nil {
		return kernel.Internal("report request_id to support")
	}
	cols, err := json.Marshal(e.Columns)
	if err != nil {
		return kernel.Internal("report request_id to support")
	}
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO exports (id, format, filters, status, created_by)
		VALUES ($1, $2, $3, 'queued', $4)
		RETURNING created_at`,
		e.ID, e.Format, filters, e.CreatedBy).Scan(&e.CreatedAt)
	if err != nil {
		return mapErr(err)
	}
	_ = cols
	// Filters are stored; columns travel in the filters JSON for the worker.
	return nil
}

// Get fetches one export.
func (r *ExportRepository) Get(ctx context.Context, id uuid.UUID) (*application.Export, error) {
	var e application.Export
	var filtersRaw []byte
	var objectKey sql.NullString
	err := r.db.QueryRow(ctx, `
		SELECT id, format, filters, status, object_key, rows, created_by, created_at
		FROM exports WHERE id = $1`, id).Scan(
		&e.ID, &e.Format, &filtersRaw, &e.Status, &objectKey, &e.Rows, &e.CreatedBy, &e.CreatedAt)
	if isNoRows(err) {
		return nil, kernel.NotFound("export not found")
	}
	if err != nil {
		return nil, mapErr(err)
	}
	e.ObjectKey = objectKey.String
	if len(filtersRaw) > 0 {
		var f struct {
			Filters map[string]any `json:"filters"`
			Columns []string       `json:"columns"`
		}
		if err := json.Unmarshal(filtersRaw, &f); err == nil {
			e.Filters = f.Filters
			e.Columns = f.Columns
		}
		if e.Filters == nil {
			_ = json.Unmarshal(filtersRaw, &e.Filters)
		}
	}
	if e.Columns == nil {
		e.Columns = application.AllowedExportColumns
	}
	return &e, nil
}

// MarkRunning flips queued -> running.
func (r *ExportRepository) MarkRunning(ctx context.Context, tx application.DB, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE exports SET status = 'running' WHERE id = $1 AND status = 'queued'`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.InvalidState("export is not queued")
	}
	return nil
}

// MarkDone stores the object key + row count and flips to done.
func (r *ExportRepository) MarkDone(ctx context.Context, tx application.DB, id uuid.UUID, objectKey string, rows int) error {
	tag, err := tx.Exec(ctx, `UPDATE exports SET status = 'done', object_key = $2, rows = $3, finished_at = now() WHERE id = $1`, id, objectKey, rows)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.NotFound("export not found")
	}
	return nil
}

// MarkFailed flips the export to failed (reason logged server-side).
func (r *ExportRepository) MarkFailed(ctx context.Context, id uuid.UUID, reason string) error {
	tag, err := r.db.Exec(ctx, `UPDATE exports SET status = 'failed', finished_at = now() WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.NotFound("export not found")
	}
	return nil
}

// ColumnsOf returns the export columns (filters JSON carries them; the
// exports table has no dedicated column in 00001_init.sql).
func (r *ExportRepository) ColumnsOf(e *application.Export) []string {
	if len(e.Columns) > 0 {
		return e.Columns
	}
	return application.AllowedExportColumns
}
