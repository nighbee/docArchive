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

// rasterChunk is how many pages one /rasterize call renders. Each call
// resends the original, so bigger is less traffic; smaller keeps the
// response (base64 PNGs at 300 DPI, ~1-4 MB per page) bounded.
const rasterChunk = 4

// PreprocessService turns an upload original into real per-page PNGs, the
// page manifest and page rows, then enqueues OCR.
type PreprocessService struct {
	docs     DocumentStore
	pages    PageStore
	objs     ObjectStore
	raster   Rasterizer
	dpi      int
	minChars int
}

// PreprocessOption configures PreprocessService.
type PreprocessOption func(*PreprocessService)

// WithRasterizer sets the PDF/TIFF page renderer. Without it, PDF and TIFF
// originals cannot be preprocessed (the job errors; images still work).
func WithRasterizer(r Rasterizer) PreprocessOption {
	return func(s *PreprocessService) { s.raster = r }
}

// WithRasterDPI sets the render DPI (default 300, clamped to 72..600).
func WithRasterDPI(dpi int) PreprocessOption {
	return func(s *PreprocessService) { s.dpi = domain.ClampDPI(dpi) }
}

// WithTextLayerMinChars sets the born-digital threshold: a PDF page whose
// text layer has at least n non-space characters skips OCR (engine
// "pdf-text"). n <= 0 disables the shortcut.
func WithTextLayerMinChars(n int) PreprocessOption {
	return func(s *PreprocessService) { s.minChars = n }
}

// NewPreprocessService wires the preprocess use case.
func NewPreprocessService(docs DocumentStore, pages PageStore, objs ObjectStore, opts ...PreprocessOption) *PreprocessService {
	s := &PreprocessService{
		docs: docs, pages: pages, objs: objs,
		dpi: domain.DefaultRasterDPI, minChars: domain.DefaultTextLayerMinLen,
	}
	for _, o := range opts {
		if o != nil {
			o(s)
		}
	}
	return s
}

// Handle runs one preprocess job: download the original, render per-page
// PNGs (PDF/TIFF via the Rasterizer; PNG/JPEG stored as page 1), write the
// page manifest and page rows, enqueue ocr. Fatal input (0-page/corrupt)
// marks the document failed and returns nil so the queue does not burn
// retries.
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

	var manifest pageManifest
	if domain.NeedsRaster(contentType) {
		if cerr := domain.CheckRasterSource(contentType, raw); cerr != nil {
			//nolint:nilerr // handled: fatal input becomes a failed-document commit, no retry burn
			return s.failCommit(docID, job.ID), nil
		}
		if s.raster == nil {
			return nil, fmt.Errorf("preprocess: no rasterizer configured for %s", contentType)
		}
		manifest, err = s.rasterizeAll(ctx, docID, contentType, raw)
		if err != nil {
			if domain.IsFatal(err) {
				//nolint:nilerr // handled: fatal input becomes a failed-document commit, no retry burn
				return s.failCommit(docID, job.ID), nil
			}
			return nil, err
		}
	} else {
		if _, perr := domain.DetectPageCount(contentType, raw); perr != nil {
			//nolint:nilerr // handled: fatal input becomes a failed-document commit, no retry burn
			return s.failCommit(docID, job.ID), nil
		}
		// A PNG/JPEG upload is exactly one raster page: store it as is.
		imgKey := pageImageKey(docID, 1)
		if err := s.objs.Put(ctx, imgKey, "image/png", raw); err != nil {
			return nil, fmt.Errorf("storage put %s: %w", imgKey, err)
		}
		manifest = pageManifest{
			Version: manifestVersion, DPI: domain.DefaultRasterDPI, Source: sourceOriginal,
			Pages: []manifestPage{{PageNo: 1, ImageKey: imgKey}},
		}
	}

	body, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("encode page manifest: %w", err)
	}
	mKey := manifestKey(docID)
	if err := s.objs.Put(ctx, mKey, "application/json", body); err != nil {
		return nil, fmt.Errorf("storage put %s: %w", mKey, err)
	}

	pageCount := len(manifest.Pages)
	placeholder := make([]PageRow, 0, pageCount)
	for _, mp := range manifest.Pages {
		placeholder = append(placeholder, PageRow{PageNo: mp.PageNo, ImageKey: mp.ImageKey})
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

// rasterizeAll renders every page (capped at maxOCRPages) in chunks of
// rasterChunk, storing each PNG at pages/{doc}/{n}.png as it arrives so
// memory stays bounded by one chunk.
func (s *PreprocessService) rasterizeAll(ctx context.Context, docID uuid.UUID, contentType string, raw []byte) (pageManifest, error) {
	m := pageManifest{Version: manifestVersion, DPI: s.dpi, Source: sourceRaster}
	total := -1
	for first := 1; total < 0 || first <= total; first += rasterChunk {
		last := first + rasterChunk - 1
		if total > 0 && last > total {
			last = total
		}
		res, err := s.raster.Rasterize(ctx, domain.RasterizeRequest{
			Data: raw, ContentType: contentType, DPI: s.dpi, FirstPage: first, LastPage: last,
		})
		if err != nil {
			return pageManifest{}, err
		}
		if total < 0 {
			if res.PageCount <= 0 {
				return pageManifest{}, fmt.Errorf("rasterize: 0 pages: %w", domain.ErrUnreadableFile)
			}
			total = min(res.PageCount, maxOCRPages)
			last = min(last, total)
		}
		if res.DPI > 0 {
			m.DPI = res.DPI
		}
		if want := last - first + 1; len(res.Pages) < want {
			return pageManifest{}, domain.NewRetriable(
				fmt.Sprintf("rasterize contract: pages %d-%d returned %d pages", first, last, len(res.Pages)), nil)
		}
		for i := 0; i < last-first+1; i++ {
			pg := res.Pages[i]
			n := first + i
			if pg.PageNo != n || len(pg.PNG) == 0 {
				return pageManifest{}, domain.NewRetriable(
					fmt.Sprintf("rasterize contract: want page %d with image, got page %d (%d bytes)", n, pg.PageNo, len(pg.PNG)), nil)
			}
			imgKey := pageImageKey(docID, n)
			if err := s.objs.Put(ctx, imgKey, "image/png", pg.PNG); err != nil {
				return pageManifest{}, fmt.Errorf("storage put %s: %w", imgKey, err)
			}
			mp := manifestPage{PageNo: n, ImageKey: imgKey, Width: pg.Width, Height: pg.Height, TextChars: pg.TextLayer.Chars()}
			if pg.TextLayer.Usable(s.minChars) {
				mp.TextLayer = toManifestText(pg.TextLayer)
			}
			m.Pages = append(m.Pages, mp)
		}
	}
	return m, nil
}

func (s *PreprocessService) failCommit(docID uuid.UUID, jobID int64) queue.Commit {
	return func(ctx context.Context, tx postgres.Tx) error {
		if ferr := s.docs.Fail(ctx, tx, docID, domain.ErrUnreadableFile.Error()); ferr != nil {
			return ferr
		}
		return queue.Complete(ctx, tx, jobID)
	}
}
