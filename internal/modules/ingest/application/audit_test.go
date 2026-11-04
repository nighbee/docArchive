package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
)

type ingAuditRow struct {
	action   string
	entity   string
	entityID string
	actor    *uuid.UUID
	diff     map[string]any
	inTx     postgres.Tx
}

type ingAuditRec struct {
	rows []ingAuditRow
	err  error
}

func (f *ingAuditRec) Write(_ context.Context, tx postgres.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	if f.err != nil {
		return f.err
	}
	f.rows = append(f.rows, ingAuditRow{action: action, entity: entity, entityID: entityID, actor: actor, diff: diff, inTx: tx})
	return nil
}

// ingAuditRow1 is a QueryRow result that scans one int64 (the job id).
type ingJobRow struct{ id int64 }

func (r ingJobRow) Scan(dest ...any) error {
	*(dest[0].(*int64)) = r.id
	return nil
}

// ingAuditTx is a transaction whose statements all succeed.
type ingAuditTx struct{ committed int }

func (*ingAuditTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (*ingAuditTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (*ingAuditTx) QueryRow(context.Context, string, ...any) pgx.Row        { return ingJobRow{id: 7} }
func (t *ingAuditTx) Commit(context.Context) error {
	t.committed++
	return nil
}
func (*ingAuditTx) Rollback(context.Context) error { return nil }

// ingAuditPool is a postgres.Pool whose Begin hands out one shared tx.
type ingAuditPool struct {
	tx *ingAuditTx
}

func (p *ingAuditPool) Begin(context.Context) (postgres.Tx, error) { return p.tx, nil }
func (p *ingAuditPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (p *ingAuditPool) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (p *ingAuditPool) QueryRow(context.Context, string, ...any) pgx.Row        { return ingJobRow{id: 7} }

// ingAuditDocs serves only the document writes the patch/reprocess paths use.
type ingAuditDocs struct {
	DocumentRepository // unused methods panic if reached
	resetErr           error
}

func (f *ingAuditDocs) UpdateDocType(_ context.Context, _ postgres.Querier, id uuid.UUID, _ int, docType string, _ *uuid.UUID) (*domain.Document, error) {
	return &domain.Document{ID: id}, nil
}

func (f *ingAuditDocs) ResetForReprocess(context.Context, postgres.Querier, uuid.UUID, domain.DocumentStatus) error {
	return f.resetErr
}

func TestCreateBatchAuditsActor(t *testing.T) {
	actor := uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	pool := &ingAuditPool{tx: &ingAuditTx{}}
	rec := &ingAuditRec{}
	svc := NewServiceFull(newFakeBatchRepo(), nil, pool).WithAudit(rec.Write)

	b, err := svc.CreateBatch(ctx, CreateBatchInput{Name: "Q1 intake", ActorID: &actor})
	if err != nil {
		t.Fatalf("create batch: %v", err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "batch.create" || row.entity != "batch" || row.entityID != b.ID.String() {
		t.Fatalf("audit row = %+v, want batch.create for %s", row, b.ID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
}

func TestPatchDocumentAuditsInSameTx(t *testing.T) {
	actor, docID := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	tx := &ingAuditTx{}
	rec := &ingAuditRec{}
	svc := NewServiceFull(newFakeBatchRepo(), &ingAuditDocs{}, &ingAuditPool{tx: tx}).WithAudit(rec.Write)

	if _, err := svc.PatchDocument(ctx, docID, 2, "contract", nil); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "document.patch" || row.entity != "document" || row.entityID != docID.String() {
		t.Fatalf("audit row = %+v, want document.patch for %s", row, docID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	if row.diff["doc_type"] != "contract" || row.diff["expected_version"] != 2 {
		t.Fatalf("diff = %v", row.diff)
	}
	if row.inTx != tx || tx.committed != 1 {
		t.Fatalf("audit must be written inside the patch tx (committed=%d)", tx.committed)
	}
}

func TestPatchDocumentAuditFailureRollsBack(t *testing.T) {
	tx := &ingAuditTx{}
	rec := &ingAuditRec{err: errors.New("audit down")}
	svc := NewServiceFull(newFakeBatchRepo(), &ingAuditDocs{}, &ingAuditPool{tx: tx}).WithAudit(rec.Write)
	if _, err := svc.PatchDocument(context.Background(), uuid.New(), 1, "contract", nil); err == nil {
		t.Fatal("patch must fail when the audit row cannot be written")
	}
	if tx.committed != 0 {
		t.Fatalf("tx must not commit without its audit row (committed=%d)", tx.committed)
	}
}

func TestReprocessAuditsInSameTx(t *testing.T) {
	actor, docID := uuid.New(), uuid.New()
	ctx := kernel.WithActor(context.Background(), actor)
	tx := &ingAuditTx{}
	rec := &ingAuditRec{}
	svc := NewServiceFull(newFakeBatchRepo(), &ingAuditDocs{}, &ingAuditPool{tx: tx}).WithAudit(rec.Write)

	res, err := svc.Reprocess(ctx, docID, "ocr")
	if err != nil {
		t.Fatalf("reprocess: %v", err)
	}
	if len(rec.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if row.action != "document.reprocess" || row.entity != "document" || row.entityID != docID.String() {
		t.Fatalf("audit row = %+v, want document.reprocess for %s", row, docID)
	}
	if row.actor == nil || *row.actor != actor {
		t.Fatalf("audit actor = %v, want %s", row.actor, actor)
	}
	if row.diff["from_step"] != "ocr" || row.diff["job_id"] != res.JobID {
		t.Fatalf("diff = %v, want from_step=ocr job_id=%d", row.diff, res.JobID)
	}
	if row.inTx != tx || tx.committed != 1 {
		t.Fatalf("audit must be written inside the reprocess tx (committed=%d)", tx.committed)
	}
}

func TestUploadPathsJournalOneRowEach(t *testing.T) {
	ctx := kernel.WithActor(context.Background(), uuid.New())

	t.Run("multipart writes upload.multipart", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, _ := newUploadServiceHarness(b)
		rec := &ingAuditRec{}
		svc.WithAudit(&ingAuditPool{tx: &ingAuditTx{}}, rec.Write)
		body := []byte("%PDF-1.4 small")
		if _, err := svc.StoreMultipart(ctx, b.ID, []MultipartFile{{Filename: "scan.pdf", ContentType: "application/pdf", Size: int64(len(body)), Body: body}}); err != nil {
			t.Fatalf("store multipart: %v", err)
		}
		if len(rec.rows) != 1 || rec.rows[0].action != "upload.multipart" || rec.rows[0].entityID != b.ID.String() || rec.rows[0].entity != "batch" {
			t.Fatalf("audit rows = %+v, want one upload.multipart on batch %s", rec.rows, b.ID)
		}
		if rec.rows[0].actor == nil {
			t.Fatal("upload row must carry the caller")
		}
	})

	t.Run("zip writes one upload.archive row, not one per member", func(t *testing.T) {
		b := openBatch()
		b.Grouping = domain.GroupByFolder
		svc, _, _, _, _ := newUploadServiceHarness(b)
		rec := &ingAuditRec{}
		svc.WithAudit(&ingAuditPool{tx: &ingAuditTx{}}, rec.Write)
		body := buildZip(t, map[string][]byte{
			"1245-21/договор.pdf":   zipPDF,
			"1245-21/заявление.jpg": zipJPG,
		})
		if _, err := svc.StoreZipArchive(ctx, b.ID, "scans.zip", body); err != nil {
			t.Fatalf("store zip: %v", err)
		}
		if len(rec.rows) != 1 || rec.rows[0].action != "upload.archive" {
			t.Fatalf("audit rows = %+v, want exactly one upload.archive", rec.rows)
		}
		if rec.rows[0].diff["members_total"] != 2 {
			t.Fatalf("archive diff = %v, want members_total=2", rec.rows[0].diff)
		}
	})

	t.Run("complete writes upload.complete", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, _ := newUploadServiceHarness(b)
		rec := &ingAuditRec{}
		svc.WithAudit(&ingAuditPool{tx: &ingAuditTx{}}, rec.Write)
		if _, err := svc.CompleteUploads(ctx, b.ID, nil, true); err != nil {
			t.Fatalf("complete: %v", err)
		}
		if len(rec.rows) != 1 || rec.rows[0].action != "upload.complete" || rec.rows[0].diff["close_batch"] != true {
			t.Fatalf("audit rows = %+v, want one upload.complete with close_batch", rec.rows)
		}
	})

	t.Run("registry import stage writes registry_import.stage", func(t *testing.T) {
		b := openBatch()
		svc, _, _, _, _ := newUploadServiceHarness(b)
		rec := &ingAuditRec{}
		svc.WithAudit(&ingAuditPool{tx: &ingAuditTx{}}, rec.Write)
		body := buildZip(t, map[string][]byte{"sheet.xml": []byte("<a/>")})
		res, err := svc.StageRegistryImport(ctx, b.ID, stagedWithBytes("reestr.xlsx", body), validMappingJSON)
		if err != nil {
			t.Fatalf("stage import: %v", err)
		}
		if len(rec.rows) != 1 || rec.rows[0].action != "registry_import.stage" || rec.rows[0].entityID != b.ID.String() {
			t.Fatalf("audit rows = %+v, want one registry_import.stage", rec.rows)
		}
		if rec.rows[0].diff["import_id"] != res.ImportID {
			t.Fatalf("diff import_id = %v, want %s", rec.rows[0].diff["import_id"], res.ImportID)
		}
	})
}
