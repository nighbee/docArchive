// Per-page OCR input contract (improvement plan A3/B1): preprocess renders
// real per-page images through the Rasterizer port and writes the page
// manifest; the OCR handler recognises page n from pages/{doc}/{n}.png only,
// and takes born-digital pages from the PDF text layer (engine "pdf-text").
package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/ocr/domain"
)

// fakeRasterizer renders page n as the bytes "PNG-page-<n>" and attaches
// the configured text layer for that page.
type fakeRasterizer struct {
	pageCount int
	text      map[int]*domain.TextLayer
	err       error
	mu        sync.Mutex
	calls     []domain.RasterizeRequest
}

func (f *fakeRasterizer) Rasterize(_ context.Context, req domain.RasterizeRequest) (domain.RasterizeResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if f.err != nil {
		return domain.RasterizeResult{}, f.err
	}
	last := min(req.LastPage, f.pageCount)
	out := domain.RasterizeResult{PageCount: f.pageCount, DPI: req.DPI}
	for n := req.FirstPage; n <= last; n++ {
		out.Pages = append(out.Pages, domain.RasterPage{
			PageNo: n, PNG: fakePagePNG(n), Width: 10, Height: 10, TextLayer: f.text[n],
		})
	}
	return out, nil
}

func fakePagePNG(n int) []byte { return []byte(fmt.Sprintf("\x89PNG-page-%d", n)) }

// recordingRecognizer records every image it receives and "recognises" it
// by echoing the bytes, so the text proves which input each page got.
type recordingRecognizer struct {
	name string
	conf float64
	mu   sync.Mutex
	seen []domain.RecognizeRequest
}

func (r *recordingRecognizer) Name() string { return r.name }

func (r *recordingRecognizer) Recognize(_ context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	r.mu.Lock()
	r.seen = append(r.seen, req)
	r.mu.Unlock()
	text := r.name + ":" + string(req.ImageBytes)
	return domain.PageResult{
		Lines:      []domain.Line{{Text: text, Confidence: r.conf}},
		Confidence: r.conf, Engine: r.name,
	}, nil
}

func (r *recordingRecognizer) images() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]byte, 0, len(r.seen))
	for _, s := range r.seen {
		out = append(out, s.ImageBytes)
	}
	return out
}

// threePagePDF is a minimal 3-page PDF original (its bytes must never reach
// the recogniser).
var threePagePDF = []byte("%PDF-1.4\n1 0 obj <</Type/Pages>> endobj\n2 0 obj <</Type/Page>> endobj\n" +
	"3 0 obj <</Type/Page>> endobj\n4 0 obj <</Type/Page>> endobj\n%%EOF")

type pipeline struct {
	docID  uuid.UUID
	docs   *stubPreDocStore
	pages  *stubPrePageStore
	objs   *stubPreObjectStore
	raster *fakeRasterizer
}

func newPipeline(raw []byte, contentType string, raster *fakeRasterizer) *pipeline {
	objs := newStubPreObjectStore()
	objs.blobs["raw-key"] = append([]byte(nil), raw...)
	return &pipeline{
		docID:  uuid.New(),
		docs:   &stubPreDocStore{key: "raw-key", contentType: contentType, raw: raw},
		pages:  &stubPrePageStore{},
		objs:   objs,
		raster: raster,
	}
}

func (p *pipeline) preprocess(t *testing.T, opts ...PreprocessOption) {
	t.Helper()
	opts = append([]PreprocessOption{WithRasterizer(p.raster)}, opts...)
	svc := NewPreprocessService(p.docs, p.pages, p.objs, opts...)
	commit, err := svc.Handle(context.Background(), preJob(t, p.docID))
	if err != nil {
		t.Fatalf("preprocess: %v", err)
	}
	if err := commit(context.Background(), fakePreTx{}); err != nil {
		t.Fatalf("preprocess commit: %v", err)
	}
}

func (p *pipeline) ocr(t *testing.T, primary, fallback Recognizer) []PageRow {
	t.Helper()
	svc := NewOCRService(p.docs, p.pages, p.objs, primary, fallback, 3)
	commit, err := svc.Handle(context.Background(), preJob(t, p.docID))
	if err != nil {
		t.Fatalf("ocr: %v", err)
	}
	if err := commit(context.Background(), fakePreTx{}); err != nil {
		t.Fatalf("ocr commit: %v", err)
	}
	return p.pages.rows[len(p.pages.rows)-1]
}

func (p *pipeline) artifactPages(t *testing.T) []map[string]any {
	t.Helper()
	var a struct {
		Pages []map[string]any `json:"pages"`
	}
	if err := json.Unmarshal(p.objs.blobs["ocr/"+p.docID.String()+".json"], &a); err != nil {
		t.Fatalf("artifact: %v", err)
	}
	return a.Pages
}

func TestThreePagePDFYieldsThreeDifferentTexts(t *testing.T) {
	p := newPipeline(threePagePDF, "application/pdf", &fakeRasterizer{pageCount: 3})
	p.preprocess(t)

	// Preprocess stored the rendered PNGs, not byte ranges of the PDF.
	for n := 1; n <= 3; n++ {
		if got := p.objs.blobs[pageImageKey(p.docID, n)]; !bytes.Equal(got, fakePagePNG(n)) {
			t.Fatalf("page %d blob = %q, want rendered PNG", n, got)
		}
	}
	if p.docs.setPages != 3 {
		t.Fatalf("SetPages = %d, want 3", p.docs.setPages)
	}

	rec := &recordingRecognizer{name: "paddle", conf: 0.9}
	rows := p.ocr(t, rec, nil)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	texts := map[string]bool{}
	for i, r := range rows {
		if r.PageNo != i+1 || r.ImageKey != pageImageKey(p.docID, i+1) {
			t.Fatalf("row %d = %+v", i, r)
		}
		if want := "paddle:" + string(fakePagePNG(i+1)); r.OCRText != want {
			t.Fatalf("page %d text = %q, want %q", i+1, r.OCRText, want)
		}
		texts[r.OCRText] = true
	}
	if len(texts) != 3 {
		t.Fatalf("want 3 different page texts, got %v", texts)
	}
	// No page received another page's bytes, nor the original.
	imgs := rec.images()
	if len(imgs) != 3 {
		t.Fatalf("recogniser calls = %d, want 3", len(imgs))
	}
	for _, img := range imgs {
		if bytes.Equal(img, threePagePDF) {
			t.Fatal("recogniser received the whole original")
		}
	}
	for _, req := range rec.seen {
		if !bytes.Equal(req.ImageBytes, fakePagePNG(req.PageNo)) || req.DPI != domain.DefaultRasterDPI {
			t.Fatalf("page %d got %q at dpi %d", req.PageNo, req.ImageBytes, req.DPI)
		}
	}
}

func TestBornDigitalPagesSkipOCR(t *testing.T) {
	rich := &domain.TextLayer{
		Text: "Обращение № 1245/21 от ТОО «Пример», БИН 000000000000, о признании форс-мажора",
		Lines: []domain.Line{
			{Text: "Обращение № 1245/21 от ТОО «Пример»,", BBox: [4]int{10, 20, 300, 18}},
			{Text: "БИН 000000000000, о признании форс-мажора", BBox: [4]int{10, 40, 320, 18}},
		},
	}
	short := &domain.TextLayer{Text: "стр. 2", Lines: []domain.Line{{Text: "стр. 2", BBox: [4]int{1, 2, 3, 4}}}}
	p := newPipeline(threePagePDF, "application/pdf",
		&fakeRasterizer{pageCount: 3, text: map[int]*domain.TextLayer{1: rich, 2: short}})
	p.preprocess(t)

	rec := &recordingRecognizer{name: "paddle", conf: 0.9}
	rows := p.ocr(t, rec, nil)

	// Page 1 (text layer >= 40 chars) never reached the engine.
	for _, req := range rec.seen {
		if req.PageNo == 1 {
			t.Fatal("born-digital page 1 must skip OCR")
		}
	}
	if len(rec.seen) != 2 {
		t.Fatalf("recogniser calls = %d, want 2 (pages 2, 3)", len(rec.seen))
	}
	if want := rich.Lines[0].Text + "\n" + rich.Lines[1].Text; rows[0].OCRText != want {
		t.Fatalf("page 1 text = %q, want text layer %q", rows[0].OCRText, want)
	}
	if rows[0].Confidence != 1.0 || rows[0].OCRLines[0].BBox != rich.Lines[0].BBox {
		t.Fatalf("page 1 row = %+v", rows[0])
	}
	if rows[1].OCRText != "paddle:"+string(fakePagePNG(2)) {
		t.Fatalf("short text layer must be OCR'd, got %q", rows[1].OCRText)
	}
	art := p.artifactPages(t)
	if art[0]["engine"] != domain.EnginePDFText || art[1]["engine"] != "paddle" || art[2]["engine"] != "paddle" {
		t.Fatalf("artifact engines = %v / %v / %v", art[0]["engine"], art[1]["engine"], art[2]["engine"])
	}
}

func TestTextLayerShortcutDisabled(t *testing.T) {
	rich := &domain.TextLayer{Text: strings.Repeat("слово ", 20)}
	p := newPipeline(threePagePDF, "application/pdf",
		&fakeRasterizer{pageCount: 3, text: map[int]*domain.TextLayer{1: rich}})
	p.preprocess(t, WithTextLayerMinChars(0), WithRasterDPI(150))
	rec := &recordingRecognizer{name: "paddle", conf: 0.9}
	p.ocr(t, rec, nil)
	if len(rec.seen) != 3 {
		t.Fatalf("threshold 0 must OCR every page, calls = %d", len(rec.seen))
	}
	if p.raster.calls[0].DPI != 150 || rec.seen[0].DPI != 150 {
		t.Fatalf("configured DPI not used: raster %d, ocr %d", p.raster.calls[0].DPI, rec.seen[0].DPI)
	}
}

func TestFallbackPathUnchangedPerPage(t *testing.T) {
	p := newPipeline(threePagePDF, "application/pdf", &fakeRasterizer{pageCount: 3})
	p.preprocess(t)
	weak := &recordingRecognizer{name: "paddle", conf: 0.2}
	tess := &recordingRecognizer{name: "tesseract", conf: 0.7}
	rows := p.ocr(t, weak, tess)
	if len(weak.seen) != 3 || len(tess.seen) != 3 {
		t.Fatalf("calls primary=%d fallback=%d, want 3/3", len(weak.seen), len(tess.seen))
	}
	for _, req := range tess.seen {
		if !bytes.Equal(req.ImageBytes, fakePagePNG(req.PageNo)) {
			t.Fatalf("fallback page %d got %q", req.PageNo, req.ImageBytes)
		}
	}
	for i, r := range rows {
		if r.OCRText != "tesseract:"+string(fakePagePNG(i+1)) {
			t.Fatalf("page %d = %q", i+1, r.OCRText)
		}
	}
}

func TestPreprocessRasterChunksAndTIFF(t *testing.T) {
	tiff := []byte("II*\x00frame-data")
	p := newPipeline(tiff, "image/tiff", &fakeRasterizer{pageCount: 10})
	p.preprocess(t)
	if len(p.raster.calls) != 3 { // 1-4, 5-8, 9-10
		t.Fatalf("rasterize calls = %d, want 3", len(p.raster.calls))
	}
	if c := p.raster.calls[2]; c.FirstPage != 9 || c.LastPage != 10 {
		t.Fatalf("last chunk = %d-%d", c.FirstPage, c.LastPage)
	}
	if p.docs.setPages != 10 || len(p.pages.rows[0]) != 10 {
		t.Fatalf("pages = %d rows = %d", p.docs.setPages, len(p.pages.rows[0]))
	}
	m, ok := loadManifest(context.Background(), p.objs, p.docID)
	if !ok || len(m.Pages) != 10 || m.Source != sourceRaster {
		t.Fatalf("manifest = %+v ok=%v", m, ok)
	}
}

func TestPreprocessRasterErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("fatal marks failed", func(t *testing.T) {
		p := newPipeline(threePagePDF, "application/pdf", &fakeRasterizer{err: domain.NewFatal("encrypted pdf", nil)})
		svc := NewPreprocessService(p.docs, p.pages, p.objs, WithRasterizer(p.raster))
		commit, err := svc.Handle(ctx, preJob(t, p.docID))
		if err != nil || commit == nil {
			t.Fatalf("want fail commit, got %v", err)
		}
		_ = commit(ctx, fakePreTx{})
		if p.docs.failCalls != 1 {
			t.Fatalf("Fail calls = %d", p.docs.failCalls)
		}
	})
	t.Run("zero pages marks failed", func(t *testing.T) {
		p := newPipeline(threePagePDF, "application/pdf", &fakeRasterizer{pageCount: 0})
		svc := NewPreprocessService(p.docs, p.pages, p.objs, WithRasterizer(p.raster))
		commit, err := svc.Handle(ctx, preJob(t, p.docID))
		if err != nil || commit == nil {
			t.Fatalf("want fail commit, got %v", err)
		}
		_ = commit(ctx, fakePreTx{})
		if p.docs.failCalls != 1 {
			t.Fatalf("Fail calls = %d", p.docs.failCalls)
		}
	})
	t.Run("retriable surfaces", func(t *testing.T) {
		p := newPipeline(threePagePDF, "application/pdf", &fakeRasterizer{err: domain.NewRetriable("down", errors.New("503"))})
		svc := NewPreprocessService(p.docs, p.pages, p.objs, WithRasterizer(p.raster))
		if _, err := svc.Handle(ctx, preJob(t, p.docID)); !domain.IsRetriable(err) {
			t.Fatalf("want retriable, got %v", err)
		}
	})
	t.Run("bad magic fails without calling rasterizer", func(t *testing.T) {
		p := newPipeline([]byte("PK\x03\x04zip"), "application/pdf", &fakeRasterizer{pageCount: 1})
		svc := NewPreprocessService(p.docs, p.pages, p.objs, WithRasterizer(p.raster))
		commit, err := svc.Handle(ctx, preJob(t, p.docID))
		if err != nil || commit == nil || len(p.raster.calls) != 0 {
			t.Fatalf("err=%v calls=%d", err, len(p.raster.calls))
		}
	})
	t.Run("no rasterizer for pdf errors", func(t *testing.T) {
		p := newPipeline(threePagePDF, "application/pdf", nil)
		svc := NewPreprocessService(p.docs, p.pages, p.objs)
		if _, err := svc.Handle(ctx, preJob(t, p.docID)); err == nil || !strings.Contains(err.Error(), "no rasterizer") {
			t.Fatalf("want config error, got %v", err)
		}
	})
}

func TestLegacyMultiPageReadsPageBlobsNotOriginal(t *testing.T) {
	// Document preprocessed before the manifest existed: page blobs exist,
	// no manifest. The handler must read each page's own blob.
	p := newPipeline(threePagePDF, "application/pdf", nil)
	for n := 1; n <= 3; n++ {
		p.objs.blobs[pageImageKey(p.docID, n)] = fakePagePNG(n)
	}
	rec := &recordingRecognizer{name: "paddle", conf: 0.9}
	rows := p.ocr(t, rec, nil)
	if len(rows) != 3 || rows[0].OCRText == rows[1].OCRText || rows[1].OCRText == rows[2].OCRText {
		t.Fatalf("rows = %+v", rows)
	}
	for _, img := range rec.images() {
		if bytes.Equal(img, threePagePDF) {
			t.Fatal("legacy path sent the whole original")
		}
	}

	// Missing page blob on a multi-page legacy doc is an error, not a
	// silent "send the original".
	q := newPipeline(threePagePDF, "application/pdf", nil)
	svc := NewOCRService(q.docs, q.pages, q.objs, rec, nil, 2)
	if _, err := svc.Handle(context.Background(), preJob(t, q.docID)); err == nil {
		t.Fatal("want error for missing page blob")
	}
}

func TestPreprocessImageWritesManifest(t *testing.T) {
	raw := onePixelPNG(t)
	p := newPipeline(raw, "image/png", nil)
	p.preprocess(t)
	m, ok := loadManifest(context.Background(), p.objs, p.docID)
	if !ok || len(m.Pages) != 1 || m.Source != sourceOriginal || m.Pages[0].TextLayer != nil {
		t.Fatalf("manifest = %+v ok=%v", m, ok)
	}
	rec := &recordingRecognizer{name: "paddle", conf: 0.9}
	p.ocr(t, rec, nil)
	if imgs := rec.images(); len(imgs) != 1 || !bytes.Equal(imgs[0], raw) {
		t.Fatalf("single image page must be the upload itself")
	}
}

func TestOCREmptyManifestFailsDocument(t *testing.T) {
	p := newPipeline(threePagePDF, "application/pdf", nil)
	p.objs.blobs[manifestKey(p.docID)] = []byte(`{"version":1,"dpi":300,"source":"raster","pages":[]}`)
	svc := NewOCRService(p.docs, p.pages, p.objs, &recordingRecognizer{name: "paddle"}, nil, 1)
	commit, err := svc.Handle(context.Background(), preJob(t, p.docID))
	if err != nil || commit == nil {
		t.Fatalf("want fail commit, got %v", err)
	}
	_ = commit(context.Background(), fakePreTx{})
	if p.docs.failCalls != 1 {
		t.Fatalf("Fail calls = %d", p.docs.failCalls)
	}
}
