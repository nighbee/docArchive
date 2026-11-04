package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCompleteness(t *testing.T) {
	bin := "123456789012"
	date := "2024-03-01"
	full := Case{
		Applicant:    &Organization{Name: "ACME"},
		Counterparty: &Organization{Name: "Beta", BIN: &bin},
		Contract:     Contract{Number: "1", Date: &date},
		Outcome:      "recognized",
	}
	tests := []struct {
		name  string
		c     Case
		manual map[string]any
		want  float64
	}{
		{name: "full default fields", c: full, want: 1},
		{name: "empty case", c: Case{}, want: 0},
		{name: "half filled", c: Case{Applicant: &Organization{Name: "A"}, Outcome: "rejected"}, want: 0.5},
		{name: "manual fills missing", c: Case{Applicant: &Organization{Name: "A"}},
			manual: map[string]any{"counterparty": "B", "contract_date": "2024-01-01", "outcome": "recognized"}, want: 1},
		{name: "manual empty string does not fill", c: Case{},
			manual: map[string]any{"applicant": "  "}, want: 0},
		{name: "custom required list", c: Case{Outcome: "recognized",
			RequiredFields: []string{"outcome", "circumstance"}}, want: 0.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Completeness(tt.manual); got != tt.want {
				t.Fatalf("Completeness() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCompletenessOf(t *testing.T) {
	tests := []struct {
		name         string
		filled, total int
		want         float64
	}{
		{name: "empty total is complete", filled: 0, total: 0, want: 1},
		{name: "half", filled: 2, total: 4, want: 0.5},
		{name: "clamped", filled: 9, total: 4, want: 1},
		{name: "negative", filled: -1, total: 4, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CompletenessOf(tt.filled, tt.total); got != tt.want {
				t.Fatalf("CompletenessOf(%d,%d) = %v, want %v", tt.filled, tt.total, got, tt.want)
			}
		})
	}
}

func TestGuardCell(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		want  string
	}{
		{name: "formula escaped", in: "=SUM(A1:A2)", want: "'=SUM(A1:A2)"},
		{name: "plus escaped", in: "+cmd", want: "'+cmd"},
		{name: "minus escaped", in: "-1+1", want: "'-1+1"},
		{name: "at escaped", in: "@mention", want: "'@mention"},
		{name: "plain passthrough", in: "ACME Corp", want: "ACME Corp"},
		{name: "empty passthrough", in: "", want: ""},
		{name: "cyrillic passthrough", in: "ТОО Ромашка", want: "ТОО Ромашка"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GuardCell(tt.in); got != tt.want {
				t.Fatalf("GuardCell(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSearchPhrase(t *testing.T) {
	tests := []struct {
		name      string
		q         string
		isPhrase  bool
		body      string
	}{
		{name: "plain query", q: "ромашка договор", isPhrase: false, body: "ромашка договор"},
		{name: "quoted phrase", q: `"форс мажор"`, isPhrase: true, body: "форс мажор"},
		{name: "unbalanced quote is plain", q: `"форс`, isPhrase: false, body: `"форс`},
		{name: "single word quoted", q: `"ромашка"`, isPhrase: true, body: "ромашка"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPhrase(tt.q); got != tt.isPhrase {
				t.Fatalf("IsPhrase(%q) = %v, want %v", tt.q, got, tt.isPhrase)
			}
			if got := PhraseBody(tt.q); got != tt.body {
				t.Fatalf("PhraseBody(%q) = %q, want %q", tt.q, got, tt.body)
			}
		})
	}
}

func TestCaseETag(t *testing.T) {
	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	a := Case{UpdatedAt: at, Version: 3}
	b := Case{UpdatedAt: at, Version: 4}
	if a.ETag() == b.ETag() {
		t.Fatalf("ETag must differ across versions: %q", a.ETag())
	}
	if a.ETag() == "" || a.ETag()[0] != '"' {
		t.Fatalf("ETag must be quoted: %q", a.ETag())
	}
	_ = uuid.New
}

// --- TDD edge cases: patch validation, search, link matching (TC-SRCH, TC-EXT, TC-EDGE) ---

func TestValidatePatchValueEdges(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		value   any
		wantErr bool
	}{
		{name: "empty outcome clears (registry allows unset)", field: "outcome", value: "", wantErr: false},
		{name: "whitespace BIN rejected", field: "applicant_bin", value: "   ", wantErr: true},
		{name: "BIN with dashes rejected", field: "bin", value: "1234-56789012", wantErr: true},
		{name: "non-string BIN rejected", field: "bin", value: 123456789012, wantErr: true},
		{name: "leap-day date ok", field: "contract_date", value: "2024-02-29", wantErr: false},
		{name: "non-leap Feb29 rejected", field: "contract_date", value: "2023-02-29", wantErr: true},
		{name: "datetime rejected (date only)", field: "filed_at", value: "2024-01-01T00:00:00Z", wantErr: true},
		{name: "unknown field passes through", field: "custom_note", value: "anything", wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidatePatchValue(tt.field, tt.value); (err != nil) != tt.wantErr {
				t.Fatalf("ValidatePatchValue(%q, %v) err = %v, wantErr %v", tt.field, tt.value, err, tt.wantErr)
			}
		})
	}
}

func TestSearchPhraseEdges(t *testing.T) {
	tests := []struct {
		name     string
		q        string
		isPhrase bool
		body     string
	}{
		{name: "empty query not phrase", q: "", isPhrase: false, body: ""},
		{name: "spaces only not phrase", q: "   ", isPhrase: false, body: ""},
		{name: "empty quotes not phrase", q: `""`, isPhrase: false, body: `""`},
		{name: "inner quotes kept in body", q: `"a "b" c"`, isPhrase: true, body: `a "b" c`},
		{name: "trailing quote is plain", q: `форс"`, isPhrase: false, body: `форс"`},
		{name: "kazakh phrase", q: `"карантиндік шектеулер"`, isPhrase: true, body: "карантиндік шектеулер"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPhrase(tt.q); got != tt.isPhrase {
				t.Fatalf("IsPhrase(%q) = %v, want %v", tt.q, got, tt.isPhrase)
			}
			if got := PhraseBody(tt.q); got != tt.body {
				t.Fatalf("PhraseBody(%q) = %q, want %q", tt.q, got, tt.body)
			}
		})
	}
}
