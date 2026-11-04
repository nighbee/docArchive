// LLM client pure-helper coverage: error text/unwrap, complete-JSON
// detection, model fallback. The HTTP paths (empty choices, bad JSON,
// status mapping, truncated retry, timeout) are covered in llm_test.go.
package infrastructure

import (
	"errors"
	"testing"
)

func TestLLMErrorTextAndUnwrap(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		err  *LLMError
		want string
	}{
		{name: "detail wins", err: &LLMError{Component: "llm", Detail: "bad", Err: boom}, want: "llm: bad"},
		{name: "inner used", err: &LLMError{Component: "llm", Err: boom}, want: "llm: boom"},
		{name: "bare", err: &LLMError{Component: "llm"}, want: "llm: error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Fatalf("Error() = %q want %q", got, tt.want)
			}
		})
	}
	wrapped := &LLMError{Component: "llm", Err: boom}
	if !errors.Is(wrapped, boom) {
		t.Fatal("Unwrap must expose the inner error")
	}
	plain := errors.New("plain")
	var lerr *LLMError
	if errors.As(plain, &lerr) {
		t.Fatal("non-LLMError must not match *LLMError")
	}
}

func TestIsCompleteJSONEdges(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "object", content: `{"a":1}`, want: true},
		{name: "array", content: `[1,2]`, want: true},
		{name: "scalar", content: `"x"`, want: true},
		{name: "padded", content: "  {\"a\":1}  \n", want: true},
		{name: "empty", content: "", want: false},
		{name: "whitespace", content: "   ", want: false},
		{name: "truncated", content: `{"a":`, want: false},
		{name: "plain text", content: `hello`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCompleteJSON(tt.content); got != tt.want {
				t.Fatalf("isCompleteJSON(%q) = %v want %v", tt.content, got, tt.want)
			}
		})
	}
}

func TestModelOrEdges(t *testing.T) {
	if got := modelOr("got", "def"); got != "got" {
		t.Fatalf("modelOr = %q want got", got)
	}
	if got := modelOr("", "def"); got != "def" {
		t.Fatalf("modelOr empty = %q want def", got)
	}
	if got := modelOr("", ""); got != "" {
		t.Fatalf("modelOr both empty = %q want empty", got)
	}
}
