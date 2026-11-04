package application

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
)

// BatchRepository persists batches. Implemented in ingest/infrastructure.
type BatchRepository interface {
	Create(ctx context.Context, b *domain.Batch) error
	Get(ctx context.Context, id uuid.UUID) (*domain.Batch, error) // kernel.ErrNotFound if absent
	CountDocumentsByStatus(ctx context.Context, batchID uuid.UUID) (map[string]int, error)
	List(ctx context.Context, status string, limit int) ([]domain.Batch, error)
	Close(ctx context.Context, id uuid.UUID) error // open -> processing
}

// ExtractionReader returns the latest extraction payload for a document as
// the openapi Extraction JSON shape (map) plus ETag, or (nil,"",ErrNotFound).
// Implemented in internal/app by the extraction repository; declared here so
// transports stay decoupled from the extraction module.
type ExtractionReader func(ctx context.Context, docID uuid.UUID) (map[string]any, string, error)

// DocumentRepository persists documents + pages reads. Implemented in
// ingest/infrastructure (document_repository.go).
type DocumentRepository interface {
	Get(ctx context.Context, id uuid.UUID) (*domain.Document, error)
	List(ctx context.Context, f DocumentFilter) ([]domain.Document, string, error)
	GetBySHA256(ctx context.Context, shaHex string) (*domain.Document, error)
	FindByBatchAndTitle(ctx context.Context, q postgres.Querier, batchID uuid.UUID, title string) (*domain.Document, error)
	Create(ctx context.Context, q postgres.Querier, d *domain.Document) error
	AppendPage(ctx context.Context, q postgres.Querier, id uuid.UUID, sizeBytes int64) (*domain.Document, error)
	UpdateDocType(ctx context.Context, q postgres.Querier, id uuid.UUID, expectedVersion int, docType string, caseID *uuid.UUID) (*domain.Document, error)
	ResetForReprocess(ctx context.Context, q postgres.Querier, id uuid.UUID, to domain.DocumentStatus) error
	GetPage(ctx context.Context, documentID uuid.UUID, pageNo int) (*domain.PageView, error)
}
