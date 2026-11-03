package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/application"
	"docarchive/internal/modules/ocr/domain"
	"docarchive/internal/platform/postgres"
)

var (
	_ application.DocumentStore = (*DocumentRepository)(nil)
	_ application.PageStore     = (*PageRepository)(nil)
)

// DocumentRepository persists OCR pipeline state on documents.
type DocumentRepository struct {
	db postgres.Querier
}

// NewDocumentRepository builds the documents adapter.
func NewDocumentRepository(db postgres.Querier) *DocumentRepository {
	return &DocumentRepository{db: db}
}

// GetOriginal returns the MinIO key + content type for the upload original.
func (r *DocumentRepository) GetOriginal(ctx context.Context, docID uuid.UUID) (string, string, string, error) {
	var key, ctype, name string
	err := r.db.QueryRow(ctx, `SELECT object_key, content_type, filename FROM documents WHERE id = $1`, docID).
		Scan(&key, &ctype, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", kernel.ErrNotFound
	}
	return key, ctype, name, err
}

// SetPages records the detected page count.
func (r *DocumentRepository) SetPages(ctx context.Context, q postgres.Querier, docID uuid.UUID, pageCount int) error {
	_, err := q.Exec(ctx, `UPDATE documents SET page_count = $2, updated_at = now() WHERE id = $1`, docID, pageCount)
	return err
}

// SetStatus advances the pipeline status with optimistic from-state guard.
func (r *DocumentRepository) SetStatus(ctx context.Context, q postgres.Querier, docID uuid.UUID, from, to string) error {
	tag, err := q.Exec(ctx, `UPDATE documents SET status = $3, updated_at = now() WHERE id = $1 AND status = $2`, docID, from, to)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("document %s not in %s: %w", docID, from, kernel.ErrInvalidState)
	}
	return nil
}

// Fail marks the document failed with a machine-readable last error.
// lastError is stored on the job row by the queue; documents have no
// last_error column (00001), so the reason is encoded in status only and
// the job row keeps the detail. The unreadable_file code travels in the
// returned error chain for the handler log.
func (r *DocumentRepository) Fail(ctx context.Context, q postgres.Querier, docID uuid.UUID, lastError string) error {
	tag, err := q.Exec(ctx, `UPDATE documents SET status = 'failed', updated_at = now() WHERE id = $1`, docID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	_ = lastError
	return nil
}

// PageRepository persists pages rows (render placeholders + OCR output).
type PageRepository struct {
	db postgres.Querier
}

// NewPageRepository builds the pages adapter.
func NewPageRepository(db postgres.Querier) *PageRepository {
	return &PageRepository{db: db}
}

// UpsertPages writes one row per page (image_key placeholder + OCR columns).
func (r *PageRepository) UpsertPages(ctx context.Context, q postgres.Querier, docID uuid.UUID, pages []application.PageRow) error {
	for _, p := range pages {
		linesJSON, err := json.Marshal(ocrLinesJSON(p.OCRLines))
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO pages (document_id, page_no, image_key, ocr_text, ocr_lines, ocr_confidence, lang)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (document_id, page_no) DO UPDATE SET
				image_key = EXCLUDED.image_key,
				ocr_text = COALESCE(EXCLUDED.ocr_text, pages.ocr_text),
				ocr_lines = COALESCE(EXCLUDED.ocr_lines, pages.ocr_lines),
				ocr_confidence = COALESCE(EXCLUDED.ocr_confidence, pages.ocr_confidence),
				lang = COALESCE(EXCLUDED.lang, pages.lang)`,
			docID, p.PageNo, p.ImageKey, nullIfEmpty(p.OCRText), nullIfJSON(linesJSON),
			nullIfConf(p.Confidence), nullIfEmpty(p.Lang)); err != nil {
			return err
		}
	}
	return nil
}

// OCRText concatenates ocr_text of the first limitPages pages (0 = all).
func (r *PageRepository) OCRText(ctx context.Context, docID uuid.UUID, limitPages int) (string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT coalesce(ocr_text,'') FROM pages
		WHERE document_id = $1 ORDER BY page_no`+limitClause(limitPages), docID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var sb []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return "", err
		}
		sb = append(sb, t)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	out := ""
	for i, s := range sb {
		if i > 0 {
			out += "\n"
		}
		out += s
	}
	return out, nil
}

type ocrLineJSON struct {
	Text       string  `json:"text"`
	BBox       [4]int  `json:"bbox"`
	Confidence float64 `json:"confidence"`
}

func ocrLinesJSON(lines []domain.Line) []ocrLineJSON {
	out := make([]ocrLineJSON, 0, len(lines))
	for _, l := range lines {
		out = append(out, ocrLineJSON{Text: l.Text, BBox: l.BBox, Confidence: l.Confidence})
	}
	return out
}

func limitClause(n int) string {
	if n > 0 {
		return fmt.Sprintf(" LIMIT %d", n)
	}
	return ""
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullIfJSON(b []byte) any {
	if string(b) == "[]" || string(b) == "null" {
		return nil
	}
	return b
}

func nullIfConf(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}
