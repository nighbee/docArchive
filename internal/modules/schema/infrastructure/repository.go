// Package infrastructure holds outbound adapters for schema (PostgreSQL, MinIO, external engines) that implement application ports.
package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/application"
	"docarchive/internal/modules/schema/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

var (
	_ application.SchemaRepository  = (*SchemaRepository)(nil)
	_ application.ReprocessPlanner  = (*SchemaRepository)(nil)
	_ application.ExtractEnqueuer   = (*ExtractEnqueuer)(nil)
)

// SchemaRepository is the pgx adapter. Schemas are immutable: only Create
// and Activate (which flips is_active; the partial unique index
// extraction_schemas_one_active enforces one active version per name).
type SchemaRepository struct {
	db postgres.Querier
}

// NewSchemaRepository binds the adapter to a pool (or tx in tests).
func NewSchemaRepository(db postgres.Querier) *SchemaRepository {
	return &SchemaRepository{db: db}
}

// MaxVersion returns the current max version for a name (0 when none).
func (r *SchemaRepository) MaxVersion(ctx context.Context, name string) (int, error) {
	var v int
	err := r.db.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM extraction_schemas WHERE name = $1`, name).Scan(&v)
	return v, err
}

// Create persists one immutable schema version.
func (r *SchemaRepository) Create(ctx context.Context, s *domain.Schema) error {
	js, err := json.Marshal(s.JSONSchema)
	if err != nil {
		return fmt.Errorf("schema: marshal json_schema: %w", err)
	}
	hints, err := json.Marshal(s.FieldHints)
	if err != nil {
		return fmt.Errorf("schema: marshal field_hints: %w", err)
	}
	if s.FieldHints == nil {
		hints = []byte("{}")
	}
	_, err = r.db.Exec(ctx, `
		INSERT INTO extraction_schemas
		  (id, name, version, json_schema, prompt_template, is_active, created_by,
		   description, doc_types, confidence_threshold, required_fields, field_hints)
		VALUES ($1, $2, $3, $4, '', false, $5, $6, $7, $8, $9, $10)`,
		s.ID, s.Name, s.Version, js, s.CreatedBy,
		nullIfEmpty(s.Description), s.DocTypes, s.ConfidenceThreshold, s.RequiredFields, hints)
	return err
}

// Get loads one schema version by id.
func (r *SchemaRepository) Get(ctx context.Context, id uuid.UUID) (*domain.Schema, error) {
	s, err := scanSchema(r.db.QueryRow(ctx, `
		SELECT id, name, version, COALESCE(description,''), COALESCE(doc_types,'{}'),
		       COALESCE(confidence_threshold, 0.85), COALESCE(required_fields,'{}'),
		       json_schema, COALESCE(field_hints,'{}'),
		       is_active, created_by, created_at
		FROM extraction_schemas WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.ErrNotFound
	}
	return s, err
}

// List returns schemas newest-first (per spec "newest first").
func (r *SchemaRepository) List(ctx context.Context, limit int) ([]domain.Schema, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, name, version, COALESCE(description,''), COALESCE(doc_types,'{}'),
		       COALESCE(confidence_threshold, 0.85), COALESCE(required_fields,'{}'),
		       json_schema, COALESCE(field_hints,'{}'),
		       is_active, created_by, created_at
		FROM extraction_schemas
		ORDER BY created_at DESC, version DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Schema
	for rows.Next() {
		s, err := scanSchema(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.Schema{}
	}
	return out, nil
}

// Activate flips is_active to this version. The partial unique index makes
// the flip atomic; only one writer wins under concurrency.
func (r *SchemaRepository) Activate(ctx context.Context, id uuid.UUID) (*domain.Schema, error) {
	if _, err := r.Get(ctx, id); err != nil {
		return nil, err
	}
	// Single statement keeps the (name, is_active) invariant under races:
	// every version except this one goes inactive first, then this one wins.
	tag, err := r.db.Exec(ctx, `
		WITH target AS (SELECT name FROM extraction_schemas WHERE id = $1)
		UPDATE extraction_schemas e
		SET is_active = (e.id = $1)
		FROM target t WHERE e.name = t.name`, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, kernel.ErrNotFound
	}
	return r.Get(ctx, id)
}

// PlanReprocess selects document ids needing fresh extract jobs.
// missing_only: documents with no extraction on the new schema version.
// all: every document in the archive.
func (r *SchemaRepository) PlanReprocess(ctx context.Context, schemaID uuid.UUID, mode domain.ReprocessMode) ([]uuid.UUID, error) {
	var rows pgx.Rows
	var err error
	switch mode {
	case domain.ReprocessMissingOnly:
		rows, err = r.db.Query(ctx, `
			SELECT d.id FROM documents d
			WHERE NOT EXISTS (
				SELECT 1 FROM extractions e
				WHERE e.document_id = d.id AND e.schema_id = $1
			)`, schemaID)
	case domain.ReprocessAll:
		rows, err = r.db.Query(ctx, `SELECT id FROM documents`)
	default:
		return nil, kernel.BadRequest("unsupported reprocess mode")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func scanSchema(row pgx.Row) (*domain.Schema, error) {
	var s domain.Schema
	var js, hints []byte
	var createdBy *uuid.UUID
	err := row.Scan(
		&s.ID, &s.Name, &s.Version, &s.Description, &s.DocTypes,
		&s.ConfidenceThreshold, &s.RequiredFields,
		&js, &hints,
		&s.IsActive, &createdBy, &s.CreatedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(js, &s.JSONSchema); err != nil {
		return nil, fmt.Errorf("schema: decode json_schema: %w", err)
	}
	s.FieldHints = map[string]string{}
	if len(hints) > 0 {
		_ = json.Unmarshal(hints, &s.FieldHints)
	}
	s.CreatedBy = createdBy
	if s.DocTypes == nil {
		s.DocTypes = []string{}
	}
	if s.RequiredFields == nil {
		s.RequiredFields = []string{}
	}
	return &s, nil
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// ExtractEnqueuer schedules one extract job per document with a dedup key
// that carries the new schema version, so re-runs are never skipped as
// duplicates of earlier-version extracts.
type ExtractEnqueuer struct {
	q postgres.Querier
}

// NewExtractEnqueuer binds the enqueue adapter to a pool or tx.
func NewExtractEnqueuer(q postgres.Querier) *ExtractEnqueuer { return &ExtractEnqueuer{q: q} }

// EnqueueExtracts inserts extract jobs for docs; already-queued dedup keys
// are no-ops (ON CONFLICT DO NOTHING), and the returned count is best-effort.
func (e *ExtractEnqueuer) EnqueueExtracts(ctx context.Context, docs []uuid.UUID, schemaID uuid.UUID) (int, error) {
	queued := 0
	for _, docID := range docs {
		payload := map[string]any{"document_id": docID.String(), "schema_id": schemaID.String()}
		dedup := "extract:" + docID.String() + ":" + schemaID.String()
		if err := queue.Enqueue(ctx, e.q, queue.KindExtract, payload, dedup); err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}
