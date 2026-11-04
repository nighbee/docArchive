//go:build integration

package integration_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/kernel"
	ingestapp "docarchive/internal/modules/ingest/application"
	ingestdomain "docarchive/internal/modules/ingest/domain"
	ingestinfra "docarchive/internal/modules/ingest/infrastructure"
	"docarchive/internal/platform/postgres"
	"docarchive/test/integration/support"
)

// newTestPool connects a pool to the TestDB DSN and applies real migrations.
// Call support.NewDB(t) first in each test so the suite skips without Docker.
func newTestPool(t *testing.T, tdb *support.TestDB) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := postgres.Connect(ctx, tdb.DSN, 10)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	mctx, mcancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer mcancel()
	if err := postgres.Migrate(mctx, pool); err != nil {
		pool.Close()
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { pool.Close() })
	return pool
}

// createTestUser inserts a least-privilege user row for FK-bound tables.
func createTestUser(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	login := "integ-" + id.String()[:8]
	var got uuid.UUID
	err := pool.QueryRow(ctx,
		`INSERT INTO users (id, login, display_name, role) VALUES ($1,$2,$3,'operator') RETURNING id`,
		id, login, login).Scan(&got)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		// Break FK references first so user cleanup succeeds regardless of order.
		_, _ = pool.Exec(ctx, `DELETE FROM field_corrections WHERE user_id = $1`, id)
		_, _ = pool.Exec(ctx, `UPDATE review_tasks SET assignee_id = NULL WHERE assignee_id = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	})
	return got
}

func randomSHA256(t *testing.T) string {
	t.Helper()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(b[:])
}

func seedBatch(t *testing.T, pool *pgxpool.Pool, batchRepo *ingestinfra.BatchRepository) *ingestdomain.Batch {
	t.Helper()
	ctx := context.Background()
	b, err := ingestdomain.NewBatch("integ-"+uuid.NewString()[:8], ingestdomain.GroupOneFileOneDoc, []string{"integ"}, nil, nil)
	if err != nil {
		t.Fatalf("NewBatch: %v", err)
	}
	if err := batchRepo.Create(ctx, b); err != nil {
		t.Fatalf("batch create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM batches WHERE id = $1`, b.ID)
	})
	return b
}

func seedDocument(t *testing.T, pool *pgxpool.Pool, docRepo *ingestinfra.DocumentRepository, batchID uuid.UUID, status ingestdomain.DocumentStatus) *ingestdomain.Document {
	t.Helper()
	ctx := context.Background()
	d := &ingestdomain.Document{
		ID:          uuid.New(),
		BatchID:     batchID,
		Status:      status,
		SHA256:      randomSHA256(t),
		Filename:    "test.pdf",
		ContentType: "application/pdf",
		SizeBytes:   1234,
		ObjectKey:   "integ/" + uuid.NewString() + ".pdf",
	}
	if err := docRepo.Create(ctx, pool, d); err != nil {
		t.Fatalf("doc create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM documents WHERE id = $1`, d.ID)
	})
	return d
}

func TestBatchRepository_CreateGetListClose(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	batchRepo := ingestinfra.NewBatchRepository(pool)

	b := seedBatch(t, pool, batchRepo)

	got, err := batchRepo.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != b.ID || got.Name != b.Name {
		t.Fatalf("Get mismatch: %+v vs %+v", got, b)
	}
	if got.Status != ingestdomain.BatchOpen {
		t.Fatalf("new batch status = %q, want open", got.Status)
	}

	lst, err := batchRepo.List(ctx, "open", 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := false
	for _, x := range lst {
		if x.ID == b.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("List(open) missing created batch %v", b.ID)
	}

	if err := batchRepo.Close(ctx, b.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	closed, err := batchRepo.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("Get after close: %v", err)
	}
	if closed.Status != ingestdomain.BatchProcessing {
		t.Fatalf("after Close status = %q, want processing", closed.Status)
	}

	// Second close must fail: batch is not open.
	if err := batchRepo.Close(ctx, b.ID); err == nil {
		t.Fatal("second Close must fail")
	}

	// Get missing -> kernel.ErrNotFound.
	if _, err := batchRepo.Get(ctx, uuid.New()); err == nil {
		t.Fatal("Get missing must fail")
	}
}

func TestBatchRepository_CountDocumentsByStatus(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	batchRepo := ingestinfra.NewBatchRepository(pool)
	docRepo := ingestinfra.NewDocumentRepository(pool)

	b := seedBatch(t, pool, batchRepo)
	seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocUploaded)
	seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocUploaded)
	seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocOcrDone)

	byStatus, err := batchRepo.CountDocumentsByStatus(ctx, b.ID)
	if err != nil {
		t.Fatalf("CountDocumentsByStatus: %v", err)
	}
	if byStatus[string(ingestdomain.DocUploaded)] != 2 {
		t.Fatalf("uploaded = %d, want 2 (%v)", byStatus[string(ingestdomain.DocUploaded)], byStatus)
	}
	if byStatus[string(ingestdomain.DocOcrDone)] != 1 {
		t.Fatalf("ocr_done = %d, want 1 (%v)", byStatus[string(ingestdomain.DocOcrDone)], byStatus)
	}

	// Empty batch -> empty map, no error.
	empty := seedBatch(t, pool, batchRepo)
	m, err := batchRepo.CountDocumentsByStatus(ctx, empty.ID)
	if err != nil {
		t.Fatalf("empty count: %v", err)
	}
	if len(m) != 0 {
		t.Fatalf("empty batch counts = %v, want {}", m)
	}
}

func TestDocumentRepository_CRUD(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	batchRepo := ingestinfra.NewBatchRepository(pool)
	docRepo := ingestinfra.NewDocumentRepository(pool)

	b := seedBatch(t, pool, batchRepo)
	d := seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocUploaded)

	got, err := docRepo.Get(ctx, d.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.SHA256 != d.SHA256 || got.Filename != "test.pdf" {
		t.Fatalf("Get mismatch: %+v", got)
	}
	if got.Version != 1 {
		t.Fatalf("new doc version = %d, want 1", got.Version)
	}

	byHash, err := docRepo.GetBySHA256(ctx, d.SHA256)
	if err != nil {
		t.Fatalf("GetBySHA256: %v", err)
	}
	if byHash.ID != d.ID {
		t.Fatalf("GetBySHA256 id = %v, want %v", byHash.ID, d.ID)
	}

	// List filtered by batch.
	docs, _, err := docRepo.List(ctx, ingestapp.DocumentFilter{BatchID: &b.ID, Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := false
	for _, x := range docs {
		if x.ID == d.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("List(batch) missing doc %v", d.ID)
	}

	// List filtered by status (table-driven).
	seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocOcrDone)
	statusCases := []struct {
		name    string
		status  string
		wantMin int
	}{
		{name: "uploaded", status: string(ingestdomain.DocUploaded), wantMin: 1},
		{name: "ocr_done", status: string(ingestdomain.DocOcrDone), wantMin: 1},
		{name: "missing status", status: string(ingestdomain.DocFailed), wantMin: 0},
	}
	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			list, _, err := docRepo.List(ctx, ingestapp.DocumentFilter{BatchID: &b.ID, Statuses: tc.status, Limit: 50})
			if err != nil {
				t.Fatalf("List status %q: %v", tc.status, err)
			}
			if len(list) < tc.wantMin {
				t.Fatalf("List status %q = %d rows, want >= %d", tc.status, len(list), tc.wantMin)
			}
		})
	}
}

func TestDocumentRepository_UpdateDocType_VersionGuard(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	batchRepo := ingestinfra.NewBatchRepository(pool)
	docRepo := ingestinfra.NewDocumentRepository(pool)

	b := seedBatch(t, pool, batchRepo)
	d := seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocUploaded)

	beforeETag := kernel.FormatVersion(d.Version)

	updated, err := docRepo.UpdateDocType(ctx, pool, d.ID, d.Version, "contract", nil)
	if err != nil {
		t.Fatalf("UpdateDocType happy: %v", err)
	}
	if updated.Version != d.Version+1 {
		t.Fatalf("version = %d, want %d", updated.Version, d.Version+1)
	}
	afterETag := kernel.FormatVersion(updated.Version)
	if beforeETag == afterETag {
		t.Fatalf("ETag did not bump: %q == %q", beforeETag, afterETag)
	}
	if updated.DocType == nil || *updated.DocType != ingestdomain.DocTypeContract {
		t.Fatalf("doc_type = %+v, want contract", updated.DocType)
	}

	// Stale version must 412.
	_, err = docRepo.UpdateDocType(ctx, pool, d.ID, d.Version, "other", nil)
	if err == nil {
		t.Fatal("stale UpdateDocType must fail")
	}
	if code := kernel.CodeOf(err); code != kernel.CodePreconditionFailed {
		t.Fatalf("stale code = %q, want precondition_failed (%v)", code, err)
	}

	// Invalid doc_type must 422.
	_, err = docRepo.UpdateDocType(ctx, pool, d.ID, updated.Version, "nope", nil)
	if err == nil {
		t.Fatal("invalid doc_type must fail")
	}
	if code := kernel.CodeOf(err); code != kernel.CodeValidationFailed {
		t.Fatalf("invalid doc_type code = %q, want validation_failed", code)
	}
}

func TestDocumentRepository_ResetForReprocess(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	batchRepo := ingestinfra.NewBatchRepository(pool)
	docRepo := ingestinfra.NewDocumentRepository(pool)

	b := seedBatch(t, pool, batchRepo)
	d := seedDocument(t, pool, docRepo, b.ID, ingestdomain.DocFailed)

	if err := docRepo.ResetForReprocess(ctx, pool, d.ID, ingestdomain.DocUploaded); err != nil {
		t.Fatalf("ResetForReprocess: %v", err)
	}
	got, err := docRepo.Get(ctx, d.ID)
	if err != nil {
		t.Fatalf("Get after reset: %v", err)
	}
	if got.Status != ingestdomain.DocUploaded {
		t.Fatalf("status after reset = %q, want uploaded", got.Status)
	}

	// Missing doc -> ErrNotFound.
	if err := docRepo.ResetForReprocess(ctx, pool, uuid.New(), ingestdomain.DocUploaded); err == nil {
		t.Fatal("reset missing must fail")
	}
}
