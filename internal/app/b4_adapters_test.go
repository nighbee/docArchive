// B4 adapter contract tests: pure and wiring-level, no Docker/DB/MinIO.
// Layer: Infrastructure adapters (internal/app). Fail()/Claim() paths that
// need a pool are skipped; storage-backed Put/Get paths need MinIO and are skipped.
package app

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	extractiondomain "docarchive/internal/modules/extraction/domain"
	registryapp "docarchive/internal/modules/registry/application"
	reviewapp "docarchive/internal/modules/review/application"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

type notATx struct{ _ int }

var _ = notATx{}

// Write with non-pgx.Tx must fail (wiring bug sentinel).
func TestRegistryAudit_WriteNonTxErrors(t *testing.T) {
	a := registryAudit{write: func(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
		return nil
	}}
	// nil DB is not a pgx.Tx -> wiring-bug sentinel.
	err := a.Write(context.Background(), nil, nil, "a", "e", "id", nil)
	if err == nil {
		t.Fatal("Write with non-pgx.Tx must error")
	}
	// The sentinel is context.DeadlineExceeded by design (see b4_adapters.go).
	if err != context.DeadlineExceeded {
		t.Fatalf("err = %v want context.DeadlineExceeded", err)
	}
}

func TestReviewAudit_WriteNonTxErrors(t *testing.T) {
	a := reviewAudit{write: func(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
		return nil
	}}
	if err := a.Write(context.Background(), nil, nil, "a", "e", "id", nil); err == nil {
		t.Fatal("Write with non-pgx.Tx must error")
	}
}

func TestLinkPayloadError_Message(t *testing.T) {
	err := errBadPayload("boom-detail")
	lp, ok := err.(*linkPayloadError)
	if !ok {
		t.Fatalf("errBadPayload must return *linkPayloadError, got %T", err)
	}
	if lp.Error() != "boom-detail" {
		t.Fatalf("Error() = %q want %q", lp.Error(), "boom-detail")
	}
	var _ error = lp
}

func TestErrBadLinkPayload_Message(t *testing.T) {
	if errBadLinkPayload == nil {
		t.Fatal("errBadLinkPayload must be non-nil")
	}
	if errBadLinkPayload.Error() != "invalid link_case payload" {
		t.Fatalf("errBadLinkPayload = %q", errBadLinkPayload.Error())
	}
}

func TestLinkCaseAdapter_HandleBadPayload(t *testing.T) {
	a := linkCaseAdapter{}
	// Malformed JSON -> errBadLinkPayload.
	if _, err := a.Handle(context.Background(), queue.Job{Payload: []byte("{nope")}); err != errBadLinkPayload {
		t.Fatalf("malformed JSON err = %v want errBadLinkPayload", err)
	}
	// Valid JSON but non-UUID document_id -> errBadLinkPayload.
	if _, err := a.Handle(context.Background(), queue.Job{Payload: []byte(`{"document_id":"nope"}`)}); err != errBadLinkPayload {
		t.Fatalf("bad UUID err = %v want errBadLinkPayload", err)
	}
	// kernel.NotFound must not be confused with errBadLinkPayload.
	if errBadLinkPayload == kernel.ErrNotFound {
		t.Fatal("errBadLinkPayload must be distinct from kernel.ErrNotFound")
	}
}

func TestAdapters_SatisfyConsumerPorts(t *testing.T) {
	// Compile-time assertions already live in b4_adapters.go; this runtime
	// test documents the contract and fails loudly if signatures drift.
	var _ registryapp.Auditor = registryAudit{}
	var _ reviewapp.Auditor = reviewAudit{}
	var _ registryapp.Enqueuer = exportEnqueuer{}
	var _ registryapp.ObjectStore = objectStore{}
	var _ interface {
		LinkCase(ctx context.Context, q postgres.Querier, docID uuid.UUID, fields map[string]extractiondomain.FieldValue) (uuid.UUID, bool, error)
	} = linkCaseAdapter{}
}
