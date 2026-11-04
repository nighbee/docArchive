// Package infrastructure exercises extraction repository SQL mapping with
// the in-memory fake postgres.Querier (no Docker): no-active-schema 404,
// schema JSON/threshold decoding, SetDocType/UpsertExtraction execs,
// latest-extraction fields passthrough.
package infrastructure

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/extraction/application"
	"docarchive/internal/modules/extraction/domain"
)

func TestRepository_ActiveSchemaNoActive(t *testing.T) {
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(_ ...any) error { return pgx.ErrNoRows }}
		},
	}
	r := NewRepository(q)
	if _, err := r.ActiveSchema(context.Background()); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("want 404 when no schema active, got %v", err)
	}
}

func TestRepository_ActiveSchemaMaps(t *testing.T) {
	id := uuid.New()
	wantSchema := map[string]any{"type": "object", "properties": map[string]any{"case_number": map[string]any{"type": "string"}}}
	rawSchema, _ := json.Marshal(wantSchema)
	rawHints, _ := json.Marshal(map[string]string{"case_number": "top-right"})
	threshold := 0.75
	row := []any{id, "appeal-v1", 3, rawSchema, []string{"applicant", "outcome"}, rawHints,
		[]string{"appeal"}, &threshold}
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			r := row
			return fakeRow{scan: func(dest ...any) error {
				if len(dest) != len(r) {
					return errScanMismatch
				}
				for i := range dest {
					if err := assign(dest[i], r[i]); err != nil {
						t.Fatalf("col %d: %v", i, err)
					}
				}
				return nil
			}}
		},
	}
	r := NewRepository(q)
	got, err := r.ActiveSchema(context.Background())
	if err != nil {
		t.Fatalf("ActiveSchema: %v", err)
	}
	if got.ID != id || got.Name != "appeal-v1" || got.Version != 3 {
		t.Fatalf("schema identity wrong: %+v", got)
	}
	if got.RequiredFields[1] != "outcome" {
		t.Fatalf("required fields not mapped: %v", got.RequiredFields)
	}
	if got.FieldHints["case_number"] != "top-right" {
		t.Fatalf("field hints not mapped: %v", got.FieldHints)
	}
	if got.ConfidenceThreshold != threshold {
		t.Fatalf("threshold = %v, want %v", got.ConfidenceThreshold, threshold)
	}
	if got.JSONSchema["type"] != "object" {
		t.Fatalf("json_schema not decoded: %v", got.JSONSchema)
	}
}

func TestRepository_SetDocTypeExec(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewRepository(q)
	docID := uuid.New()
	if err := r.SetDocType(context.Background(), q, docID, "appeal", 0.9); err != nil {
		t.Fatalf("SetDocType: %v", err)
	}
	if !strings.Contains(sawSQL, "doc_type_confidence") {
		t.Fatalf("SetDocType SQL must persist confidence, got: %s", sawSQL)
	}
	if len(sawArgs) != 3 {
		t.Fatalf("want (doc, type, conf) args, got %d", len(sawArgs))
	}
}

func TestRepository_UpsertExtractionRuns(t *testing.T) {
	stmts := []string{}
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			stmts = append(stmts, sql)
			return okTag(1), nil
		},
	}
	r := NewRepository(q)
	row := application.ExtractionRow{
		DocumentID: uuid.New(), SchemaID: uuid.New(),
		Fields:            map[string]domain.FieldValue{"case_number": {Value: "K-1", Confidence: 0.9, Status: "ok"}},
		OverallConfidence: 0.9, Model: "m", Status: "pending_review", AutoApproved: false,
		PromptTokens: 10, CompletionTokens: 5,
	}
	if err := r.UpsertExtraction(context.Background(), q, row); err != nil {
		t.Fatalf("UpsertExtraction: %v", err)
	}
	if len(stmts) != 2 {
		t.Fatalf("want 2 execs (supersede + upsert), got %d", len(stmts))
	}
	if !strings.Contains(stmts[0], "superseded") {
		t.Fatalf("first exec must supersede old schemas, got: %s", stmts[0])
	}
	if !strings.Contains(stmts[1], "ON CONFLICT (document_id, schema_id)") {
		t.Fatalf("second exec must upsert on (document_id, schema_id), got: %s", stmts[1])
	}
}

func TestRepository_GetLatestExtractionMapsFields(t *testing.T) {
	id, docID, schemaID := uuid.New(), uuid.New(), uuid.New()
	created := time.Now().Truncate(time.Millisecond)
	fields := json.RawMessage(`{"case_number":{"value":"K-1","confidence":0.9,"status":"ok"}}`)
	row := []any{id, docID, schemaID, "appeal-v1", 3, "m", 0.9, "pending_review", []byte(fields), 2, created}
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			r := row
			return fakeRow{scan: func(dest ...any) error {
				if len(dest) != len(r) {
					return errScanMismatch
				}
				for i := range dest {
					if err := assign(dest[i], r[i]); err != nil {
						t.Fatalf("col %d: %v", i, err)
					}
				}
				return nil
			}}
		},
	}
	r := NewRepository(q)
	got, err := r.GetLatestExtraction(context.Background(), docID)
	if err != nil {
		t.Fatalf("GetLatestExtraction: %v", err)
	}
	if got.ID != id || got.DocumentID != docID || got.SchemaName != "appeal-v1" || got.Version != 2 {
		t.Fatalf("wrong extraction mapped: %+v", got)
	}
	var decoded map[string]any
	if err := json.Unmarshal(got.Fields, &decoded); err != nil {
		t.Fatalf("fields JSON passthrough broken: %v", err)
	}
	if decoded["case_number"] == nil {
		t.Fatalf("fields missing case_number: %s", string(got.Fields))
	}
}
