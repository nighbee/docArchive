package application

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// PreprocessService turns an upload original into page rows and enqueues OCR.
type PreprocessService struct {
	docs  DocumentStore
	pages PageStore
	objs  ObjectStore
}

// NewPreprocessService wires the preprocess use case.
func NewPreprocessService(docs DocumentStore, pages PageStore, objs ObjectStore) *PreprocessService {
	return &PreprocessService{docs: docs, pages: pages, objs: objs}
}

// Handle runs one preprocess job: download original, detect pages,
// write pages rows, enqueue ocr. Fatal input (0-page/corrupt) marks the
// document failed and returns nil so the queue does not burn retries.
func (s *PreprocessService) Handle(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var p JobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, kernel.BadRequest("invalid preprocess payload")
	}
	docID, err := uuid.Parse(p.DocumentID)
	if err != nil {
		return nil, kernel.BadRequest("invalid document_id")
	}

	key, contentType, _, err := s.docs.GetOriginal(ctx, docID)
	if err != nil {
		return nil, err // retriable unless kernel.ErrNotFound surfaces as 404 → dead
	}
	raw, err := s.objs.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("storage get %s: %w", key, err)
	}
	pageCount, perr := domain.DetectPageCount(contentType, raw)
	if perr != nil {
		//nolint:nilerr // handled: fatal input becomes a failed-document commit, no retry burn
		return func(ctx context.Context, tx postgres.Tx) error {
			if ferr := s.docs.Fail(ctx, tx, docID, domain.ErrUnreadableFile.Error()); ferr != nil {
				return ferr
			}
			return queue.Complete(ctx, tx, job.ID)
		}, nil
	}

	placeholder := make([]PageRow, 0, pageCount)
	pageBlobs := domain.SplitPages(contentType, raw, pageCount)
	for n := 1; n <= pageCount; n++ {
		placeholder = append(placeholder, PageRow{
			PageNo:   n,
			ImageKey: fmt.Sprintf("pages/%s/%d.png", docID, n),
		})
	}
	// Each page image carries its page's bytes: single-page originals store
	// the raw file; multi-page PDFs store the per-page byte range so the OCR
	// engine receives page-scoped input and the viewer keys stay stable.
	for i, row := range placeholder {
		blob := raw
		if i < len(pageBlobs) && len(pageBlobs[i]) > 0 {
			blob = pageBlobs[i]
		}
		if err := s.objs.Put(ctx, row.ImageKey, "image/png", blob); err != nil {
			return nil, fmt.Errorf("storage put %s: %w", row.ImageKey, err)
		}
	}

	return func(ctx context.Context, tx postgres.Tx) error {
		if err := s.docs.SetPages(ctx, tx, docID, pageCount); err != nil {
			return err
		}
		if err := s.pages.UpsertPages(ctx, tx, docID, placeholder); err != nil {
			return err
		}
		// Status stays `uploaded` until OCR text exists; the OCR handler
		// advances uploaded → ocr_done after persisting page text.
		return NextStep(ctx, tx, queue.KindOCR,
			JobPayload{DocumentID: docID.String(), TraceID: p.TraceID},
			"ocr:"+docID.String())
	}, nil
}
