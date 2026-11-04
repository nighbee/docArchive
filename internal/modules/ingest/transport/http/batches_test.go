// Ingest transport tests: in-memory Fiber app.Test with stub application ports.
// Layer: Interface Adapters (HTTP transport). No Docker/DB/MinIO: the handler
// is wired via NewHandlerFull with a real *application.Service backed by stub
// repositories, plus a real UploadService with stub ObjectStore.
package http

import (
	"archive/zip"
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/httpserver"
	"docarchive/internal/platform/postgres"
)

// --- stubs ---

type stubBatchRepo struct {
	batches map[uuid.UUID]*domain.Batch
}

func (s *stubBatchRepo) Create(_ context.Context, b *domain.Batch) error {
	s.batches[b.ID] = b
	return nil
}

func (s *stubBatchRepo) Get(_ context.Context, id uuid.UUID) (*domain.Batch, error) {
	if b, ok := s.batches[id]; ok {
		return b, nil
	}
	return nil, kernel.ErrNotFound
}

func (s *stubBatchRepo) CountDocumentsByStatus(_ context.Context, _ uuid.UUID) (map[string]int, error) {
	return map[string]int{"uploaded": 1}, nil
}

func (s *stubBatchRepo) List(_ context.Context, _ string, _ int) ([]domain.Batch, error) {
	out := make([]domain.Batch, 0, len(s.batches))
	for _, b := range s.batches {
		out = append(out, *b)
	}
	return out, nil
}

func (s *stubBatchRepo) Close(_ context.Context, id uuid.UUID) error {
	b, ok := s.batches[id]
	if !ok {
		return kernel.ErrNotFound
	}
	return b.Close()
}

type stubDocRepo struct{}

func (s *stubDocRepo) Get(_ context.Context, _ uuid.UUID) (*domain.Document, error) {
	return nil, kernel.ErrNotFound
}

func (s *stubDocRepo) FindByBatchAndTitle(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ string) (*domain.Document, error) {
	return nil, kernel.ErrNotFound
}

func (s *stubDocRepo) AppendPage(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ int64) (*domain.Document, error) {
	return nil, kernel.ErrNotFound
}

func (s *stubDocRepo) List(_ context.Context, _ application.DocumentFilter) ([]domain.Document, string, error) {
	return nil, "", nil
}

func (s *stubDocRepo) GetBySHA256(_ context.Context, _ string) (*domain.Document, error) {
	return nil, nil
}

func (s *stubDocRepo) Create(_ context.Context, _ postgres.Querier, _ *domain.Document) error {
	return nil
}

func (s *stubDocRepo) UpdateDocType(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ int, _ string, _ *uuid.UUID) (*domain.Document, error) {
	return nil, kernel.ErrNotFound
}

func (s *stubDocRepo) ResetForReprocess(_ context.Context, _ postgres.Querier, _ uuid.UUID, _ domain.DocumentStatus) error {
	return nil
}

func (s *stubDocRepo) GetPage(_ context.Context, _ uuid.UUID, _ int) (*domain.PageView, error) {
	return nil, kernel.ErrNotFound
}

type stubObjects struct{}

func (s *stubObjects) PresignPutURL(_ context.Context, _, _ string) (string, time.Time, error) {
	return "https://storage.example/put", time.Now().Add(time.Hour), nil
}

func (s *stubObjects) Put(_ context.Context, _, _, _ string, _ []byte) error { return nil }

func (s *stubObjects) Head(_ context.Context, _ string) (int64, string, error) {
	return 0, "", nil
}

func (s *stubObjects) Get(_ context.Context, _ string) ([]byte, error) { return nil, nil }

func (s *stubObjects) ContentSHA256(_ context.Context, _ string) (string, error) { return "", nil }

// --- harness ---

type ingestFixture struct {
	app     *fiber.App
	batchID uuid.UUID
}

func newIngestFixture(t *testing.T) *ingestFixture {
	t.Helper()
	batches := &stubBatchRepo{batches: map[uuid.UUID]*domain.Batch{}}
	seed, err := domain.NewBatch("seed", domain.GroupOneFileOneDoc, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	batches.batches[seed.ID] = seed
	docs := &stubDocRepo{}
	svc := application.NewServiceFull(batches, docs, nil)
	uploads := application.NewUploadService(application.UploadDeps{
		Batches: batches, Docs: docs, Objects: &stubObjects{},
		HMACKey: []byte("test-hmac-key-0123456789"),
	})
	h := NewHandlerFull(svc, uploads, docs, nil)

	app := fiber.New(fiber.Config{ErrorHandler: ingestErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "tester", Role: "operator",
			Scopes: []string{
				identitydomain.ScopeDocumentsRead, identitydomain.ScopeDocumentsWrite,
				identitydomain.ScopeReviewWrite,
			},
		})
		return c.Next()
	})
	h.Register(app.Group("/api/v1"))
	return &ingestFixture{app: app, batchID: seed.ID}
}

func ingestErrorHandler(c *fiber.Ctx, err error) error {
	return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
		"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
	})
}

func doIngest(t *testing.T, app *fiber.App, method, target, contentType string, body []byte) (int, string) {
	t.Helper()
	var r *bytes.Reader
	if body == nil {
		r = bytes.NewReader(nil)
	} else {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

func jsonReq(t *testing.T, fx *ingestFixture, method, target, body string) (int, string) {
	t.Helper()
	return doIngest(t, fx.app, method, target, "application/json", []byte(body))
}

// --- tests ---

func TestCreateBatch_InvalidJSON400(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/batches", `{"name":`)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestGetBatch_BadUUID404(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := doIngest(t, fx.app, http.MethodGet, "/api/v1/batches/not-a-uuid", "", nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestGetBatch_OK(t *testing.T) {
	fx := newIngestFixture(t)
	got, body := doIngest(t, fx.app, http.MethodGet, "/api/v1/batches/"+fx.batchID.String(), "", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, fx.batchID.String()) {
		t.Fatalf("body missing batch id: %s", body)
	}
}

func TestListBatches_Defaults(t *testing.T) {
	fx := newIngestFixture(t)
	got, body := doIngest(t, fx.app, http.MethodGet, "/api/v1/batches", "", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, `"items"`) {
		t.Fatalf("body must carry items: %s", body)
	}
}

func TestRequestUploads_EmptyFiles400(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/uploads", `{"files":[]}`)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRequestUploads_OK(t *testing.T) {
	fx := newIngestFixture(t)
	got, body := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/uploads",
		`{"files":[{"client_ref":"c1","filename":"a.pdf","size":10,"content_type":"application/pdf","sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}]}`)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, `"uploads"`) {
		t.Fatalf("body must carry uploads: %s", body)
	}
}

func TestCompleteUploads_BadJSON400(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/uploads/complete", `{"upload_ids":`)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestUploadMultipart_NonMultipart400(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := doIngest(t, fx.app, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/files", "text/plain", []byte("hello"))
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestUploadArchive_AllShapes(t *testing.T) {
	fx := newIngestFixture(t)
	target := "/api/v1/batches/" + fx.batchID.String() + "/archive"
	// Missing file field.
	body, ctype := newMultipartBody(t, nil, "", "", nil)
	if got, _ := doIngest(t, fx.app, http.MethodPost, target, ctype, body.Bytes()); got != 400 {
		t.Fatalf("missing file: status = %d want 400", got)
	}
	// Wrong extension.
	body, ctype = newMultipartBody(t, nil, "file", "r.txt", []byte("hello"))
	if got, _ := doIngest(t, fx.app, http.MethodPost, target, ctype, body.Bytes()); got != 415 {
		t.Fatalf("non-zip: status = %d want 415", got)
	}
	// Happy path: one PDF member in a real zip.
	zb2 := new(bytes.Buffer)
	zw2 := zip.NewWriter(zb2)
	w, _ := zw2.Create("1245-21/договор.pdf")
	_, _ = w.Write([]byte("%PDF-1.7 fake"))
	_ = zw2.Close()
	body, ctype = newMultipartBody(t, nil, "file", "scans.zip", zb2.Bytes())
	got, resp := doIngest(t, fx.app, http.MethodPost, target, ctype, body.Bytes())
	if got != 202 {
		t.Fatalf("zip: status = %d want 202 body=%s", got, resp)
	}
	for _, want := range []string{`"members_stored":1`, `"archive"`, `"documents_created":1`} {
		if !strings.Contains(resp, want) {
			t.Fatalf("zip response must carry %s: %s", want, resp)
		}
	}
}

func newMultipartBody(t *testing.T, fields map[string]string, fileField, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if fileField != "" {
		fw, err := w.CreateFormFile(fileField, filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &b, w.FormDataContentType()
}

func TestRegistryImport_MissingMapping400(t *testing.T) {
	fx := newIngestFixture(t)
	body, ctype := newMultipartBody(t, nil, "file", "r.xlsx", append([]byte("PK\x03\x04"), 0, 0, 0))
	got, _ := doIngest(t, fx.app, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/registry-import", ctype, body.Bytes())
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryImport_MissingFile400(t *testing.T) {
	fx := newIngestFixture(t)
	body, ctype := newMultipartBody(t, map[string]string{"mapping": `{"columns":{"a":"A"}}`}, "", "", nil)
	got, _ := doIngest(t, fx.app, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/registry-import", ctype, body.Bytes())
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestRegistryImport_NonXLSX415(t *testing.T) {
	fx := newIngestFixture(t)
	body, ctype := newMultipartBody(t,
		map[string]string{"mapping": `{"sheet":"Reestr","header_row":1,"columns":{"case_number":"A","applicant_name":"B"}}`},
		"file", "r.txt", []byte("hello"))
	got, _ := doIngest(t, fx.app, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/registry-import", ctype, body.Bytes())
	if got != 415 {
		t.Fatalf("status = %d want 415", got)
	}
}

func TestRegistryImport_Accepted202(t *testing.T) {
	fx := newIngestFixture(t)
	zipMagic := append([]byte("PK\x03\x04"), make([]byte, 64)...)
	body, ctype := newMultipartBody(t,
		map[string]string{"mapping": `{"sheet":"Reestr","header_row":1,"columns":{"case_number":"A","applicant_name":"B"}}`},
		"file", "r.xlsx", zipMagic)
	got, respBody := doIngest(t, fx.app, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/registry-import", ctype, body.Bytes())
	if got != 202 {
		t.Fatalf("status = %d want 202 body=%s", got, respBody)
	}
}

func TestReprocess_BadStep422(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/documents/"+uuid.NewString()+"/reprocess", `{"from_step":"bogus"}`)
	if got != 422 {
		t.Fatalf("status = %d want 422", got)
	}
}

func TestReprocess_BadUUID404(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/documents/not-a-uuid/reprocess", `{"from_step":"ocr"}`)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestPatchDocument_MissingIfMatch428(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPatch, "/api/v1/documents/"+uuid.NewString(), `{"doc_type":"contract"}`)
	if got != 428 {
		t.Fatalf("status = %d want 428", got)
	}
}
