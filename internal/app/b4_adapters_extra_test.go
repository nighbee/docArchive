// B4 adapter extras: success-path forwarding for the audit adapters and
// the export enqueuer, all with in-memory fakes. Storage-backed Put/Get and
// pool-bound Begin/Claim paths need MinIO/Postgres and are skipped;
// payload-error content is covered in b4_adapters_test.go.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	registryapp "docarchive/internal/modules/registry/application"
	reviewapp "docarchive/internal/modules/review/application"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- fakes (in-memory, no pool) ---

// adapterTx implements postgres.Tx via embedding so the adapters' type
// assertion (tx.(postgres.Tx)) succeeds without a live connection.
// Only Exec is recorded; Query-family methods are never called on these paths.
type adapterTx struct {
	postgres.Tx
	execs int
}

func (f *adapterTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	f.execs++
	return pgconn.CommandTag{}, nil
}

type recQuerier struct {
	sql  string
	args []any
	err  error
}

func (f *recQuerier) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sql = sql
	f.args = append([]any(nil), args...)
	return pgconn.CommandTag{}, f.err
}

func (f *recQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not used in unit tests")
}

func (f *recQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

// --- audit adapters: forward everything to write ---

func TestRegistryAudit_WriteForwards(t *testing.T) {
	actor := uuid.New()
	diff := map[string]any{"status": "approved"}
	var gotTx postgres.Tx
	var gotActor *uuid.UUID
	var gotAction, gotEntity, gotEntityID string
	var gotDiff map[string]any
	a := registryAudit{write: func(_ context.Context, tx postgres.Tx, actor *uuid.UUID, action, entity, entityID string, d map[string]any) error {
		gotTx, gotActor, gotAction, gotEntity, gotEntityID, gotDiff = tx, actor, action, entity, entityID, d
		return nil
	}}
	tx := &adapterTx{}
	if err := a.Write(context.Background(), registryapp.DB(tx), &actor, "review.decide", "task", "t-1", diff); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if gotTx == nil || gotActor == nil || *gotActor != actor {
		t.Fatalf("tx/actor not forwarded: %+v", gotActor)
	}
	if gotAction != "review.decide" || gotEntity != "task" || gotEntityID != "t-1" {
		t.Fatalf("strings not forwarded: %q %q %q", gotAction, gotEntity, gotEntityID)
	}
	if gotDiff["status"] != "approved" {
		t.Fatalf("diff not forwarded: %+v", gotDiff)
	}
}

func TestRegistryAudit_WritePropagatesError(t *testing.T) {
	boom := errors.New("audit down")
	a := registryAudit{write: func(context.Context, postgres.Tx, *uuid.UUID, string, string, string, map[string]any) error {
		return boom
	}}
	if err := a.Write(context.Background(), registryapp.DB(&adapterTx{}), nil, "a", "e", "id", nil); !errors.Is(err, boom) {
		t.Fatalf("want %v, got %v", boom, err)
	}
}

func TestReviewAudit_WriteForwards(t *testing.T) {
	actor := uuid.New()
	var gotAction string
	var gotActor *uuid.UUID
	a := reviewAudit{write: func(_ context.Context, _ postgres.Tx, actor *uuid.UUID, action, _, _ string, _ map[string]any) error {
		gotActor, gotAction = actor, action
		return nil
	}}
	tx := &adapterTx{}
	if err := a.Write(context.Background(), reviewapp.DB(tx), &actor, "export.request", "export", "e-1", nil); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if gotActor == nil || *gotActor != actor || gotAction != "export.request" {
		t.Fatalf("not forwarded: %v %q", gotActor, gotAction)
	}
}

func TestReviewAudit_WritePropagatesError(t *testing.T) {
	boom := errors.New("audit down")
	a := reviewAudit{write: func(context.Context, postgres.Tx, *uuid.UUID, string, string, string, map[string]any) error {
		return boom
	}}
	if err := a.Write(context.Background(), reviewapp.DB(&adapterTx{}), nil, "a", "e", "id", nil); !errors.Is(err, boom) {
		t.Fatalf("want %v, got %v", boom, err)
	}
}

// --- export enqueuer ---

func TestExportEnqueuer_EnqueueExport(t *testing.T) {
	e := exportEnqueuer{}
	q := &recQuerier{}
	exportID := uuid.New()
	if err := e.EnqueueExport(context.Background(), q, exportID); err != nil {
		t.Fatalf("EnqueueExport: %v", err)
	}
	for _, want := range []string{"INSERT INTO jobs", "ON CONFLICT (dedup_key) DO NOTHING"} {
		found := false
		for _, part := range []string{q.sql} {
			if len(part) >= len(want) && containsFold(part, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("SQL must contain %q, got %q", want, q.sql)
		}
	}
	if len(q.args) != 3 {
		t.Fatalf("args = %v, want 3", q.args)
	}
	if q.args[0] != queue.KindExport {
		t.Fatalf("kind = %v, want %v", q.args[0], queue.KindExport)
	}
	var payload map[string]string
	raw, ok := q.args[1].([]byte)
	if !ok {
		t.Fatalf("payload must be JSON bytes, got %T", q.args[1])
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("payload must unmarshal: %v", err)
	}
	if payload["export_id"] != exportID.String() {
		t.Fatalf("export_id = %v, want %v", payload["export_id"], exportID)
	}
	if q.args[2] != "export:"+exportID.String() {
		t.Fatalf("dedup = %v", q.args[2])
	}
}

func TestExportEnqueuer_PropagatesError(t *testing.T) {
	boom := errors.New("queue down")
	e := exportEnqueuer{}
	if err := e.EnqueueExport(context.Background(), &recQuerier{err: boom}, uuid.New()); !errors.Is(err, boom) {
		t.Fatalf("want %v, got %v", boom, err)
	}
}

// --- error message content ---

func TestLinkPayloadErrorMessages(t *testing.T) {
	tests := []struct {
		msg  string
		want string
	}{
		{msg: "", want: ""},
		{msg: "x", want: "x"},
		{msg: "invalid link_case payload", want: "invalid link_case payload"},
	}
	for _, tt := range tests {
		if got := errBadPayload(tt.msg).Error(); got != tt.want {
			t.Fatalf("Error() = %q, want %q", got, tt.want)
		}
	}
}

func containsFold(haystack, needle string) bool {
	if len(needle) > len(haystack) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
