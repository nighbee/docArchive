// Registry export job tests: HandleExport with a real *application.ExportService
// backed by stub ports. No Docker/DB: pool and store stay nil because the
// paths under test fail before touching them.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/platform/queue"
)

// --- fakes (application ports, in-memory) ---

type exportFakeRepo struct {
	getOut map[uuid.UUID]*application.Export
	getErr error
}

func (f *exportFakeRepo) Create(_ context.Context, _ application.DB, _ *application.Export) error {
	return nil
}
func (f *exportFakeRepo) Get(_ context.Context, id uuid.UUID) (*application.Export, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if e, ok := f.getOut[id]; ok {
		cp := *e
		return &cp, nil
	}
	return nil, kernel.ErrNotFound
}
func (f *exportFakeRepo) MarkRunning(_ context.Context, _ application.DB, _ uuid.UUID) error {
	return nil
}
func (f *exportFakeRepo) MarkDone(_ context.Context, _ application.DB, _ uuid.UUID, _ string, _ int) error {
	return nil
}
func (f *exportFakeRepo) MarkFailed(_ context.Context, _ uuid.UUID, _ string) error { return nil }

func newTestHandler(repo *exportFakeRepo) *Handler {
	svc := application.NewExportService(repo, nil, nil, nil, nil)
	return NewHandler(svc)
}

func TestHandleExport_BadPayloadJSON(t *testing.T) {
	h := newTestHandler(&exportFakeRepo{})
	job := queue.Job{ID: 1, Kind: queue.KindExport, Payload: json.RawMessage(`{not-json`)}
	if _, err := h.HandleExport(context.Background(), job); err == nil {
		t.Fatal("malformed payload must return an error (retriable via queue.Fail)")
	}
}

func TestHandleExport_MissingExportID(t *testing.T) {
	h := newTestHandler(&exportFakeRepo{})
	job := queue.Job{ID: 2, Kind: queue.KindExport, Payload: json.RawMessage(`{}`)}
	if _, err := h.HandleExport(context.Background(), job); err == nil {
		t.Fatal("missing export_id must return an error")
	}
}

func TestHandleExport_MalformedExportID(t *testing.T) {
	h := newTestHandler(&exportFakeRepo{})
	job := queue.Job{ID: 3, Kind: queue.KindExport, Payload: json.RawMessage(`{"export_id":"nope"}`)}
	if _, err := h.HandleExport(context.Background(), job); err == nil {
		t.Fatal("non-UUID export_id must return an error")
	}
}

func TestHandleExport_UnknownExportID(t *testing.T) {
	h := newTestHandler(&exportFakeRepo{getErr: errors.New("db down")})
	job := queue.Job{ID: 4, Kind: queue.KindExport,
		Payload: json.RawMessage(`{"export_id":"` + uuid.NewString() + `"}`)}
	if _, err := h.HandleExport(context.Background(), job); err == nil {
		t.Fatal("repository error must propagate so the queue can retry/fail the job")
	}
}

func TestHandleExport_CommitIsNil(t *testing.T) {
	// Even on the not-found path the handler returns (nil Commit, err): the
	// runner treats Commit==nil as "no transactional follow-up".
	h := newTestHandler(&exportFakeRepo{})
	job := queue.Job{ID: 5, Kind: queue.KindExport,
		Payload: json.RawMessage(`{"export_id":"` + uuid.NewString() + `"}`)}
	commit, err := h.HandleExport(context.Background(), job)
	if err == nil {
		t.Fatal("unknown export id must error (kernel.ErrNotFound from repo)")
	}
	if commit != nil {
		t.Fatal("failed HandleExport must return a nil Commit")
	}
}
