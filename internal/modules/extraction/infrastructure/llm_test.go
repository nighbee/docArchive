// Package infrastructure tests the OpenAI-compatible LLM client against an
// httptest stub — no network, no API key.
package infrastructure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"docarchive/internal/modules/extraction/application"
)

func llmStub(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func chatReq() application.ChatRequest {
	return application.ChatRequest{System: "sys", User: `{"text":"hi"}`}
}

func TestLLMResponseFormatFallback(t *testing.T) {
	// No schema: plain json_object for devmock/Ollama/older servers.
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m", "", time.Minute)
	if _, _, _, _, err := c.Complete(context.Background(), chatReq()); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	rf, ok := got["response_format"].(map[string]any)
	if !ok {
		t.Fatalf("response_format missing: %v", got)
	}
	if rf["type"] != "json_object" {
		t.Fatalf("response_format = %v, want json_object", rf)
	}
	if _, has := rf["json_schema"]; has {
		t.Fatalf("fallback must not carry json_schema: %v", rf)
	}
}

func TestLLMResponseFormatSchemaGuided(t *testing.T) {
	// With a schema: vLLM/OpenAI json_schema with strict decoding.
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m", "", time.Minute)
	schema := map[string]any{"type": "object", "properties": map[string]any{"case_number": map[string]any{"type": "string"}}}
	req := chatReq()
	req.JSONSchema = schema
	if _, _, _, _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	rf, ok := got["response_format"].(map[string]any)
	if !ok {
		t.Fatalf("response_format missing: %v", got)
	}
	if rf["type"] != "json_schema" {
		t.Fatalf("response_format = %v, want json_schema", rf)
	}
	js, ok := rf["json_schema"].(map[string]any)
	if !ok {
		t.Fatalf("json_schema member missing: %v", rf)
	}
	if js["name"] != "extraction" || js["strict"] != true {
		t.Fatalf("json_schema envelope wrong: %v", js)
	}
	inner, ok := js["schema"].(map[string]any)
	if !ok || inner["type"] != "object" {
		t.Fatalf("inner schema not passed through: %v", js)
	}
}

func TestLLMCompleteHappyPath(t *testing.T) {
	srv := llmStub(200, `{"id":"x","model":"stub-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"case_number\":\"A-1\"}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	defer srv.Close()
	c := NewClient(srv.URL, "want-model", "", time.Minute)
	content, model, pt, ct, err := c.Complete(context.Background(), chatReq())
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if content != `{"case_number":"A-1"}` {
		t.Fatalf("content = %q", content)
	}
	if model != "stub-model" {
		t.Fatalf("model = %q, want stub-model passthrough", model)
	}
	if pt != 10 || ct != 5 {
		t.Fatalf("tokens = %d/%d, want 10/5", pt, ct)
	}
}

func TestLLMCompleteUsageFallback(t *testing.T) {
	// Missing usage block: estimate from lengths, model falls back to config.
	srv := llmStub(200, `{"id":"x","model":"","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"a\":1}"}}]}`)
	defer srv.Close()
	c := NewClient(srv.URL, "cfg-model", "", time.Minute)
	content, model, pt, ct, err := c.Complete(context.Background(), chatReq())
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if content != `{"a":1}` {
		t.Fatalf("content = %q", content)
	}
	if model != "cfg-model" {
		t.Fatalf("model fallback = %q, want cfg-model", model)
	}
	if pt <= 0 || ct <= 0 {
		t.Fatalf("want estimated positive tokens, got %d/%d", pt, ct)
	}
}

func TestLLMTruncatedJSONRetriesThenFails(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[{"message":{"content":"{\"a\":"}}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m", "", time.Minute)
	_, _, _, _, err := c.Complete(context.Background(), chatReq())
	if err == nil {
		t.Fatal("want truncated-JSON error")
	}
	lerr, ok := err.(*LLMError)
	if !ok || !lerr.Retriable {
		t.Fatalf("want retriable LLMError, got %#v", err)
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("want truncated detail, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("want exactly 1 inline retry (2 calls), got %d", calls)
	}
}

func TestLLMTruncatedThenRecovers(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = w.Write([]byte(`{"id":"x","choices":[{"message":{"content":"{\"a\":"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"x","model":"m2","choices":[{"message":{"content":"{\"a\":1}"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m", "", time.Minute)
	content, _, _, _, err := c.Complete(context.Background(), chatReq())
	if err != nil {
		t.Fatalf("retry should recover: %v", err)
	}
	if content != `{"a":1}` {
		t.Fatalf("content = %q", content)
	}
}

func TestLLMStatusErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		retriable bool
	}{
		{name: "500 retriable", status: 500, retriable: true},
		{name: "429 retriable", status: 429, retriable: true},
		{name: "400 fatal", status: 400, retriable: false},
		{name: "401 fatal", status: 401, retriable: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := llmStub(tt.status, `{}`)
			defer srv.Close()
			c := NewClient(srv.URL, "m", "", time.Minute)
			_, _, _, _, err := c.Complete(context.Background(), chatReq())
			if err == nil {
				t.Fatal("want error")
			}
			lerr, ok := err.(*LLMError)
			if !ok {
				t.Fatalf("want *LLMError, got %T", err)
			}
			if lerr.Retriable != tt.retriable {
				t.Fatalf("retriable = %v, want %v (%v)", lerr.Retriable, tt.retriable, err)
			}
		})
	}
}

func TestLLMEmptyChoicesAndBadBody(t *testing.T) {
	t.Run("empty choices retriable", func(t *testing.T) {
		srv := llmStub(200, `{"id":"x","choices":[]}`)
		defer srv.Close()
		c := NewClient(srv.URL, "m", "", time.Minute)
		if _, _, _, _, err := c.Complete(context.Background(), chatReq()); err == nil {
			t.Fatal("want error for empty choices")
		}
	})
	t.Run("decode error retriable", func(t *testing.T) {
		srv := llmStub(200, `not json`)
		defer srv.Close()
		c := NewClient(srv.URL, "m", "", time.Minute)
		_, _, _, _, err := c.Complete(context.Background(), chatReq())
		lerr, ok := err.(*LLMError)
		if !ok || !lerr.Retriable {
			t.Fatalf("want retriable LLMError, got %#v", err)
		}
	})
}

func TestLLMTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m", "", 50*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _, _, _, err := c.Complete(ctx, chatReq())
	if err == nil {
		t.Fatal("want timeout error")
	}
	lerr, ok := err.(*LLMError)
	if !ok || !lerr.Retriable {
		t.Fatalf("want retriable LLMError, got %#v", err)
	}
}
