package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"docarchive/internal/modules/extraction/application"
)

var _ application.LLMClient = (*Client)(nil)

// Client is the OpenAI-compatible LLM backend:
// POST {LLM_BASE_URL}/chat/completions {model, messages, temperature:0,
// response_format}. With a request JSON schema the client asks for
// schema-guided decoding when the engine supports it:
//   - vLLM/OpenAI json_schema:  {type: "json_schema", json_schema: {name, schema, strict}}
//   - plain json_object servers ignore the unknown "json_schema" member and
//     fall back to unconstrained JSON (validation still runs downstream).
//
// Timeout 3m from config.LLM.Timeout.
// ONE inline retry on truncated JSON, then the job fails retriable.
type Client struct {
	baseURL string
	model   string
	apiKey  string
	client  *http.Client
}

// NewClient builds the LLM backend against an OpenAI-compatible server
// (vLLM, Ollama, or devmock in CI).
func NewClient(baseURL, model, apiKey string, timeout time.Duration) *Client {
	return &Client{baseURL: baseURL, model: model, apiKey: apiKey, client: &http.Client{Timeout: timeout}}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	Temperature    float64        `json:"temperature"`
	ResponseFormat map[string]any `json:"response_format"`
}

// responseFormat builds the response_format member: schema-guided
// json_schema when the caller supplies a JSON schema, plain json_object
// otherwise (devmock, Ollama, older servers). The schema is the REPLY schema
// built by the application (per-field {value, confidence, page_no, quote}
// wrappers, or the merged {doc_type, confidence, fields} envelope), never the
// raw extraction schema, which describes bare values and would force the
// wrong shape under guided decoding (WP-X X.4). Note: the wrappers leave
// optional members (confidence, page_no) out of "required"; vLLM accepts
// that, while OpenAI's strict mode would demand every property be required.
func responseFormat(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return map[string]any{"type": "json_object"}
	}
	return map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "extraction",
			"strict": true,
			"schema": schema,
		},
	}
}

type chatChoice struct {
	Index        int    `json:"index"`
	FinishReason string `json:"finish_reason"`
	Message      struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
}

type chatResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// Complete implements application.LLMClient.
func (c *Client) Complete(ctx context.Context, req application.ChatRequest) (string, string, int, int, error) {
	body, err := json.Marshal(chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: req.System},
			{Role: "user", Content: req.User},
		},
		Temperature:    0,
		ResponseFormat: responseFormat(req.JSONSchema),
	})
	if err != nil {
		return "", "", 0, 0, fmt.Errorf("llm: encode request: %w", err)
	}
	content, model, pt, ct, err := c.doCall(ctx, body)
	if err != nil {
		return "", "", 0, 0, err
	}
	if !isCompleteJSON(content) {
		// ONE inline retry on truncated JSON (plan §9.4), then fail retriable.
		content, model, pt, ct, err = c.doCall(ctx, body)
		if err != nil {
			return "", "", 0, 0, err
		}
		if !isCompleteJSON(content) {
			return "", "", pt, ct, &LLMError{Component: "llm", Detail: "truncated JSON after retry", Retriable: true}
		}
	}
	if pt == 0 && ct == 0 {
		// Token accounting estimate when the engine omits usage (plan §9.4).
		est := (len(req.System) + len(req.User) + len(content)) / 4
		pt, ct = est, len(content)/4
	}
	return content, modelOr(model, c.model), pt, ct, nil
}

func (c *Client) doCall(ctx context.Context, body []byte) (string, string, int, int, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: "build request", Retriable: false, Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: "llm unreachable", Retriable: true, Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: "read llm body", Retriable: true, Err: err}
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 429 {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: fmt.Sprintf("llm status %d", resp.StatusCode), Retriable: true}
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: fmt.Sprintf("llm status %d", resp.StatusCode), Retriable: false}
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: "decode llm response", Retriable: true, Err: err}
	}
	if len(out.Choices) == 0 {
		return "", "", 0, 0, &LLMError{Component: "llm", Detail: "empty choices", Retriable: true}
	}
	pt, ct := 0, 0
	if out.Usage != nil {
		pt, ct = out.Usage.PromptTokens, out.Usage.CompletionTokens
	}
	return out.Choices[0].Message.Content, out.Model, pt, ct, nil
}

// LLMError is a structured extraction failure. Component is always "llm";
// Retriable (5xx/timeout/truncated) jobs go through queue backoff.
type LLMError struct {
	Component string
	Detail    string
	Retriable bool
	Err       error
}

func (e *LLMError) Error() string {
	if e.Detail != "" {
		return "llm: " + e.Detail
	}
	if e.Err != nil {
		return "llm: " + e.Err.Error()
	}
	return "llm: error"
}

func (e *LLMError) Unwrap() error { return e.Err }

// isCompleteJSON reports whether content parses as a complete JSON value.
func isCompleteJSON(content string) bool {
	trimmed := bytes.TrimSpace([]byte(content))
	if len(trimmed) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return false
	}
	return true
}

func modelOr(got, def string) string {
	if got != "" {
		return got
	}
	return def
}
