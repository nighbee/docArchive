// Package application implements the ocr use cases and declares the ports (interfaces) it needs from infrastructure.
package application

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/modules/ocr/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// Recognizer is the engine port: normalize any OCR HTTP API to
// domain.PageResult. Implemented in infrastructure (devmock, paddle,
// tesseract). Timeout comes from config.OCR Timeout; blocking calls take
// ctx first.
type Recognizer interface {
	Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error)
	Name() string
}

// Rasterizer is the page-render port: it turns a PDF/TIFF original into
// real per-page PNGs (and, for PDFs, the embedded text layer of each page).
// Implemented in infrastructure against the OCR service POST /rasterize
// (PyMuPDF/Pillow; devmock in CI). Errors use domain.EngineError: Fatal for
// a corrupt/encrypted original, Retriable for 5xx/timeouts.
type Rasterizer interface {
	Rasterize(ctx context.Context, req domain.RasterizeRequest) (domain.RasterizeResult, error)
}

// DocumentStore reads upload originals and advances pipeline status.
type DocumentStore interface {
	GetOriginal(ctx context.Context, docID uuid.UUID) (objectKey, contentType, filename string, err error)
	SetPages(ctx context.Context, q postgres.Querier, docID uuid.UUID, pageCount int) error
	SetStatus(ctx context.Context, q postgres.Querier, docID uuid.UUID, from, to string) error
	Fail(ctx context.Context, q postgres.Querier, docID uuid.UUID, lastError string) error
}

// PageStore persists rendered pages and OCR output.
type PageStore interface {
	UpsertPages(ctx context.Context, q postgres.Querier, docID uuid.UUID, pages []PageRow) error
	OCRText(ctx context.Context, docID uuid.UUID, limitPages int) (string, error)
}

// ObjectStore is the MinIO port (Get for originals, Put for pages/artifacts).
type ObjectStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key, contentType string, body []byte) error
}

// PageRow is one pages row write (render placeholder + OCR output).
type PageRow struct {
	PageNo     int
	ImageKey   string
	OCRText    string
	OCRLines   []domain.Line
	Confidence float64
	Lang       string
}

// FallbackThreshold: paddle mean confidence below this triggers one
// tesseract retry (integration plan Line 104).
const FallbackThreshold = 0.5

// RecognizeWithFallback runs primary, then tesseract once on 5xx/timeout or
// mean confidence < 0.5. The returned PageResult.Engine records the label.
func RecognizeWithFallback(ctx context.Context, primary, fallback Recognizer, req domain.RecognizeRequest) (domain.PageResult, error) {
	res, err := primary.Recognize(ctx, req)
	if err == nil {
		if res.MeanConfidence() >= FallbackThreshold || fallback == nil {
			return res, nil
		}
		return fallback.Recognize(ctx, req)
	}
	if domain.IsFatal(err) || fallback == nil {
		return domain.PageResult{}, err
	}
	return fallback.Recognize(ctx, req)
}

// JobPayload is the shared worker payload for preprocess/ocr jobs.
type JobPayload struct {
	DocumentID string `json:"document_id"`
	TraceID    string `json:"trace_id,omitempty"`
}

// NextStep enqueues the follow-up job inside the commit transaction.
func NextStep(ctx context.Context, q postgres.Querier, kind queue.Kind, payload JobPayload, dedupKey string) error {
	return queue.Enqueue(ctx, q, kind, payload, dedupKey)
}
