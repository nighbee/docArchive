package application

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// DocumentFilter scopes GET /documents (transport parses query params).
type DocumentFilter struct {
	BatchID  *uuid.UUID
	CaseID   *uuid.UUID
	Statuses string // comma-separated, passed straight to ANY(string_to_array)
	DocType  string
	Limit    int
	Cursor   string
}

type Service struct {
	batches BatchRepository
	docs    DocumentRepository
	pool    postgres.Pool
	audit   auditlog.WriteFunc
}

// WithAudit enables the ingest journal for batch creation, document patch,
// and reprocess. Patch and reprocess write their row in the same transaction
// as the change; batch create uses its own short transaction.
func (s *Service) WithAudit(w auditlog.WriteFunc) *Service {
	s.audit = w
	return s
}

// NewService wires batch reads; NewServiceFull adds documents + pool for
// patch/reprocess transactions. The single-arg constructor stays for tests.
func NewService(batches BatchRepository) *Service {
	return &Service{batches: batches}
}

// NewServiceFull wires the full ingest service. The pool is the
// postgres.Pool port (production passes postgres.BeginPool(d.Pool)).
func NewServiceFull(batches BatchRepository, docs DocumentRepository, pool postgres.Pool) *Service {
	return &Service{batches: batches, docs: docs, pool: pool}
}

type CreateBatchInput struct {
	Name     string
	Grouping domain.Grouping
	Tags     []string
	SchemaID *uuid.UUID
	ActorID  *uuid.UUID
}

func (s *Service) CreateBatch(ctx context.Context, in CreateBatchInput) (*domain.Batch, error) {
	b, err := domain.NewBatch(in.Name, in.Grouping, in.Tags, in.SchemaID, in.ActorID)
	if err != nil {
		return nil, err
	}
	if err := s.batches.Create(ctx, b); err != nil {
		return nil, err
	}
	if err := auditlog.Record(ctx, s.pool, s.audit, "batch.create", "batch", b.ID.String(),
		map[string]any{"name": b.Name, "grouping": string(in.Grouping), "schema_id": in.SchemaID}); err != nil {
		return nil, err
	}
	return b, nil
}

// BatchProgress is a batch with document counts per pipeline status.
type BatchProgress struct {
	*domain.Batch
	DocumentsTotal int
	ByStatus       map[string]int
}

func (s *Service) GetBatch(ctx context.Context, id uuid.UUID) (*BatchProgress, error) {
	b, err := s.batches.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	byStatus, err := s.batches.CountDocumentsByStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, n := range byStatus {
		total += n
	}
	return &BatchProgress{Batch: b, DocumentsTotal: total, ByStatus: byStatus}, nil
}

// ListBatches returns batch summaries (MVP limit-bound).
func (s *Service) ListBatches(ctx context.Context, status string, limit int) ([]domain.Batch, error) {
	return s.batches.List(ctx, status, limit)
}

// ReprocessResult is the POST .../reprocess 202 payload.
type ReprocessResult struct {
	DocumentID uuid.UUID
	Status     domain.DocumentStatus
	JobID      int64
}

// PatchDocument changes type / case binding under optimistic concurrency.
func (s *Service) PatchDocument(ctx context.Context, id uuid.UUID, expectedVersion int, docType string, caseID *uuid.UUID) (*domain.Document, error) {
	if s.docs == nil || s.pool == nil {
		return nil, kernel.Internal("documents store not wired")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	updated, err := s.docs.UpdateDocType(ctx, tx, id, expectedVersion, docType, caseID)
	if err != nil {
		return nil, err
	}
	if s.audit != nil {
		if err := s.audit(ctx, tx, kernel.ActorFrom(ctx), "document.patch", "document", id.String(),
			map[string]any{"doc_type": docType, "case_id": caseID, "expected_version": expectedVersion}); err != nil {
			return nil, kernel.Internal("report request_id to support")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	return updated, nil
}

// Reprocess resets the document and enqueues the pipeline from fromStep:
// preprocess/ocr restart at preprocess, classify at ocr_done→classify,
// extract at classified→extract (downstream rows are kept; workers overwrite
// them, preserving history).
func (s *Service) Reprocess(ctx context.Context, id uuid.UUID, fromStep string) (*ReprocessResult, error) {
	if s.docs == nil || s.pool == nil {
		return nil, kernel.Internal("documents store not wired")
	}
	to, err := domain.ReprocessTarget(fromStep)
	if err != nil {
		return nil, err
	}
	kind := queue.KindPreprocess
	switch fromStep {
	case "preprocess", "ocr":
		kind = queue.KindPreprocess
	case "classify":
		kind = queue.KindClassify
	case "extract":
		kind = queue.KindExtract
	}
	var jobID int64
	err = postgres.WithTx(ctx, s.pool, func(tx postgres.Tx) error {
		if err := s.docs.ResetForReprocess(ctx, tx, id, to); err != nil {
			return err
		}
		if err := queue.Enqueue(ctx, tx, kind, map[string]string{"document_id": id.String()}, "reprocess:"+fromStep+":"+id.String()); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup_key = $1`, "reprocess:"+fromStep+":"+id.String()).Scan(&jobID); err != nil {
			return err
		}
		if s.audit != nil {
			return s.audit(ctx, tx, kernel.ActorFrom(ctx), "document.reprocess", "document", id.String(),
				map[string]any{"from_step": fromStep, "status": string(to), "job_id": jobID})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ReprocessResult{DocumentID: id, Status: to, JobID: jobID}, nil
}
