// Registry export job tests: HandleExport with a real *application.ExportService
// backed by stub ports. No Docker/DB: pool and store stay nil because the
// paths under test fail before touching them.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- fakes (application ports, in-memory) ---

type exportFakeRepo struct {
	getOut map[uuid.UUID]*application.Export
	getErr error
}

func (f *exportFakeRepo) Create(_ context.Context, _ application.DB, e *application.Export) error {
	if f.getOut == nil {
		f.getOut = map[uuid.UUID]*application.Export{}
	}
	cp := *e
	f.getOut[e.ID] = &cp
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

// exportFakeAuditor records audit writes for the request/complete paths.
type exportFakeAuditor struct {
	calls []exportAuditCall
}

type exportAuditCall struct {
	action, entity, entityID string
	actor                    *uuid.UUID
	diff                     map[string]any
}

func (f *exportFakeAuditor) Write(_ context.Context, _ application.DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	f.calls = append(f.calls, exportAuditCall{action: action, entity: entity, entityID: entityID, actor: actor, diff: diff})
	return nil
}

// exportFakePool is a no-op transaction provider: Create commits against it
// so the audit path runs without a live database.
type exportFakePool struct{}

func (exportFakePool) Begin(context.Context) (postgres.Tx, error) {
	return exportFakeTx{}, nil
}

// exportFakeTx satisfies postgres.Tx with no-ops (in-memory fakes only).
type exportFakeTx struct{ postgres.Querier }

func (exportFakeTx) Commit(context.Context) error   { return nil }
func (exportFakeTx) Rollback(context.Context) error { return nil }

// exportFakeCases returns an empty page so RunExport renders zero rows.
type exportFakeCases struct{}

func (exportFakeCases) List(_ context.Context, _ application.CaseFilter) ([]domain.Case, string, error) {
	return nil, "", nil
}
func (exportFakeCases) Get(_ context.Context, _ uuid.UUID) (*domain.Case, error) {
	return nil, kernel.ErrNotFound
}
func (exportFakeCases) Patch(_ context.Context, _ application.DB, _ uuid.UUID, _ int, _ map[string]any, _ uuid.UUID) (*domain.Case, error) {
	return nil, kernel.ErrNotFound
}
func (exportFakeCases) RequiredFields(_ context.Context) ([]string, error) { return nil, nil }
func (exportFakeCases) RefreshAfterExtraction(_ context.Context, _ application.DB, _ uuid.UUID) (*uuid.UUID, error) {
	return nil, nil
}

// exportFakeStore swallows the artifact upload.
type exportFakeStore struct{}

func (exportFakeStore) Put(_ context.Context, _ string, _ []byte, _ string) error { return nil }
func (exportFakeStore) PresignedGet(_ context.Context, _ string, _ time.Duration) (string, error) {
	return "", nil
}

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

func TestExportAuditWrites(t *testing.T) {
	// export.request is audited in Create (actor attached); export.complete
	// is audited in RunExport (actorless worker context). Both must carry
	// the export id and format.
	// exportFakeRepo persists Created rows so RunExport can reload them.
	repo := &exportFakeRepo{getOut: map[uuid.UUID]*application.Export{}}
	svc := application.NewExportService(repo, &exportFakeCases{}, &exportFakePool{}, nil, &exportFakeStore{})
	aud := &exportFakeAuditor{}
	svc.WithAudit(aud)

	actor := uuid.New()
	created, err := svc.Create(context.Background(), application.CreateExportInput{
		Format: "csv", ActorID: actor,
	})
	if err != nil || created == nil {
		t.Fatalf("Create = %v, %v", created, err)
	}
	if len(aud.calls) != 1 || aud.calls[0].action != "export.request" {
		t.Fatalf("Create must write one export.request row, got %+v", aud.calls)
	}
	if aud.calls[0].actor == nil || *aud.calls[0].actor != actor {
		t.Fatalf("export.request must carry the actor: %+v", aud.calls[0])
	}
	if aud.calls[0].entityID != created.ID.String() || aud.calls[0].entity != "export" {
		t.Fatalf("export.request must target the export id: %+v", aud.calls[0])
	}

	if err := svc.RunExport(context.Background(), created.ID); err != nil {
		t.Fatalf("RunExport: %v", err)
	}
	if len(aud.calls) != 2 || aud.calls[1].action != "export.complete" {
		t.Fatalf("RunExport must append one export.complete row, got %+v", aud.calls)
	}
	if aud.calls[1].actor != nil {
		t.Fatalf("export.complete runs in the worker (no actor): %+v", aud.calls[1])
	}
	if aud.calls[1].entityID != created.ID.String() {
		t.Fatalf("export.complete must target the export id: %+v", aud.calls[1])
	}
	if aud.calls[1].diff["format"] != "csv" || aud.calls[1].diff["rows"] != 0 {
		t.Fatalf("export.complete must carry key/format/rows: %+v", aud.calls[1].diff)
	}
}
