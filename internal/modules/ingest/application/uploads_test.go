// Package application implements the ingest use cases — this test file
// exercises UploadService with in-memory fakes (no Docker, no pgxpool).
package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- fakes (usecase layer ports, in-memory) ---

type fakeUploadBatchRepo struct {
	batches    map[uuid.UUID]*domain.Batch
	closeCalls int
}

func newFakeUploadBatchRepo(batches ...*domain.Batch) *fakeUploadBatchRepo {
	m := map[uuid.UUID]*domain.Batch{}
	for _, b := range batches {
		cp := *b
		m[b.ID] = &cp
	}
	return &fakeUploadBatchRepo{batches: m}
}

func (f *fakeUploadBatchRepo) Create(_ context.Context, b *domain.Batch) error {
	if f.batches == nil {
		f.batches = map[uuid.UUID]*domain.Batch{}
	}
	cp := *b
	f.batches[b.ID] = &cp
	return nil
}

func (f *fakeUploadBatchRepo) Get(_ context.Context, id uuid.UUID) (*domain.Batch, error) {
	b, ok := f.batches[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *b
	return &cp, nil
}

func (f *fakeUploadBatchRepo) CountDocumentsByStatus(_ context.Context, _ uuid.UUID) (map[string]int, error) {
	return map[string]int{}, nil
}

func (f *fakeUploadBatchRepo) List(_ context.Context, _ string, _ int) ([]domain.Batch, error) {
	return []domain.Batch{}, nil
}

func (f *fakeUploadBatchRepo) Close(_ context.Context, id uuid.UUID) error {
	b, ok := f.batches[id]
	if !ok {
		return kernel.ErrNotFound
	}
	if b.Status != domain.BatchOpen {
		return kernel.InvalidState("batch is not open")
	}
	b.Status = domain.BatchProcessing
	f.closeCalls++
	return nil
}

type fakeUploadDocRepo struct {
	bySHA       map[string]*domain.Document
	byID        map[uuid.UUID]*domain.Document
	byTitle     map[string]*domain.Document
	createCalls int
}

func newFakeUploadDocRepo() *fakeUploadDocRepo {
	return &fakeUploadDocRepo{bySHA: map[string]*domain.Document{}, byID: map[uuid.UUID]*domain.Document{}, byTitle: map[string]*domain.Document{}}
}

func (f *fakeUploadDocRepo) Get(_ context.Context, id uuid.UUID) (*domain.Document, error) {
	d, ok := f.byID[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *d
	return &cp, nil
}

func (f *fakeUploadDocRepo) List(_ context.Context, _ DocumentFilter) ([]domain.Document, string, error) {
	return []domain.Document{}, "", nil
}

func (f *fakeUploadDocRepo) GetBySHA256(_ context.Context, shaHex string) (*domain.Document, error) {
	d, ok := f.bySHA[strings.ToLower(shaHex)]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *d
	return &cp, nil
}

func (f *fakeUploadDocRepo) Create(_ context.Context, _ postgres.Querier, d *domain.Document) error {
	key := strings.ToLower(d.SHA256)
	if _, ok := f.bySHA[key]; ok {
		return kernel.DuplicateDocument("duplicate document")
	}
	f.createCalls++
	cp := *d
	f.bySHA[key] = &cp
	f.byID[d.ID] = &cp
	f.byTitle[d.BatchID.String()+"\x00"+d.Filename] = &cp
	return nil
}

func (f *fakeUploadDocRepo) FindByBatchAndTitle(_ context.Context, _ postgres.Querier, batchID uuid.UUID, title string) (*domain.Document, error) {
	if d, ok := f.byTitle[batchID.String()+"\x00"+title]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, kernel.ErrNotFound
}

func (f *fakeUploadDocRepo) AppendPage(_ context.Context, _ postgres.Querier, id uuid.UUID, sizeBytes int64) (*domain.Document, error) {
	d, ok := f.byID[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	n := 1
	if d.PageCount != nil {
		n = *d.PageCount
	}
	n++
	d.PageCount = &n
	d.SizeBytes += sizeBytes
	cp := *d
	return &cp, nil
}

func (f *fakeUploadDocRepo) UpdateDocType(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ int, _ string, _ *uuid.UUID) (*domain.Document, error) {
	return nil, kernel.ErrNotFound
}

func (f *fakeUploadDocRepo) ResetForReprocess(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ domain.DocumentStatus) error {
	return nil
}

func (f *fakeUploadDocRepo) GetPage(_ context.Context, _ uuid.UUID, _ int) (*domain.PageView, error) {
	return nil, kernel.ErrNotFound
}

type fakeUploadObjectStore struct {
	blobs        map[string][]byte
	presignCalls int
	putCalls     int
	presignErr   error
	putErr       error
}

func newFakeUploadObjectStore() *fakeUploadObjectStore {
	return &fakeUploadObjectStore{blobs: map[string][]byte{}}
}

func (f *fakeUploadObjectStore) PresignPutURL(_ context.Context, key, contentType string) (string, time.Time, error) {
	if f.presignErr != nil {
		return "", time.Time{}, f.presignErr
	}
	f.presignCalls++
	return "https://minio.test/" + key, time.Now().Add(time.Minute), nil
}

func (f *fakeUploadObjectStore) Put(_ context.Context, key, _, _ string, body []byte) error {
	if f.putErr != nil {
		return f.putErr
	}
	cp := append([]byte(nil), body...)
	f.blobs[key] = cp
	f.putCalls++
	return nil
}

func (f *fakeUploadObjectStore) Head(_ context.Context, key string) (int64, string, error) {
	b, ok := f.blobs[key]
	if !ok {
		return 0, "", kernel.ErrNotFound
	}
	return int64(len(b)), "application/octet-stream", nil
}

func (f *fakeUploadObjectStore) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := f.blobs[key]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

func (f *fakeUploadObjectStore) ContentSHA256(_ context.Context, key string) (string, error) {
	b, ok := f.blobs[key]
	if !ok {
		return "", kernel.ErrNotFound
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

type enqueueCounter struct {
	calls int
	kinds []queue.Kind
}

func (e *enqueueCounter) fn(_ context.Context, _ postgres.Querier, kind queue.Kind, _ any, _ string) error {
	e.calls++
	e.kinds = append(e.kinds, kind)
	return nil
}

func newUploadServiceHarness(openBatches ...*domain.Batch) (*UploadService, *fakeUploadBatchRepo, *fakeUploadDocRepo, *fakeUploadObjectStore, *enqueueCounter) {
	br := newFakeUploadBatchRepo(openBatches...)
	dr := newFakeUploadDocRepo()
	ob := newFakeUploadObjectStore()
	ec := &enqueueCounter{}
	svc := NewUploadService(UploadDeps{
		Batches: br,
		Docs:    dr,
		Pool:    nil,
		Objects: ob,
		HMACKey: []byte("test-secret-32-bytes-long-12345678"),
		Enqueue: ec.fn,
	})
	return svc, br, dr, ob, ec
}

func openBatch() *domain.Batch {
	return &domain.Batch{ID: uuid.New(), Name: "b", Status: domain.BatchOpen, Grouping: domain.GroupOneFileOneDoc}
}

func closedBatch() *domain.Batch {
	return &domain.Batch{ID: uuid.New(), Name: "closed", Status: domain.BatchProcessing, Grouping: domain.GroupOneFileOneDoc}
}

func validDeclared(ref, name, sha string, size int64) DeclaredFile {
	return DeclaredFile{ClientRef: ref, Filename: name, Size: size, ContentType: "application/pdf", SHA256: sha}
}

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// --- RequestUploads ---

func TestRequestUploadsValidation(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, _, _, _, _ := newUploadServiceHarness(b)

	tests := []struct {
		name    string
		files   []DeclaredFile
		code    kernel.ErrorCode
		status  int
		batchID uuid.UUID
	}{
		{name: "empty files 400", files: nil, code: kernel.CodeBadRequest, status: 400, batchID: b.ID},
		{
			name:    "too many files 400",
			files:   make([]DeclaredFile, domain.MaxFilesPerReq+1),
			code:    kernel.CodeBadRequest,
			status:  400,
			batchID: b.ID,
		},
		{
			name:    "invalid file validation error",
			files:   []DeclaredFile{{ClientRef: "", Filename: "", Size: 0, ContentType: "video/mp4", SHA256: "zzz"}},
			code:    kernel.CodeValidationFailed,
			status:  422,
			batchID: b.ID,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := tt.files
			// Fill the >500 case with otherwise-valid entries so the
			// length guard is what fires.
			if len(files) > 0 && files[0].ClientRef == "" && tt.name == "too many files 400" {
				for i := range files {
					files[i] = validDeclared("r", "a.pdf", strings.Repeat("a", 64), 10)
				}
			}
			_, err := svc.RequestUploads(ctx, tt.batchID, files)
			if err == nil {
				t.Fatalf("want error")
			}
			if got := kernel.CodeOf(err); got != tt.code {
				t.Fatalf("code = %q, want %q (%v)", got, tt.code, err)
			}
			if got := kernel.StatusOf(err); got != tt.status {
				t.Fatalf("status = %d, want %d", got, tt.status)
			}
		})
	}
}

func TestRequestUploadsClosedBatch(t *testing.T) {
	ctx := context.Background()
	b := closedBatch()
	svc, _, _, _, _ := newUploadServiceHarness(b)
	_, err := svc.RequestUploads(ctx, b.ID, []DeclaredFile{validDeclared("r1", "a.pdf", strings.Repeat("a", 64), 10)})
	if err == nil {
		t.Fatal("want invalid_state")
	}
	if got := kernel.CodeOf(err); got != kernel.CodeInvalidState {
		t.Fatalf("code = %q, want invalid_state", got)
	}
}

func TestRequestUploadsHappyAndDuplicate(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, _, docs, objs, _ := newUploadServiceHarness(b)
	sha := strings.Repeat("b", 64)

	tickets, err := svc.RequestUploads(ctx, b.ID, []DeclaredFile{validDeclared("ref1", "doc.pdf", sha, 100)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tickets) != 1 || tickets[0].DuplicateOf != nil {
		t.Fatalf("want 1 fresh ticket, got %+v", tickets)
	}
	if tickets[0].UploadID == "" || tickets[0].URL == "" {
		t.Fatalf("ticket must carry upload id + url: %+v", tickets[0])
	}
	if objs.presignCalls != 1 {
		t.Fatalf("presign calls = %d, want 1", objs.presignCalls)
	}

	// Duplicate by sha returns a DuplicateOf ticket without presign.
	existing := &domain.Document{ID: uuid.New(), BatchID: b.ID, SHA256: sha}
	docs.bySHA[strings.ToLower(sha)] = existing
	tickets2, err := svc.RequestUploads(ctx, b.ID, []DeclaredFile{validDeclared("ref2", "other.pdf", sha, 100)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tickets2) != 1 || tickets2[0].DuplicateOf == nil || *tickets2[0].DuplicateOf != existing.ID {
		t.Fatalf("want duplicate ticket, got %+v", tickets2)
	}
}

// --- CompleteUploads ---

func TestCompleteUploadsBadTicketRejectedNotFound(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, _, _, _, ec := newUploadServiceHarness(b)
	res, err := svc.CompleteUploads(ctx, b.ID, []string{"bogus-token"}, false)
	if err != nil {
		t.Fatalf("bad ticket must reject, not error: %v", err)
	}
	if res.Accepted != 0 || len(res.Rejected) != 1 || res.Rejected[0].Code != "not_found" {
		t.Fatalf("want 1 not_found rejection, got %+v", res)
	}
	if ec.calls != 0 {
		t.Fatalf("no enqueue on rejection, got %d", ec.calls)
	}
}

func TestCompleteUploadsWrongBatchBadRequest(t *testing.T) {
	ctx := context.Background()
	a := openBatch()
	c := openBatch()
	svc, _, _, _, _ := newUploadServiceHarness(a, c)
	uf := domain.UploadFile{ClientRef: "r1", Filename: "a.pdf", Size: 10, ContentType: "application/pdf", SHA256: strings.Repeat("c", 64)}
	token := domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), a.ID, uf, time.Now())
	_, err := svc.CompleteUploads(ctx, c.ID, []string{token}, false)
	if err == nil {
		t.Fatal("want bad request for cross-batch ticket")
	}
	if got := kernel.CodeOf(err); got != kernel.CodeBadRequest {
		t.Fatalf("code = %q, want bad_request", got)
	}
}

func TestCompleteUploadsHappyAndChecksumMismatch(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, br, _, objs, ec := newUploadServiceHarness(b)
	_ = br

	content := []byte("%PDF-1.4 happy content")
	sha := shaOf(content)
	uf := domain.UploadFile{ClientRef: "ref1", Filename: "doc.pdf", Size: int64(len(content)), ContentType: "application/pdf", SHA256: sha}
	token := domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), b.ID, uf, time.Now())
	key := uploadObjectKey(b.ID, "ref1", "doc.pdf")
	objs.blobs[key] = append([]byte(nil), content...)

	res, err := svc.CompleteUploads(ctx, b.ID, []string{token}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Accepted != 1 || res.DocumentsCreated != 1 || len(res.Rejected) != 0 {
		t.Fatalf("want 1 accepted, got %+v", res)
	}
	if ec.calls != 1 || ec.kinds[0] != queue.KindPreprocess {
		t.Fatalf("want 1 preprocess enqueue, got %+v", ec.kinds)
	}

	// Checksum mismatch: same ticket shape, tampered bytes.
	content2 := []byte("%PDF-1.4 other content...........X")
	sha2 := shaOf([]byte("%PDF-1.4 expected content........"))
	uf2 := domain.UploadFile{ClientRef: "ref2", Filename: "doc2.pdf", Size: int64(len(content2)), ContentType: "application/pdf", SHA256: sha2}
	token2 := domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), b.ID, uf2, time.Now())
	objs.blobs[uploadObjectKey(b.ID, "ref2", "doc2.pdf")] = content2
	res2, err := svc.CompleteUploads(ctx, b.ID, []string{token2}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res2.Rejected) != 1 || res2.Rejected[0].Code != "checksum_mismatch" {
		t.Fatalf("want checksum_mismatch, got %+v", res2)
	}

	// Missing object -> not_found rejection.
	uf3 := domain.UploadFile{ClientRef: "ref3", Filename: "missing.pdf", Size: 5, ContentType: "application/pdf", SHA256: strings.Repeat("d", 64)}
	token3 := domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), b.ID, uf3, time.Now())
	res3, err := svc.CompleteUploads(ctx, b.ID, []string{token3}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res3.Rejected) != 1 || res3.Rejected[0].Code != "not_found" {
		t.Fatalf("want not_found for missing object, got %+v", res3)
	}
}

func TestCompleteUploadsCloseBatch(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, br, _, objs, _ := newUploadServiceHarness(b)
	content := []byte("close me")
	sha := shaOf(content)
	uf := domain.UploadFile{ClientRef: "r", Filename: "a.pdf", Size: int64(len(content)), ContentType: "application/pdf", SHA256: sha}
	token := domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), b.ID, uf, time.Now())
	objs.blobs[uploadObjectKey(b.ID, "r", "a.pdf")] = content
	if _, err := svc.CompleteUploads(ctx, b.ID, []string{token}, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := br.Get(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.BatchProcessing {
		t.Fatalf("batch must be closed, got %q", got.Status)
	}
}

func TestCompleteUploadsByFolderMergesIntoOneDocument(t *testing.T) {
	// P0: by_folder must create ONE document per folder, not one per file.
	ctx := context.Background()
	b := openBatch()
	b.Grouping = domain.GroupByFolder
	svc, _, docs, objs, ec := newUploadServiceHarness(b)
	mkToken := func(clientRef, filename, body string) string {
		sum := shaOf([]byte(body))
		uf := domain.UploadFile{ClientRef: clientRef, Filename: filename, Size: int64(len(body)), ContentType: "application/pdf", SHA256: sum}
		return domain.MintUploadID([]byte("test-secret-32-bytes-long-12345678"), b.ID, uf, time.Now())
	}
	t1 := mkToken("1245-21/договор.pdf", "договор.pdf", "%PDF file one.........")
	t2 := mkToken("1245-21/заявление.jpg", "заявление.jpg", "%PDF file two.........")
	objs.blobs[uploadObjectKey(b.ID, "1245-21/договор.pdf", "договор.pdf")] = []byte("%PDF file one.........")
	objs.blobs[uploadObjectKey(b.ID, "1245-21/заявление.jpg", "заявление.jpg")] = []byte("%PDF file two.........")
	res, err := svc.CompleteUploads(ctx, b.ID, []string{t1, t2}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Accepted != 2 {
		t.Fatalf("both files accepted, got %+v", res)
	}
	if res.DocumentsCreated != 1 {
		t.Fatalf("by_folder must create exactly 1 document, got %d", res.DocumentsCreated)
	}
	if ec.calls != 1 {
		t.Fatalf("one preprocess job for the merged doc, got %d", ec.calls)
	}
	if docs.createCalls != 1 {
		t.Fatalf("one Create call, got %d", docs.createCalls)
	}
	// Folder document carries the folder title and 2 pages.
	var folderDoc *domain.Document
	for _, d := range docs.byID {
		folderDoc = d
	}
	if folderDoc == nil {
		t.Fatal("no document created")
	}
	if folderDoc.Filename != "1245-21" {
		t.Fatalf("folder doc title = %q, want folder name", folderDoc.Filename)
	}
	if folderDoc.PageCount == nil || *folderDoc.PageCount != 2 {
		t.Fatalf("folder doc must have 2 pages, got %+v", folderDoc.PageCount)
	}
	if folderDoc.SizeBytes != int64(len("%PDF file one.........")+len("%PDF file two.........")) {
		t.Fatalf("folder doc size must sum both files, got %d", folderDoc.SizeBytes)
	}
}

// --- StoreMultipart ---

func TestStoreMultipartValidation(t *testing.T) {
	ctx := context.Background()
	b := openBatch()
	svc, _, _, _, _ := newUploadServiceHarness(b)

	if _, err := svc.StoreMultipart(ctx, b.ID, nil); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf("empty must be 400, got %v", err)
	}
	many := make([]MultipartFile, 21)
	for i := range many {
		many[i] = MultipartFile{Filename: "a.pdf", ContentType: "application/pdf", Size: 1, Body: []byte("x")}
	}
	if _, err := svc.StoreMultipart(ctx, b.ID, many); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf(">20 must be 400, got %v", err)
	}
}

func TestStoreMultipartHappyAndErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("happy path persists + enqueues", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, ec := newUploadServiceHarness(b)
		body := []byte("%PDF-1.4 small")
		res, err := svc.StoreMultipart(ctx, b.ID, []MultipartFile{{Filename: "scan.pdf", ContentType: "application/pdf", Size: int64(len(body)), Body: body}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Accepted != 1 || res.DocumentsCreated != 1 {
			t.Fatalf("want 1 accepted, got %+v", res)
		}
		if ec.calls != 1 {
			t.Fatalf("want 1 enqueue, got %d", ec.calls)
		}
	})
	t.Run("unsupported media type 415", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, _ := newUploadServiceHarness(b)
		body := []byte("x")
		_, err := svc.StoreMultipart(ctx, b.ID, []MultipartFile{{Filename: "clip.mp4", ContentType: "video/mp4", Size: 1, Body: body}})
		if kernel.CodeOf(err) != kernel.CodeUnsupportedMediaType {
			t.Fatalf("want 415, got %v", err)
		}
	})
	t.Run("body size mismatch 400", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, _ := newUploadServiceHarness(b)
		_, err := svc.StoreMultipart(ctx, b.ID, []MultipartFile{{Filename: "a.pdf", ContentType: "application/pdf", Size: 10, Body: []byte("short")}})
		if kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want 400, got %v", err)
		}
	})
	t.Run("duplicate sha rejected", func(t *testing.T) {
		b := openBatch()
		svc, _, docs, _, _ := newUploadServiceHarness(b)
		body := []byte("dup-bytes")
		sha := shaOf(body)
		docs.bySHA[sha] = &domain.Document{ID: uuid.New(), SHA256: sha}
		res, err := svc.StoreMultipart(ctx, b.ID, []MultipartFile{{Filename: "dup.pdf", ContentType: "application/pdf", Size: int64(len(body)), Body: body}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Rejected) != 1 || res.Rejected[0].Code != "duplicate_document" {
			t.Fatalf("want duplicate_document, got %+v", res)
		}
	})
}

// --- StageRegistryImport ---

type fakeMultipartReader struct {
	*bytes.Reader
	closed bool
}

func (f *fakeMultipartReader) Close() error { f.closed = true; return nil }

func stagedWithBytes(name string, body []byte) StagedUpload {
	return StagedUpload{Filename: name, Size: int64(len(body)), Open: func() (MultipartReader, error) {
		return &fakeMultipartReader{Reader: bytes.NewReader(body)}, nil
	}}
}

const validMappingJSON = `{"sheet":"Reestr","header_row":1,"columns":{"case_number":"A","applicant_name":"B"}}`

func TestStageRegistryImportValidation(t *testing.T) {
	ctx := context.Background()
	b := openBatch()

	t.Run("bad mapping JSON 400", func(t *testing.T) {
		svc, _, _, _, _ := newUploadServiceHarness(b)
		_, err := svc.StageRegistryImport(ctx, b.ID, stagedWithBytes("r.xlsx", []byte("PK\x03\x04xx")), "{bad json")
		if kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want 400, got %v", err)
		}
	})
	t.Run("missing required columns 422", func(t *testing.T) {
		svc, _, _, _, _ := newUploadServiceHarness(b)
		_, err := svc.StageRegistryImport(ctx, b.ID, stagedWithBytes("r.xlsx", []byte("PK\x03\x04xx")), `{"sheet":"Reestr","header_row":1,"columns":{"case_number":"A"}}`)
		if err == nil {
			t.Fatal("want validation error for missing applicant_name")
		}
	})
	t.Run("non-zip bytes 415", func(t *testing.T) {
		svc, _, _, _, _ := newUploadServiceHarness(b)
		_, err := svc.StageRegistryImport(ctx, b.ID, stagedWithBytes("r.xlsx", []byte("not a zip at all")), validMappingJSON)
		if kernel.CodeOf(err) != kernel.CodeUnsupportedMediaType {
			t.Fatalf("want 415, got %v", err)
		}
	})
	t.Run("missing file part 400", func(t *testing.T) {
		svc, _, _, _, _ := newUploadServiceHarness(b)
		broken := StagedUpload{Filename: "r.xlsx", Open: func() (MultipartReader, error) {
			return nil, io.ErrUnexpectedEOF
		}}
		_, err := svc.StageRegistryImport(ctx, b.ID, broken, validMappingJSON)
		if kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want 400, got %v", err)
		}
	})
	t.Run("happy path stages + enqueues", func(t *testing.T) {
		svc, _, _, objs, ec := newUploadServiceHarness(b)
		zipBody := append([]byte("PK\x03\x04"), []byte("fake-xlsx-bytes")...)
		res, err := svc.StageRegistryImport(ctx, b.ID, stagedWithBytes("registry.xlsx", zipBody), validMappingJSON)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != "queued" || res.ImportID == "" {
			t.Fatalf("want queued result, got %+v", res)
		}
		if ec.calls != 1 || ec.kinds[0] != queue.KindRegistryImport {
			t.Fatalf("want 1 registry_import enqueue, got %+v", ec.kinds)
		}
		found := false
		for k := range objs.blobs {
			if strings.HasPrefix(k, "imports/"+b.ID.String()+"/") && strings.HasSuffix(k, ".xlsx") {
				found = true
			}
		}
		if !found {
			t.Fatalf("staged xlsx not stored, keys=%v", objs.blobs)
		}
	})
}

// --- ZIP intake (plan 2.1, PRD FR-1) ---

func buildZip(t *testing.T, members map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range members {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

var (
	zipPDF  = []byte("%PDF-1.7 fake scan body 1")
	zipJPG  = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46}
	zipNote = []byte("plain text notes, not a scan")
)

func TestStoreZipArchiveHappyPath(t *testing.T) {
	// by_folder batch: archive paths become clientRefs for grouping.
	b := openBatch()
	b.Grouping = domain.GroupByFolder
	svc, _, _, _, ec := newUploadServiceHarness(b)
	body := buildZip(t, map[string][]byte{
		"1245-21/договор.pdf":   zipPDF,
		"1245-21/заявление.jpg": zipJPG,
	})
	res, err := svc.StoreZipArchive(context.Background(), b.ID, "scans.zip", body)
	if err != nil {
		t.Fatalf("StoreZipArchive: %v", err)
	}
	if res.MembersTotal != 2 || res.MembersStored != 2 {
		t.Fatalf("want 2/2 members stored, got %+v", res)
	}
	if len(res.Rejected) != 0 {
		t.Fatalf("want no rejections, got %+v", res.Rejected)
	}
	if res.DocumentsCreated == 0 || ec.calls == 0 {
		t.Fatalf("members must create documents + enqueue preprocess: %+v calls=%d", res, ec.calls)
	}
}

func TestStoreZipArchiveSkipsBadMembers(t *testing.T) {
	b := openBatch()
	svc, _, _, _, _ := newUploadServiceHarness(b)
	body := buildZip(t, map[string][]byte{
		"ok.pdf":      zipPDF,
		"notes.txt":   zipNote,                                             // magic sniff rejects (extension ignored)
		"../evil.pdf": zipPDF,                                              // Zip-Slip rejected
		"nested.zip":  buildZip(t, map[string][]byte{"inner.pdf": zipPDF}), // no recursion
	})
	res, err := svc.StoreZipArchive(context.Background(), b.ID, "mixed.zip", body)
	if err != nil {
		t.Fatalf("StoreZipArchive: %v", err)
	}
	if res.MembersStored != 1 {
		t.Fatalf("want 1 stored (ok.pdf), got %+v", res)
	}
	want := map[string]bool{"unsupported_member_type": false, "unsafe_path": false}
	for _, r := range res.Rejected {
		if _, ok := want[r.Code]; ok {
			want[r.Code] = true
		}
	}
	for code, seen := range want {
		if !seen {
			t.Fatalf("want a %q rejection, got %+v", code, res.Rejected)
		}
	}
}

func TestStoreZipArchiveRejectsNonZip(t *testing.T) {
	svc, _, _, _, _ := newUploadServiceHarness(openBatch())
	if _, err := svc.StoreZipArchive(context.Background(), uuid.New(), "x.zip", []byte("not a zip")); err == nil {
		t.Fatal("non-zip body must be 415")
	} else if kernel.CodeOf(err) != kernel.CodeUnsupportedMediaType {
		t.Fatalf("want 415, got %v", err)
	}
}

func TestStoreZipArchiveCaps(t *testing.T) {
	// Member cap: 501 distinct tiny PDFs -> archive-level too_many_members
	// rejection, first 500 still stored. (Distinct bodies: identical bytes
	// would all hit the same sha dedup.)
	b := openBatch()
	svc, _, _, _, _ := newUploadServiceHarness(b)
	big := map[string][]byte{}
	for i := 0; i < domain.MaxZipMembers+1; i++ {
		big["f"+itoa(i)+".pdf"] = []byte("%PDF-1.7 member " + itoa(i))
	}
	res, err := svc.StoreZipArchive(context.Background(), b.ID, "big.zip", buildZip(t, big))
	if err != nil {
		t.Fatalf("StoreZipArchive: %v", err)
	}
	found := false
	for _, r := range res.Rejected {
		if r.Code == "too_many_members" {
			found = true
		}
	}
	if !found {
		t.Fatalf("want too_many_members rejection, got %+v", res.Rejected)
	}
	if res.MembersStored != domain.MaxZipMembers {
		t.Fatalf("want %d stored, got %d", domain.MaxZipMembers, res.MembersStored)
	}
}
