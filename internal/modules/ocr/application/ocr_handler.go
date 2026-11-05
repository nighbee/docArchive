package application

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/domain"
	"docarchive/internal/platform/pipemetrics"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// maxOCRPages bounds one ocr job: 300-page docs stream page-by-page,
// each page one Recognize call (plan §8.3). Bounded goroutines keep the
// worker's memory flat; no goroutine outlives Handle (no leaks).
const maxOCRPages = 300

// OCRService recognizes every page, persists text, stores the raw
// artifact and enqueues classify.
type OCRService struct {
	docs     DocumentStore
	pages    PageStore
	objs     ObjectStore
	primary  Recognizer
	fallback Recognizer
	workers  int
}

// NewOCRService wires the OCR use case.
func NewOCRService(docs DocumentStore, pages PageStore, objs ObjectStore, primary, fallback Recognizer, workers int) *OCRService {
	if workers < 1 {
		workers = 1
	}
	return &OCRService{docs: docs, pages: pages, objs: objs, primary: primary, fallback: fallback, workers: workers}
}

// ocrPage is one unit of OCR work.
type ocrPage struct {
	no       int
	imageKey string
	dpi      int
	text     *domain.TextLayer // usable PDF text layer: skip recognition
	// legacyRaw is the original upload, used ONLY for a single-page legacy
	// document whose page blob cannot be read (pre-manifest preprocess).
	legacyRaw []byte
}

// Handle runs one OCR job. The slow Recognize calls happen outside any
// transaction; the returned Commit persists rows, the artifact, the status
// transition and the classify enqueue atomically.
//
// Page input contract: page n is recognised from its own image
// pages/{doc}/{n}.png (written by preprocess), never from the multi-page
// original. Pages that preprocess marked as born-digital (usable PDF text
// layer in the manifest) take the text layer directly, engine "pdf-text".
func (s *OCRService) Handle(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var p JobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, kernel.BadRequest("invalid ocr payload")
	}
	docID, err := uuid.Parse(p.DocumentID)
	if err != nil {
		return nil, kernel.BadRequest("invalid document_id")
	}

	work, fatal, err := s.planPages(ctx, docID)
	if err != nil {
		return nil, err
	}
	if fatal {
		return func(ctx context.Context, tx postgres.Tx) error {
			if ferr := s.docs.Fail(ctx, tx, docID, domain.ErrUnreadableFile.Error()); ferr != nil {
				return ferr
			}
			return queue.Complete(ctx, tx, job.ID)
		}, nil
	}
	pageCount := len(work)

	type result struct {
		row PageRow
		raw json.RawMessage
		err error
	}
	results := make([]result, pageCount)
	sem := make(chan struct{}, s.workers)
	var wg sync.WaitGroup
	for i, pg := range work {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = result{err: ctx.Err()}
				return
			}
			res, rerr := s.recognizePage(ctx, pg)
			if rerr != nil {
				results[i] = result{err: rerr}
				return
			}
			var sb strings.Builder
			for j, l := range res.Lines {
				if j > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(l.Text)
			}
			lang := res.Lang
			if lang == "" {
				lang = domain.DetectLang(sb.String())
			}
			rawJSON, _ := json.Marshal(map[string]any{
				"engine": res.Engine, "lang": lang,
				"confidence": res.Confidence, "lines": res.Lines,
			})
			results[i] = result{
				row: PageRow{
					PageNo:     pg.no,
					ImageKey:   pg.imageKey,
					OCRText:    sb.String(),
					OCRLines:   res.Lines,
					Confidence: res.Confidence,
					Lang:       lang,
				},
				raw: rawJSON,
			}
		}()
	}
	wg.Wait()

	rows := make([]PageRow, 0, pageCount)
	var artifact bytes.Buffer
	artifact.WriteString(`{"document_id":` + strconv(docID) + `,"pages":[`)
	for i, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		rows = append(rows, r.row)
		if i > 0 {
			artifact.WriteByte(',')
		}
		if len(r.raw) == 0 {
			artifact.WriteString("null")
		} else {
			artifact.Write(r.raw)
		}
	}
	artifact.WriteString("]}")
	artifactKey := fmt.Sprintf("ocr/%s.json", docID)
	if err := s.objs.Put(ctx, artifactKey, "application/json", artifact.Bytes()); err != nil {
		return nil, fmt.Errorf("storage put %s: %w", artifactKey, err)
	}

	return func(ctx context.Context, tx postgres.Tx) error {
		if err := s.pages.UpsertPages(ctx, tx, docID, rows); err != nil {
			return err
		}
		if err := s.docs.SetStatus(ctx, tx, docID, "uploaded", "ocr_done"); err != nil {
			return err
		}
		return NextStep(ctx, tx, queue.KindClassify,
			JobPayload{DocumentID: docID.String(), TraceID: p.TraceID},
			"classify:"+docID.String())
	}, nil
}

// planPages builds the page work list from the preprocess manifest, or —
// for documents preprocessed before the manifest existed — from the
// original's page count plus the per-page blobs. fatal=true means the
// input is unreadable and the document must be failed without retries.
func (s *OCRService) planPages(ctx context.Context, docID uuid.UUID) (work []ocrPage, fatal bool, err error) {
	if m, ok := loadManifest(ctx, s.objs, docID); ok {
		if len(m.Pages) == 0 {
			return nil, true, nil
		}
		dpi := domain.ClampDPI(m.DPI)
		for i, mp := range m.Pages {
			if i >= maxOCRPages {
				break
			}
			no := mp.PageNo
			if no <= 0 {
				no = i + 1
			}
			key := mp.ImageKey
			if key == "" {
				key = pageImageKey(docID, no)
			}
			work = append(work, ocrPage{no: no, imageKey: key, dpi: dpi, text: mp.TextLayer.toDomain()})
		}
		return work, false, nil
	}

	// Legacy path (no manifest).
	key, contentType, _, err := s.docs.GetOriginal(ctx, docID)
	if err != nil {
		return nil, false, err
	}
	raw, err := s.objs.Get(ctx, key)
	if err != nil {
		return nil, false, fmt.Errorf("storage get %s: %w", key, err)
	}
	pageCount, perr := domain.DetectPageCount(contentType, raw)
	if perr != nil {
		return nil, true, nil
	}
	pageCount = min(pageCount, maxOCRPages)
	for n := 1; n <= pageCount; n++ {
		pg := ocrPage{no: n, imageKey: pageImageKey(docID, n), dpi: domain.DefaultRasterDPI}
		if pageCount == 1 && !domain.NeedsRaster(contentType) {
			pg.legacyRaw = raw // a single PNG/JPEG original IS the page image
		}
		work = append(work, pg)
	}
	return work, false, nil
}

// recognizePage returns the text-layer result for born-digital pages, or
// recognises the page's own image with primary→fallback engines.
func (s *OCRService) recognizePage(ctx context.Context, pg ocrPage) (domain.PageResult, error) {
	if pg.text != nil {
		return pg.text.PageResult(), nil
	}
	img, err := s.objs.Get(ctx, pg.imageKey)
	if err != nil || len(img) == 0 {
		if pg.legacyRaw == nil {
			if err == nil {
				err = fmt.Errorf("empty page image")
			}
			return domain.PageResult{}, fmt.Errorf("storage get %s: %w", pg.imageKey, err)
		}
		img = pg.legacyRaw
	}
	start := time.Now()
	res, rerr := RecognizeWithFallback(ctx, s.primary, s.fallback, domain.RecognizeRequest{
		ImageBytes: img,
		LangHint:   "",
		DPI:        pg.dpi,
		PageNo:     pg.no,
	})
	if rerr == nil {
		pipemetrics.ObserveOCRPage(res.Engine, time.Since(start).Seconds())
	}
	return res, rerr
}

func strconv(id uuid.UUID) string {
	b, _ := json.Marshal(id.String())
	return string(b)
}
