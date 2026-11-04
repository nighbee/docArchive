// Ingest transport edge cases: list filters/limits, getBatch 404,
// createBatch trim/empty, requestUploads invalid JSON + >500 files.
// Layer: Interface Adapters (HTTP transport). No Docker/DB: reuses the
// stub harness from batches_test.go (newIngestFixture, doIngest, jsonReq).
package http

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// --- listBatches edges: status filter + limit clamp ---

func TestListBatches_StatusAndLimitEdges(t *testing.T) {
	fx := newIngestFixture(t)
	tests := []struct {
		name   string
		target string
	}{
		{name: "status open", target: "/api/v1/batches?status=open"},
		{name: "status empty", target: "/api/v1/batches?status="},
		{name: "status unknown passthrough", target: "/api/v1/batches?status=bogus"},
		{name: "limit zero", target: "/api/v1/batches?limit=0"},
		{name: "limit large", target: "/api/v1/batches?limit=999"},
		{name: "limit negative", target: "/api/v1/batches?limit=-5"},
		{name: "limit bogus defaults", target: "/api/v1/batches?limit=zzz"},
		{name: "status plus limit", target: "/api/v1/batches?status=open&limit=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doIngest(t, fx.app, http.MethodGet, tt.target, "", nil)
			if got != 200 {
				t.Fatalf("status = %d want 200 body=%s", got, body)
			}
			if !strings.Contains(body, `"items"`) {
				t.Fatalf("body must carry items: %s", body)
			}
		})
	}
}

// --- getBatch not-found ---

func TestGetBatch_NotFound404(t *testing.T) {
	fx := newIngestFixture(t)
	tests := []struct {
		name   string
		target string
	}{
		{name: "unknown uuid", target: "/api/v1/batches/" + uuid.NewString()},
		{name: "nil uuid", target: "/api/v1/batches/00000000-0000-0000-0000-000000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := doIngest(t, fx.app, http.MethodGet, tt.target, "", nil)
			if got != 404 {
				t.Fatalf("status = %d want 404", got)
			}
		})
	}
}

// --- createBatch trim / empty ---

func TestCreateBatch_TrimsName(t *testing.T) {
	fx := newIngestFixture(t)
	got, body := jsonReq(t, fx, http.MethodPost, "/api/v1/batches", `{"name":"  spaced batch  "}`)
	if got != 201 {
		t.Fatalf("status = %d want 201 body=%s", got, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	if out["name"] != "spaced batch" {
		t.Fatalf("name = %v want trimmed %q", out["name"], "spaced batch")
	}
}

func TestCreateBatch_EmptyName422(t *testing.T) {
	fx := newIngestFixture(t)
	tests := []struct {
		name string
		body string
	}{
		{name: "empty string", body: `{"name":""}`},
		{name: "whitespace only", body: `{"name":"   "}`},
		{name: "missing name", body: `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := jsonReq(t, fx, http.MethodPost, "/api/v1/batches", tt.body)
			// Domain NewBatch rejects blank names as validation_failed (422).
			if got != 422 {
				t.Fatalf("status = %d want 422 body=%s", got, body)
			}
			if !strings.Contains(body, "validation_failed") {
				t.Fatalf("body must carry validation_failed code: %s", body)
			}
		})
	}
}

// --- requestUploads invalid JSON + >500 files ---

func TestRequestUploads_InvalidJSON400(t *testing.T) {
	fx := newIngestFixture(t)
	tests := []struct {
		name string
		body string
	}{
		{name: "truncated", body: `{"files":`},
		{name: "not json", body: `not-json`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/uploads", tt.body)
			if got != 400 {
				t.Fatalf("status = %d want 400", got)
			}
		})
	}
}

func TestRequestUploads_BadBatchID404(t *testing.T) {
	fx := newIngestFixture(t)
	got, _ := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/not-a-uuid/uploads", `{"files":[{"client_ref":"c1","filename":"a.pdf","size":10,"content_type":"application/pdf","sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}]}`)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestRequestUploads_Over500Files400(t *testing.T) {
	fx := newIngestFixture(t)
	// Service-level guard: files must be 1..500 (domain.MaxFilesPerReq).
	var sb strings.Builder
	sb.WriteString(`{"files":[`)
	for i := 0; i < 501; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"client_ref":"c` + strings.Repeat("x", 4) + `","filename":"a.pdf","size":10,"content_type":"application/pdf","sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}`)
	}
	sb.WriteString(`]}`)
	got, body := jsonReq(t, fx, http.MethodPost, "/api/v1/batches/"+fx.batchID.String()+"/uploads", sb.String())
	if got != 400 {
		t.Fatalf("status = %d want 400 body=%s", got, body)
	}
}
