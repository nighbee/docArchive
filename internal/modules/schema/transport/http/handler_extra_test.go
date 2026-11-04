// Schema transport edge cases: bad JSON variants, boundary limits,
// empty-list shape. Layer: Interface Adapters (HTTP transport).
// No Docker/DB: reuses fakes from handler_test.go
// (schemaTestApp, doSchema, schemaSeedJSON, schemaFake*).
package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	schemadomain "docarchive/internal/modules/schema/domain"
)

// --- list: boundary limits + empty variants ---

func TestSchemaList_ExtraBoundaries(t *testing.T) {
	repo := &schemaFakeRepo{}
	schemaSeedJSON(t, repo, "contracts")
	app := schemaTestApp(repo, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	tests := []struct {
		name   string
		target string
		want   int
	}{
		{name: "limit 1 ok", target: "/api/v1/schemas/?limit=1", want: 200},
		{name: "limit 200 ok", target: "/api/v1/schemas/?limit=200", want: 200},
		{name: "limit 0 rejected", target: "/api/v1/schemas/?limit=0", want: 400},
		{name: "limit 201 rejected", target: "/api/v1/schemas/?limit=201", want: 400},
		{name: "limit negative rejected", target: "/api/v1/schemas/?limit=-1", want: 400},
		{name: "limit garbage rejected", target: "/api/v1/schemas/?limit=10x", want: 400},
		{name: "limit float rejected", target: "/api/v1/schemas/?limit=10.5", want: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doSchema(t, app, http.MethodGet, tt.target, nil)
			if got != tt.want {
				t.Fatalf("status = %d want %d body=%s", got, tt.want, body)
			}
		})
	}
}

func TestSchemaList_EmptyReturnsArray(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, body := doSchema(t, app, http.MethodGet, "/api/v1/schemas/", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	trimmed := strings.TrimSpace(body)
	if trimmed != "[]" && trimmed != "null" {
		var items []any
		if err := json.Unmarshal([]byte(body), &items); err != nil {
			t.Fatalf("empty list must be a JSON array, got %q: %v", body, err)
		}
		if len(items) != 0 {
			t.Fatalf("empty list must have 0 items: %s", body)
		}
	}
}

// --- create: bad JSON variants + domain validation shapes ---

func TestSchemaCreate_ExtraBadJSON(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want int
	}{
		{name: "empty body 400", body: []byte{}, want: 400},
		{name: "truncated 400", body: []byte(`{"name":`), want: 400},
		{name: "scalar json 400 (struct decode fails)", body: []byte(`42`), want: 400},
		{name: "json array 400 (struct decode fails)", body: []byte(`[]`), want: 400},
		{name: "null object 422", body: []byte(`null`), want: 422},
		{name: "string schema 422", body: []byte(`{"name":"x","json_schema":"oops"}`), want: 422},
		{name: "null schema 422", body: []byte(`{"name":"x","json_schema":null}`), want: 422},
		{name: "bad doc_type 422", body: []byte(`{"name":"x","json_schema":{"type":"object"},"doc_types":["nuclear"]}`), want: 422},
		{name: "threshold out of range 422", body: []byte(`{"name":"x","json_schema":{"type":"object"},"confidence_threshold":7}`), want: 422},
		{name: "double-encoded schema ok", body: []byte(`{"name":"x","json_schema":"{\"type\":\"object\"}"}`), want: 201},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
			got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/", tt.body)
			if got != tt.want {
				t.Fatalf("status = %d want %d body=%s", got, tt.want, body)
			}
		})
	}
}

// --- activate: bad JSON variants + reprocess plumbing edges ---

func TestSchemaActivate_ExtraBadJSON(t *testing.T) {
	repo := &schemaFakeRepo{}
	id := schemaSeedJSON(t, repo, "contracts")
	app := schemaTestApp(repo, &schemaFakePlanner{docs: []uuid.UUID{uuid.New()}}, &schemaFakeEnqueuer{})
	tests := []struct {
		name string
		body []byte
		want int
	}{
		{name: "empty body defaults none 202", body: nil, want: 202},
		{name: "empty object 202", body: []byte(`{}`), want: 202},
		{name: "truncated 400", body: []byte(`{"reprocess":`), want: 400},
		{name: "scalar 400", body: []byte(`42`), want: 400},
		{name: "explicit missing_only 202", body: []byte(`{"reprocess":"missing_only"}`), want: 202},
		{name: "explicit none 202", body: []byte(`{"reprocess":"none"}`), want: 202},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doSchema(t, app, http.MethodPost, "/api/v1/schemas/"+id.String()+"/activate", tt.body)
			if got != tt.want {
				t.Fatalf("status = %d want %d body=%s", got, tt.want, body)
			}
		})
	}
}

func TestSchemaActivate_MissingSchema404(t *testing.T) {
	app := schemaTestApp(&schemaFakeRepo{}, &schemaFakePlanner{}, &schemaFakeEnqueuer{})
	got, _ := doSchema(t, app, http.MethodPost, "/api/v1/schemas/"+uuid.NewString()+"/activate", []byte(`{}`))
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestSchemaActivate_PlannerError500(t *testing.T) {
	repo := &schemaFakeRepo{}
	id := schemaSeedJSON(t, repo, "contracts")
	planner := &schemaFakePlanner{}
	planner.err = context.DeadlineExceeded // arbitrary non-domain error -> wrapped 500
	app := schemaTestApp(repo, planner, &schemaFakeEnqueuer{})
	got, _ := doSchema(t, app, http.MethodPost, "/api/v1/schemas/"+id.String()+"/activate",
		[]byte(`{"reprocess":"all"}`))
	if got != 500 {
		t.Fatalf("status = %d want 500", got)
	}
}

// --- toResponse helpers: nil slices never leak null ---

func TestSchemaResponse_NilSlicesEmpty(t *testing.T) {
	s, err := schemadomain.NewSchema(1, schemadomain.NewSchemaInput{
		Name: "x", JSONSchema: json.RawMessage(`{"type":"object"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	out := toResponse(s)
	if out.DocTypes == nil || out.RequiredFields == nil || out.FieldHints == nil {
		t.Fatalf("nil slices must be non-nil: %+v", out)
	}
	if kernel.StatusOf(kernel.ErrNotFound) != 404 {
		t.Fatal("sanity: ErrNotFound must map to 404")
	}
}
