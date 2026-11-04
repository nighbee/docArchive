package infrastructure

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/domain"
)

// --- TDD: repository SQL mapping without Docker (P0 follow-up to the live-DB
// failures: version echo, NULL scans, limit clamp) ---

func TestDocumentRepository_GetBySHA256BadHex(t *testing.T) {
	r := &DocumentRepository{db: &fakeQuerier{}}
	if _, err := r.GetBySHA256(context.Background(), "xyz"); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf("want 400, got %v", err)
	}
}

func TestDocumentRepository_GetNotFound(t *testing.T) {
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(_ ...any) error { return pgx.ErrNoRows }}
		},
	}
	r := &DocumentRepository{db: q}
	if _, err := r.Get(context.Background(), uuid.New()); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestDocumentRepository_CreateEchoesVersion(t *testing.T) {
	// P0 regression (live DB): Create must RETURNING version so the Go struct
	// carries version=1 for the immediate UpdateDocType optimistic check.
	now := time.Now()
	q := &fakeQuerier{
		row: func(_ context.Context, sql string, args ...any) pgx.Row {
			return fakeRow{scan: func(dest ...any) error {
				if len(dest) != 3 {
					return errScanMismatch
				}
				// version, created_at, updated_at
				if err := assign(dest[0], 1); err != nil {
					return err
				}
				return nil
			}}
		},
	}
	_ = now
	r := &DocumentRepository{db: q}
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	d := &domain.Document{
		ID: uuid.New(), BatchID: uuid.New(), Status: domain.DocUploaded,
		SHA256: sha, Filename: "a.pdf", ContentType: "application/pdf",
		SizeBytes: 10, ObjectKey: "raw/k",
	}
	if err := r.Create(context.Background(), q, d); err != nil {
		t.Fatalf("create: %v", err)
	}
	if d.Version != 1 {
		t.Fatalf("Create must echo version=1, got %d", d.Version)
	}
}

func TestDocumentRepository_ListClampsLimit(t *testing.T) {
	var sawLimit any
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
			// LIMIT $5 is args[4]
			sawLimit = args[4]
			return &fakeRows{}, nil
		},
	}
	r := &DocumentRepository{db: q}
	if _, _, err := r.List(context.Background(), application.DocumentFilter{Limit: 9999}); err != nil {
		t.Fatal(err)
	}
	if sawLimit != 51 {
		t.Fatalf("limit must clamp 9999 -> 51 (limit+1), got %v", sawLimit)
	}
}

func TestDocumentRepository_UpdateDocTypeVersionGuard(t *testing.T) {
	// Stale version -> PreconditionFailed (412), not silent overwrite.
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, args ...any) pgx.Row {
			// args: id, docType, caseID, expectedVersion; version mismatch
			// yields zero rows.
			_ = args
			return fakeRow{scan: func(_ ...any) error { return pgx.ErrNoRows }}
		},
	}
	r := &DocumentRepository{db: q}
	_, err := r.UpdateDocType(context.Background(), q, uuid.New(), 3, "contract", nil)
	if err == nil || kernel.CodeOf(err) != kernel.CodePreconditionFailed {
		t.Fatalf("want 412 precondition_failed, got %v", err)
	}
}

func TestDocumentRepository_ResetForReprocessMissing(t *testing.T) {
	q := &fakeQuerier{
		exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("SELECT 0"), nil
		},
	}
	r := &DocumentRepository{db: q}
	err := r.ResetForReprocess(context.Background(), q, uuid.New(), domain.DocUploaded)
	if err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("want 404 for missing doc, got %v", err)
	}
}

func TestDocumentRepository_FindByBatchAndTitle(t *testing.T) {
	id, batch := uuid.New(), uuid.New()
	now := time.Now()
	full := [][]any{
		{id, batch, (*uuid.UUID)(nil), (*string)(nil), string(domain.DocUploaded),
			[]byte{1}, "folder", "application/pdf", int64(10), "k", 1, 1, now, now},
	}
	q := &fakeQuerier{
		row: func(_ context.Context, sql string, _ ...any) pgx.Row {
			_ = sql
			return fakeRow{scan: func(dest ...any) error {
				switch len(dest) {
				case 1:
					// FindByBatchAndTitle id lookup.
					return assign(dest[0], id)
				case 14:
					// Get full row scan.
					for i := range dest {
						if err := assign(dest[i], full[0][i]); err != nil {
							t.Fatalf("col %d (%T <- %T): %v", i, dest[i], full[0][i], err)
						}
					}
					return nil
				default:
					return errScanMismatch
				}
			}}
		},
	}
	r := &DocumentRepository{db: q}
	got, err := r.FindByBatchAndTitle(context.Background(), q, batch, "folder")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.ID != id || got.Filename != "folder" {
		t.Fatalf("wrong doc: %+v", got)
	}
}
