package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/extraction/application"
	"docarchive/internal/modules/extraction/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.DocumentReader = (*Repository)(nil)
var _ application.ExtractionStore = (*Repository)(nil)
var _ application.PageTextReader = (*Repository)(nil)

// Repository is the extraction Postgres adapter: schema reads, OCR text,
// doc_type persistence, extraction upserts, review tasks.
type Repository struct {
	db postgres.Querier
}

// NewRepository builds the extraction adapter.
func NewRepository(db postgres.Querier) *Repository { return &Repository{db: db} }

// OCRText returns concatenated page text (limitPages 0 = all).
func (r *Repository) OCRText(ctx context.Context, docID uuid.UUID) (string, error) {
	return ocrText(ctx, r.db, docID, 0)
}

// OCRPages returns per-page OCR text in page order (application.PageTextReader).
func (r *Repository) OCRPages(ctx context.Context, docID uuid.UUID) ([]domain.PageText, error) {
	rows, err := r.db.Query(ctx, `SELECT page_no, coalesce(ocr_text,'') FROM pages WHERE document_id = $1 ORDER BY page_no`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []domain.PageText
	for rows.Next() {
		var p domain.PageText
		if err := rows.Scan(&p.PageNo, &p.Text); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

// ActiveSchema returns the active extraction schema.
func (r *Repository) ActiveSchema(ctx context.Context) (application.Schema, error) {
	return r.scanSchema(ctx, `SELECT id, name, version, json_schema, required_fields, field_hints, doc_types, confidence_threshold
		FROM extraction_schemas WHERE is_active ORDER BY created_at DESC LIMIT 1`)
}

// SchemaByID returns an explicit schema version.
func (r *Repository) SchemaByID(ctx context.Context, id uuid.UUID) (application.Schema, error) {
	return r.scanSchemaID(ctx, id)
}

func (r *Repository) scanSchema(ctx context.Context, sql string, args ...any) (application.Schema, error) {
	var s application.Schema
	var rawSchema, rawHints []byte
	var threshold *float64
	err := r.db.QueryRow(ctx, sql, args...).Scan(
		&s.ID, &s.Name, &s.Version, &rawSchema, &s.RequiredFields, &rawHints, &s.DocTypes, &threshold)
	if errors.Is(err, pgx.ErrNoRows) {
		return application.Schema{}, kernel.ErrNotFound
	}
	if err != nil {
		return application.Schema{}, err
	}
	if err := json.Unmarshal(rawSchema, &s.JSONSchema); err != nil {
		return application.Schema{}, err
	}
	if len(rawHints) > 0 {
		if err := json.Unmarshal(rawHints, &s.FieldHints); err != nil {
			return application.Schema{}, err
		}
	}
	if s.FieldHints == nil {
		s.FieldHints = map[string]string{}
	}
	if threshold != nil {
		s.ConfidenceThreshold = *threshold
	}
	return s, nil
}

func (r *Repository) scanSchemaID(ctx context.Context, id uuid.UUID) (application.Schema, error) {
	return r.scanSchema(ctx, `SELECT id, name, version, json_schema, required_fields, field_hints, doc_types, confidence_threshold
		FROM extraction_schemas WHERE id = $1`, id)
}

// SetDocType persists documents.doc_type + doc_type_confidence (00003).
func (r *Repository) SetDocType(ctx context.Context, q postgres.Querier, docID uuid.UUID, docType string, confidence float64) error {
	_, err := q.Exec(ctx, `UPDATE documents SET doc_type = $2, doc_type_confidence = $3, updated_at = now() WHERE id = $1`,
		docID, docType, confidence)
	return err
}

// SetStatus advances the pipeline status with optimistic from-state guard.
func (r *Repository) SetStatus(ctx context.Context, q postgres.Querier, docID uuid.UUID, from, to string) error {
	tag, err := q.Exec(ctx, `UPDATE documents SET status = $3, updated_at = now() WHERE id = $1 AND status = $2`, docID, from, to)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.Wrap(kernel.ErrInvalidState, "document not in "+from)
	}
	return nil
}

// UpsertExtraction inserts or replaces the row for (document_id, schema_id),
// marking older schema versions superseded.
func (r *Repository) UpsertExtraction(ctx context.Context, q postgres.Querier, row application.ExtractionRow) error {
	fieldsJSON, err := json.Marshal(fieldsToJSON(row.Fields))
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `
		UPDATE extractions SET status = 'superseded', updated_at = now()
		WHERE document_id = $1 AND schema_id <> $2 AND status <> 'superseded'`, row.DocumentID, row.SchemaID)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `
		INSERT INTO extractions (document_id, schema_id, fields, overall_confidence, model, status, auto_approved, prompt_tokens, completion_tokens)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (document_id, schema_id) DO UPDATE SET
			fields = EXCLUDED.fields,
			overall_confidence = EXCLUDED.overall_confidence,
			model = EXCLUDED.model,
			status = EXCLUDED.status,
			auto_approved = EXCLUDED.auto_approved,
			prompt_tokens = EXCLUDED.prompt_tokens,
			completion_tokens = EXCLUDED.completion_tokens,
			updated_at = now()`,
		row.DocumentID, row.SchemaID, fieldsJSON, row.OverallConfidence,
		row.Model, row.Status, row.AutoApproved, row.PromptTokens, row.CompletionTokens)
	return err
}

// CreateReviewTask inserts a review_tasks row (00003 lease column filled by
// the review claim path; open tasks carry NULL lease).
func (r *Repository) CreateReviewTask(ctx context.Context, q postgres.Querier, task application.ReviewTaskRow) error {
	_, err := q.Exec(ctx, `
		INSERT INTO review_tasks (extraction_id, reason, status, created_at, updated_at)
		VALUES ($1, $2, 'open', now(), now())`,
		task.ExtractionID, task.Reason)
	return err
}

// LatestExtraction is the GET /documents/{id}/extraction read model: newest
// extraction for the document with its schema tag.
type LatestExtraction struct {
	ID                uuid.UUID
	DocumentID        uuid.UUID
	SchemaID          uuid.UUID
	SchemaName        string
	SchemaVersion     int
	Model             string
	OverallConfidence float64
	Status            string
	Fields            json.RawMessage
	Version           int
	CreatedAt         time.Time
}

// GetLatestExtraction returns the newest extraction row for a document.
func (r *Repository) GetLatestExtraction(ctx context.Context, docID uuid.UUID) (*LatestExtraction, error) {
	var e LatestExtraction
	var fields []byte
	err := r.db.QueryRow(ctx, `
		SELECT e.id, e.document_id, e.schema_id, s.name, s.version, e.model,
		       e.overall_confidence, e.status, e.fields, e.version, e.created_at
		FROM extractions e JOIN extraction_schemas s ON s.id = e.schema_id
		WHERE e.document_id = $1
		ORDER BY e.created_at DESC LIMIT 1`, docID).Scan(
		&e.ID, &e.DocumentID, &e.SchemaID, &e.SchemaName, &e.SchemaVersion, &e.Model,
		&e.OverallConfidence, &e.Status, &fields, &e.Version, &e.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	e.Fields = fields
	return &e, nil
}

// fieldsToJSON renders FieldValue rows in the openapi Extraction shape.
func fieldsToJSON(fields map[string]domain.FieldValue) map[string]any {
	out := make(map[string]any, len(fields))
	for name, fv := range fields {
		entry := map[string]any{"value": fv.Value, "confidence": fv.Confidence, "status": fv.Status}
		if fv.Source != nil {
			entry["source"] = map[string]any{"page_no": fv.Source.PageNo, "quote": fv.Source.Quote}
		}
		out[name] = entry
	}
	return out
}

func ocrText(ctx context.Context, db postgres.Querier, docID uuid.UUID, limit int) (string, error) {
	sql := `SELECT coalesce(ocr_text,'') FROM pages WHERE document_id = $1 ORDER BY page_no`
	if limit > 0 {
		sql += " LIMIT " + itoa(limit)
	}
	rows, err := db.Query(ctx, sql, docID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	parts := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return "", err
		}
		parts = append(parts, t)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n"
		}
		out += p
	}
	return out, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
