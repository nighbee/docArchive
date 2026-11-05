// Package application tests the OCR handler pure parts and Handle paths
// that need no DB/LLM: the strconv helper plus OCRService.Handle happy,
// fatal-input, page-cap, storage and recognizer-error paths using the stub
// stores from preprocess_test.go and the stub recognizer from
// recognize_test.go. Payload validation is covered in handler_test.go;
// RecognizeWithFallback in recognize_test.go.
package application

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/ocr/domain"
)

// --- strconv (unexported UUID quoter) ---

func TestStrconvQuotesUUID(t *testing.T) {
	id := uuid.New()
	got := strconv(id)
	var back string
	if err := json.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("strconv must emit valid JSON string, got %q: %v", got, err)
	}
	if back != id.String() {
		t.Fatalf("roundtrip = %q, want %q", back, id.String())
	}
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("must be quoted, got %q", got)
	}
}

// countingRecognizer is the atomic-counting variant of stubRecognizer
// (shared in recognize_test.go) for the 300-goroutine page-cap test.

type countingRecognizer struct {
	res   domain.PageResult
	calls atomic.Int64
}

func (s *countingRecognizer) Name() string { return "paddle" }

func (s *countingRecognizer) Recognize(_ context.Context, _ domain.RecognizeRequest) (domain.PageResult, error) {
	s.calls.Add(1)
	return s.res, nil
}

func ocrHarness(raw []byte, primary *stubRecognizer, fallback Recognizer) (*OCRService, *stubPreDocStore, *stubPrePageStore, *stubPreObjectStore, uuid.UUID) {
	docID := uuid.New()
	objs := newStubPreObjectStore()
	objs.blobs["raw-key"] = append([]byte(nil), raw...)
	docs := &stubPreDocStore{key: "raw-key", contentType: "image/png", raw: raw}
	pages := &stubPrePageStore{}
	svc := NewOCRService(docs, pages, objs, primary, fallback, 4)
	return svc, docs, pages, objs, docID
}

func TestOCRHandleHappyPath(t *testing.T) {
	ctx := context.Background()
	primary := &stubRecognizer{name: "paddle", res: domain.PageResult{
		Lines:      []domain.Line{{Text: "hello", Confidence: 0.9}},
		Confidence: 0.9, Engine: "paddle",
	}}
	svc, _, pages, objs, docID := ocrHarness(mustPixelPNG(t), primary, nil)

	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if commit == nil {
		t.Fatal("want non-nil commit")
	}
	if primary.calls != 1 {
		t.Fatalf("primary calls = %d, want 1", primary.calls)
	}
	// Artifact staged outside the transaction.
	artifactKey := "ocr/" + docID.String() + ".json"
	artifact, ok := objs.blobs[artifactKey]
	if !ok {
		t.Fatalf("artifact %q not staged, puts=%v", artifactKey, objs.puts)
	}
	var decoded map[string]any
	if err := json.Unmarshal(artifact, &decoded); err != nil {
		t.Fatalf("artifact must be JSON: %v", err)
	}
	if decoded["document_id"] != docID.String() {
		t.Fatalf("artifact document_id = %v", decoded["document_id"])
	}
	if ps, ok := decoded["pages"].([]any); !ok || len(ps) != 1 {
		t.Fatalf("artifact must hold 1 page, got %v", decoded["pages"])
	}

	if err := commit(ctx, fakePreTx{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if len(pages.rows) != 1 || len(pages.rows[0]) != 1 {
		t.Fatalf("UpsertPages rows = %+v, want 1 batch of 1", pages.rows)
	}
	got := pages.rows[0][0]
	if got.PageNo != 1 || got.ImageKey != "pages/"+docID.String()+"/1.png" {
		t.Fatalf("unexpected row: %+v", got)
	}
	if got.OCRText != "hello" {
		t.Fatalf("OCRText = %q, want joined lines", got.OCRText)
	}
	if got.Lang != "rus" {
		t.Fatalf("empty engine lang must fall back to DetectLang, got %q", got.Lang)
	}
}

func TestOCRHandleEngineLangKept(t *testing.T) {
	ctx := context.Background()
	primary := &stubRecognizer{name: "paddle", res: domain.PageResult{
		Lines:      []domain.Line{{Text: "сәлем", Confidence: 0.9}},
		Confidence: 0.9, Engine: "paddle", Lang: "kaz",
	}}
	svc, _, pages, _, docID := ocrHarness(mustPixelPNG(t), primary, nil)
	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if err := commit(ctx, fakePreTx{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got := pages.rows[0][0].Lang; got != "kaz" {
		t.Fatalf("engine lang must win, got %q", got)
	}
}

func TestOCRHandleUnreadableMarksFailed(t *testing.T) {
	ctx := context.Background()
	primary := &stubRecognizer{name: "paddle"}
	svc, docs, _, _, docID := ocrHarness([]byte("not an image at all"), primary, nil)

	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("fatal input must not error: %v", err)
	}
	if commit == nil {
		t.Fatal("want non-nil fatal commit")
	}
	if primary.calls != 0 {
		t.Fatal("unreadable input must not reach the recognizer")
	}
	if err := commit(ctx, fakePreTx{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if docs.failCalls != 1 {
		t.Fatalf("Fail calls = %d, want 1", docs.failCalls)
	}
	if docs.lastFailErr != domain.ErrUnreadableFile.Error() {
		t.Fatalf("fail reason = %q, want %q", docs.lastFailErr, domain.ErrUnreadableFile.Error())
	}
}

func TestOCRHandlePageCap(t *testing.T) {
	ctx := context.Background()
	// 305-page PDF (legacy path: no manifest, per-page blobs present):
	// capping at maxOCRPages (300) must bound goroutines/rows.
	var sb strings.Builder
	sb.WriteString("%PDF-1.4\n")
	for i := 0; i < 305; i++ {
		sb.WriteString("1 0 obj <</Type/Page>> endobj\n")
	}
	raw := []byte(sb.String())
	docID := uuid.New()
	objs := newStubPreObjectStore()
	objs.blobs["raw-key"] = raw
	for n := 1; n <= 305; n++ {
		objs.blobs[pageImageKey(docID, n)] = []byte{byte(n)}
	}
	docs := &stubPreDocStore{key: "raw-key", contentType: "application/pdf", raw: raw}
	pages := &stubPrePageStore{}
	// Atomic counter: 300 concurrent Recognize calls race a plain ++.
	primary := &countingRecognizer{res: domain.PageResult{
		Lines: []domain.Line{{Text: "x", Confidence: 1}}, Confidence: 1, Engine: "paddle",
	}}
	svc := NewOCRService(docs, pages, objs, primary, nil, 8)

	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if err := commit(ctx, fakePreTx{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if len(pages.rows) != 1 || len(pages.rows[0]) != maxOCRPages {
		t.Fatalf("rows = %d batches / %d pages, want 1 / %d", len(pages.rows), len(pages.rows[0]), maxOCRPages)
	}
	if primary.calls.Load() != maxOCRPages {
		t.Fatalf("recognizer calls = %d, want capped %d", primary.calls.Load(), maxOCRPages)
	}
}

func TestOCRHandleStorageGetError(t *testing.T) {
	ctx := context.Background()
	docs := &stubPreDocStore{key: "missing-blob", contentType: "image/png"}
	svc := NewOCRService(docs, &stubPrePageStore{}, newStubPreObjectStore(),
		&stubRecognizer{name: "paddle"}, nil, 1)
	_, err := svc.Handle(ctx, preJob(t, uuid.New()))
	if err == nil || !strings.Contains(err.Error(), "storage get missing-blob") {
		t.Fatalf("want storage get error, got %v", err)
	}
}

func TestOCRHandleArtifactPutError(t *testing.T) {
	ctx := context.Background()
	docID := uuid.New()
	objs := &failPutStore{stub: newStubPreObjectStore()}
	objs.stub.blobs["raw-key"] = mustPixelPNG(t)
	docs := &stubPreDocStore{key: "raw-key", contentType: "image/png"}
	svc := NewOCRService(docs, &stubPrePageStore{}, objs, &stubRecognizer{
		name: "paddle",
		res:  domain.PageResult{Lines: []domain.Line{{Text: "x", Confidence: 1}}, Confidence: 1, Engine: "paddle"},
	}, nil, 1)
	_, err := svc.Handle(ctx, preJob(t, docID))
	if err == nil || !strings.Contains(err.Error(), "storage put ocr/") {
		t.Fatalf("want artifact put error, got %v", err)
	}
}

func TestOCRHandleRecognizerErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("fatal surfaces without fallback", func(t *testing.T) {
		primary := &stubRecognizer{name: "paddle", err: domain.NewFatal("bad image", errors.New("400"))}
		fallback := &stubRecognizer{name: "tesseract", res: domain.PageResult{Engine: "tesseract"}}
		svc, _, _, _, docID := ocrHarness(mustPixelPNG(t), primary, fallback)
		if _, err := svc.Handle(ctx, preJob(t, docID)); err == nil {
			t.Fatal("want fatal recognizer error")
		}
		if fallback.calls != 0 {
			t.Fatal("fatal must not fall back")
		}
	})
	t.Run("retriable without fallback surfaces", func(t *testing.T) {
		primary := &stubRecognizer{name: "paddle", err: domain.NewRetriable("down", errors.New("500"))}
		svc, _, _, _, docID := ocrHarness(mustPixelPNG(t), primary, nil)
		if _, err := svc.Handle(ctx, preJob(t, docID)); err == nil {
			t.Fatal("want retriable recognizer error")
		}
	})
}

// --- preprocess storage-error paths (Handle with fakes, no DB) ---

type failPutStore struct {
	stub *stubPreObjectStore
}

func (f *failPutStore) Get(ctx context.Context, key string) ([]byte, error) {
	return f.stub.Get(ctx, key)
}

func (f *failPutStore) Put(context.Context, string, string, []byte) error {
	return errors.New("minio down")
}

func mustPixelPNG(t *testing.T) []byte {
	t.Helper()
	return onePixelPNG(t)
}

func TestPreprocessStorageGetError(t *testing.T) {
	ctx := context.Background()
	docs := &stubPreDocStore{key: "gone", contentType: "image/png"}
	svc := NewPreprocessService(docs, &stubPrePageStore{}, newStubPreObjectStore())
	if _, err := svc.Handle(ctx, preJob(t, uuid.New())); err == nil ||
		!strings.Contains(err.Error(), "storage get gone") {
		t.Fatalf("want storage get error, got %v", err)
	}
}

func TestPreprocessPagePutError(t *testing.T) {
	ctx := context.Background()
	docID := uuid.New()
	objs := &failPutStore{stub: newStubPreObjectStore()}
	objs.stub.blobs["raw-key"] = mustPixelPNG(t)
	docs := &stubPreDocStore{key: "raw-key", contentType: "image/png"}
	svc := NewPreprocessService(docs, &stubPrePageStore{}, objs)
	if _, err := svc.Handle(ctx, preJob(t, docID)); err == nil ||
		!strings.Contains(err.Error(), "storage put pages/") {
		t.Fatalf("want page put error, got %v", err)
	}
}
