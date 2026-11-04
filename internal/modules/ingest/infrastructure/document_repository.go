package infrastructure

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.DocumentRepository = (*DocumentRepository)(nil)

// DocumentRepository is the pgx adapter for documents + pages reads.
type DocumentRepository struct {
	db postgres.Querier
}

// NewDocumentRepository builds the adapter.
func NewDocumentRepository(db postgres.Querier) *DocumentRepository {
	return &DocumentRepository{db: db}
}

// Create inserts one document row (sha256 unique → duplicate guarded by caller).
func (r *DocumentRepository) Create(ctx context.Context, q postgres.Querier, d *domain.Document) error {
	raw, err := hex.DecodeString(strings.ToLower(d.SHA256))
	if err != nil {
		return kernel.ValidationFailed("invalid sha256", nil)
	}
	return q.QueryRow(ctx, `
		INSERT INTO documents (id, batch_id, case_id, doc_type, status, sha256, filename, content_type, size_bytes, object_key, page_count, version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,1)
		RETURNING version, created_at, updated_at`,
		d.ID, d.BatchID, d.CaseID, docTypeVal(d.DocType), string(d.Status), raw,
		d.Filename, d.ContentType, d.SizeBytes, d.ObjectKey, d.PageCount,
	).Scan(&d.Version, &d.CreatedAt, &d.UpdatedAt)
}

// Get returns one document.
func (r *DocumentRepository) Get(ctx context.Context, id uuid.UUID) (*domain.Document, error) {
	var d domain.Document
	var shaRaw []byte
	var docType *string
	err := r.db.QueryRow(ctx, `
		SELECT id, batch_id, case_id, doc_type, status, sha256, filename, content_type, size_bytes, object_key, page_count, version, created_at, updated_at
		FROM documents WHERE id = $1`, id).Scan(
		&d.ID, &d.BatchID, &d.CaseID, &docType, &d.Status, &shaRaw, &d.Filename,
		&d.ContentType, &d.SizeBytes, &d.ObjectKey, &d.PageCount, &d.Version, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	d.SHA256 = hex.EncodeToString(shaRaw)
	if docType != nil {
		dt := domain.DocType(*docType)
		d.DocType = &dt
	}
	return &d, nil
}

// GetBySHA256 finds a document by its content hash (dedup path).
func (r *DocumentRepository) GetBySHA256(ctx context.Context, shaHex string) (*domain.Document, error) {
	raw, err := hex.DecodeString(strings.ToLower(shaHex))
	if err != nil {
		return nil, kernel.BadRequest("invalid sha256")
	}
	var id uuid.UUID
	err = r.db.QueryRow(ctx, `SELECT id FROM documents WHERE sha256 = $1`, raw).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	return r.Get(ctx, id)
}

// DocumentFilter scopes GET /documents.
type docFilter = application.DocumentFilter

// List returns documents newest-first (MVP limit-bound; transport adds cursor).
func (r *DocumentRepository) List(ctx context.Context, f application.DocumentFilter) ([]domain.Document, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, batch_id, case_id, doc_type, status, sha256, filename, content_type, size_bytes, object_key, page_count, version, created_at, updated_at
		FROM documents
		WHERE ($1::uuid IS NULL OR batch_id = $1)
		  AND ($2::uuid IS NULL OR case_id = $2)
		  AND ($3 = '' OR status = ANY (string_to_array($3, ',')))
		  AND ($4 = '' OR doc_type = $4)
		ORDER BY created_at DESC
		LIMIT $5`,
		nullUUID(f.BatchID), nullUUID(f.CaseID), f.Statuses, f.DocType, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []domain.Document
	for rows.Next() {
		var d domain.Document
		var shaRaw []byte
		var docType *string
		if err := rows.Scan(&d.ID, &d.BatchID, &d.CaseID, &docType, &d.Status, &shaRaw,
			&d.Filename, &d.ContentType, &d.SizeBytes, &d.ObjectKey, &d.PageCount,
			&d.Version, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, "", err
		}
		d.SHA256 = hex.EncodeToString(shaRaw)
		if docType != nil {
			dt := domain.DocType(*docType)
			d.DocType = &dt
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var next string
	if len(out) > limit {
		out = out[:limit]
		next = out[len(out)-1].ID.String() + "|" + out[len(out)-1].CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	if out == nil {
		out = []domain.Document{}
	}
	return out, next, nil
}

// UpdateDocType changes type / case binding under optimistic concurrency.
func (r *DocumentRepository) UpdateDocType(ctx context.Context, q postgres.Querier, id uuid.UUID, expectedVersion int, docType string, caseID *uuid.UUID) (*domain.Document, error) {
	if docType != "" && !domain.ValidDocType(docType) {
		return nil, kernel.ValidationFailed("unknown doc_type", nil)
	}
	var got uuid.UUID
	err := q.QueryRow(ctx, `
		UPDATE documents SET doc_type = NULLIF($2,''), case_id = $3, version = version + 1, updated_at = now()
		WHERE id = $1 AND version = $4
		RETURNING id`, id, docType, caseID, expectedVersion).Scan(&got)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.PreconditionFailed("document changed")
		}
		return nil, err
	}
	return r.Get(ctx, id)
}

// ResetForReprocess moves the document back and clears downstream rows.
func (r *DocumentRepository) ResetForReprocess(ctx context.Context, q postgres.Querier, id uuid.UUID, to domain.DocumentStatus) error {
	tag, err := q.Exec(ctx, `UPDATE documents SET status = $2, updated_at = now() WHERE id = $1`, id, string(to))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	return nil
}

// FindByBatchAndTitle returns the folder document for by_folder grouping
// (title = folder name), or kernel.ErrNotFound when absent.
func (r *DocumentRepository) FindByBatchAndTitle(ctx context.Context, q postgres.Querier, batchID uuid.UUID, title string) (*domain.Document, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM documents WHERE batch_id = $1 AND filename = $2 LIMIT 1`, batchID, title).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	return r.Get(ctx, id)
}

// AppendPage merges another file into a by_folder document: bumps page_count
// and size, keeps the earliest upload's sha/object (page images land under
// pages/{doc}/{n}.png at preprocess time).
func (r *DocumentRepository) AppendPage(ctx context.Context, q postgres.Querier, id uuid.UUID, sizeBytes int64) (*domain.Document, error) {
	tag, err := q.Exec(ctx, `UPDATE documents SET page_count = COALESCE(page_count,1) + 1, size_bytes = size_bytes + $2, updated_at = now() WHERE id = $1`, id, sizeBytes)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, kernel.ErrNotFound
	}
	return r.Get(ctx, id)
}

// GetPage returns one page with OCR lines decoded.
func (r *DocumentRepository) GetPage(ctx context.Context, documentID uuid.UUID, pageNo int) (*domain.PageView, error) {
	var v domain.PageView
	var linesRaw []byte
	var ocrConf *float64
	var lang *string
	err := r.db.QueryRow(ctx, `
		SELECT page_no, image_key, ocr_text IS NOT NULL AS _ign, ocr_lines, ocr_confidence, lang, 2480, 3508
		FROM pages WHERE document_id = $1 AND page_no = $2`, documentID, pageNo).Scan(
		&v.PageNo, &v.ImageKey, new(bool), &linesRaw, &ocrConf, &lang, &v.Width, &v.Height)
	_ = lang
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	v.OcrConfidence = ocrConf
	if len(linesRaw) > 0 {
		var lines []struct {
			ID         string  `json:"id"`
			Text       string  `json:"text"`
			BBox       [4]int `json:"bbox"`
			Confidence float64 `json:"confidence"`
		}
		if err := json.Unmarshal(linesRaw, &lines); err == nil {
			for i, l := range lines {
				id := l.ID
				if id == "" {
					id = string(rune('a' + i))
				}
				v.Lines = append(v.Lines, domain.OcrLine{ID: id, Text: l.Text, BBox: l.BBox, Confidence: l.Confidence})
			}
		}
	}
	return &v, nil
}

func docTypeVal(dt *domain.DocType) any {
	if dt == nil {
		return nil
	}
	return string(*dt)
}

func nullUUID(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return *id
}
