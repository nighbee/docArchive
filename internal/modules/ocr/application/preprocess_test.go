// Package application tests the preprocess use case with stub stores.
package application

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	pngpkg "image/png"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- stub stores (in-memory, no Docker) ---

type stubPreDocStore struct {
	key         string
	contentType string
	raw         []byte
	getErr      error
	setPages    int
	failCalls   int
	lastFailErr string
}

func (s *stubPreDocStore) GetOriginal(_ context.Context, docID uuid.UUID) (string, string, string, error) {
	if s.getErr != nil {
		return "", "", "", s.getErr
	}
	return s.key, s.contentType, "orig.png", nil
}

func (s *stubPreDocStore) SetPages(_ context.Context, _ postgres.Querier, _ uuid.UUID, n int) error {
	s.setPages = n
	return nil
}

func (s *stubPreDocStore) SetStatus(_ context.Context, _ postgres.Querier, _ uuid.UUID, _, _ string) error {
	return nil
}

func (s *stubPreDocStore) Fail(_ context.Context, _ postgres.Querier, _ uuid.UUID, lastError string) error {
	s.failCalls++
	s.lastFailErr = lastError
	return nil
}

type stubPrePageStore struct {
	rows [][]PageRow
}

func (s *stubPrePageStore) UpsertPages(_ context.Context, _ postgres.Querier, _ uuid.UUID, pages []PageRow) error {
	cp := append([]PageRow(nil), pages...)
	s.rows = append(s.rows, cp)
	return nil
}

func (s *stubPrePageStore) OCRText(_ context.Context, _ uuid.UUID, _ int) (string, error) {
	return "", nil
}

type stubPreObjectStore struct {
	blobs map[string][]byte
	puts  []string
}

func newStubPreObjectStore() *stubPreObjectStore {
	return &stubPreObjectStore{blobs: map[string][]byte{}}
}

func (s *stubPreObjectStore) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := s.blobs[key]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

func (s *stubPreObjectStore) Put(_ context.Context, key, _ string, body []byte) error {
	s.blobs[key] = append([]byte(nil), body...)
	s.puts = append(s.puts, key)
	return nil
}

// fakePreTx satisfies pgx.Tx via embedding; only Exec is exercised
// (queue.Enqueue / queue.Complete).
type fakePreTx struct {
	pgx.Tx
}

func (fakePreTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func onePixelPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := pngpkg.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func preJob(t *testing.T, docID uuid.UUID) queue.Job {
	t.Helper()
	body, err := json.Marshal(JobPayload{DocumentID: docID.String()})
	if err != nil {
		t.Fatal(err)
	}
	return queue.Job{ID: 7, Kind: queue.KindPreprocess, Payload: body}
}

func TestPreprocessInvalidPayload(t *testing.T) {
	ctx := context.Background()
	svc := NewPreprocessService(&stubPreDocStore{}, &stubPrePageStore{}, newStubPreObjectStore())

	tests := []struct {
		name    string
		payload json.RawMessage
	}{
		{name: "invalid json", payload: json.RawMessage(`{bad`)},
		{name: "bad uuid", payload: json.RawMessage(`{"document_id":"not-a-uuid"}`)},
		{name: "empty document id", payload: json.RawMessage(`{}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.Handle(ctx, queue.Job{ID: 1, Kind: queue.KindPreprocess, Payload: tt.payload})
			if err == nil {
				t.Fatal("want BadRequest")
			}
			if got := kernel.CodeOf(err); got != kernel.CodeBadRequest {
				t.Fatalf("code = %q, want bad_request (%v)", got, err)
			}
		})
	}
}

func TestPreprocessDocStoreErrorPropagates(t *testing.T) {
	ctx := context.Background()
	docs := &stubPreDocStore{getErr: kernel.ErrNotFound}
	svc := NewPreprocessService(docs, &stubPrePageStore{}, newStubPreObjectStore())
	if _, err := svc.Handle(ctx, preJob(t, uuid.New())); err == nil {
		t.Fatal("want doc store error")
	}
}

func TestPreprocessHappyPath(t *testing.T) {
	ctx := context.Background()
	docID := uuid.New()
	raw := onePixelPNG(t)
	objs := newStubPreObjectStore()
	objs.blobs["raw-key"] = raw
	docs := &stubPreDocStore{key: "raw-key", contentType: "image/png", raw: raw}
	pages := &stubPrePageStore{}
	svc := NewPreprocessService(docs, pages, objs)

	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if commit == nil {
		t.Fatal("want non-nil commit")
	}
	// Page image staged outside the transaction.
	wantKey := "pages/" + docID.String() + "/1.png"
	if _, ok := objs.blobs[wantKey]; !ok {
		t.Fatalf("page blob %q not staged, puts=%v", wantKey, objs.puts)
	}
	if err := commit(ctx, fakePreTx{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if docs.setPages != 1 {
		t.Fatalf("SetPages = %d, want 1", docs.setPages)
	}
	if len(pages.rows) != 1 || len(pages.rows[0]) != 1 {
		t.Fatalf("UpsertPages rows = %+v, want 1 batch of 1", pages.rows)
	}
	got := pages.rows[0][0]
	if got.PageNo != 1 || got.ImageKey != wantKey {
		t.Fatalf("unexpected row: %+v", got)
	}
}

func TestPreprocessUnreadableMarksFailed(t *testing.T) {
	ctx := context.Background()
	docID := uuid.New()
	objs := newStubPreObjectStore()
	objs.blobs["raw-key"] = []byte("not an image at all")
	docs := &stubPreDocStore{key: "raw-key", contentType: "image/png"}
	svc := NewPreprocessService(docs, &stubPrePageStore{}, objs)

	commit, err := svc.Handle(ctx, preJob(t, docID))
	if err != nil {
		t.Fatalf("fatal input must not error: %v", err)
	}
	if commit == nil {
		t.Fatal("want non-nil fatal commit")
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
