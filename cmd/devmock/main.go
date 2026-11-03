// Command devmock stands in for the LLM and OCR engines in local development
// and CI (the "local" environment in the test plan uses a mock LLM).
//
//	POST /v1/chat/completions  OpenAI-compatible; replies with a fixture JSON
//	GET  /v1/models            lists the "mock" model
//	POST /ocr                  returns fixed recognized text with line bboxes
//
// Set DEVMOCK_LLM_FIXTURE to a JSON file to override the canned extraction.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"
)

const defaultExtraction = `{
  "case_number":  {"value": "1245/21", "confidence": 0.97, "page_no": 1, "quote": "Обращение № 1245/21"},
  "applicant":    {"value": {"name": "ТОО «Пример»", "bin": "000000000000"}, "confidence": 0.93, "page_no": 1, "quote": "ТОО «Пример», БИН 000000000000"},
  "counterparty": {"value": {"name": "АО «НК «КТЖ»"}, "confidence": 0.71, "page_no": 2, "quote": "АО «НК «КТЖ»"},
  "outcome":      {"value": "recognized", "confidence": 0.9, "page_no": 3, "quote": "признать обстоятельства форс-мажорными"}
}`

func main() {
	addr := env("DEVMOCK_ADDR", ":8090")
	extraction := defaultExtraction
	if path := os.Getenv("DEVMOCK_LLM_FIXTURE"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("read fixture: %v", err)
		}
		extraction = string(b)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"object": "list", "data": []any{map[string]any{"id": "mock", "object": "model"}}})
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, map[string]any{
			"id":      "chatcmpl-mock",
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   req.Model,
			"choices": []any{map[string]any{
				"index":         0,
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": extraction},
			}},
			"usage": map[string]int{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
		})
	})
	mux.HandleFunc("POST /ocr", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"lang":       "rus",
			"confidence": 0.95,
			"lines": []any{
				map[string]any{"text": "Обращение № 1245/21", "bbox": []int{120, 80, 400, 32}, "confidence": 0.98},
				map[string]any{"text": "ТОО «Пример», БИН 000000000000", "bbox": []int{120, 130, 620, 32}, "confidence": 0.94},
			},
		})
	})

	log.Printf("devmock listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
