package application

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/domain"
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

// Handle runs one OCR job. The slow Recognize calls happen outside any
// transaction; the returned Commit persists rows, the artifact, the status
// transition and the classify enqueue atomically.
func (s *OCRService) Handle(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var p JobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, kernel.BadRequest("invalid ocr payload")
	}
	docID, err := uuid.Parse(p.DocumentID)
	if err != nil {
		return nil, kernel.BadRequest("invalid document_id")
	}

	key, contentType, _, err := s.docs.GetOriginal(ctx, docID)
	if err != nil {
		return nil, err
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
	if pageCount > maxOCRPages {
		pageCount = maxOCRPages
	}

	type result struct {
		row PageRow
		raw json.RawMessage
		err error
	}
	results := make([]result, pageCount)
	sem := make(chan struct{}, s.workers)
	var wg sync.WaitGroup
	for n := 1; n <= pageCount; n++ {
		n := n
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[n-1] = result{err: ctx.Err()}
				return
			}
			res, rerr := RecognizeWithFallback(ctx, s.primary, s.fallback, domain.RecognizeRequest{
				ImageBytes: raw,
				LangHint:   "",
				DPI:        300,
			})
			if rerr != nil {
				results[n-1] = result{err: rerr}
				return
			}
			var sb strings.Builder
			for i, l := range res.Lines {
				if i > 0 {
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
			results[n-1] = result{
				row: PageRow{
					PageNo:     n,
					ImageKey:   fmt.Sprintf("pages/%s/%d.png", docID, n),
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

func strconv(id uuid.UUID) string {
	b, _ := json.Marshal(id.String())
	return string(b)
}
