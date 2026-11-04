// Package application tests the classify pure helpers: prompt building,
// reply parsing, clamping, CSV joining and schema version helpers. The
// overlapping basics (valid JSON, basic truncation) live in extract_test.go;
// this file covers the edge cases: truncated payloads, unknown enums,
// missing confidence, clamping boundaries and schema helpers.
package application

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/extraction/domain"
)

// --- parseClassify edge cases ---

func TestParseClassifyTruncated(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "cut mid value", content: `{"doc_type":"contra`},
		{name: "cut mid key", content: `{"doc_ty`},
		{name: "empty string", content: ``},
		{name: "trailing comma", content: `{"doc_type":"contract","confidence":0.9,}`},
		{name: "array not object", content: `["contract"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := parseClassify(tt.content); ok {
				t.Fatalf("truncated content must not parse: %q", tt.content)
			}
		})
	}
}

func TestParseClassifyUnknownEnumPassesThrough(t *testing.T) {
	// parseClassify is syntax-only; the enum gate (IsValidDocType) lives in
	// Handle. A bad enum parses fine here and must be rejected by the caller.
	got, ok := parseClassify(`{"doc_type":"invoice","confidence":0.5}`)
	if !ok {
		t.Fatal("syntactically valid JSON must parse")
	}
	if got.DocType != "invoice" || got.Confidence != 0.5 {
		t.Fatalf("fields lost: %+v", got)
	}
	if domain.IsValidDocType(got.DocType) {
		t.Fatal("invoice must not be a valid doc type (caller must map it to other)")
	}
}

func TestParseClassifyMissingConfidenceDefaultsZero(t *testing.T) {
	got, ok := parseClassify(`{"doc_type":"contract"}`)
	if !ok {
		t.Fatal("missing optional confidence must still parse")
	}
	if got.DocType != "contract" || got.Confidence != 0 {
		t.Fatalf("want contract/0, got %+v", got)
	}
}

func TestParseClassifyOutOfRangeConfidenceParses(t *testing.T) {
	// Clamping is the caller's job (clamp01); parse keeps the raw value.
	got, ok := parseClassify(`{"doc_type":"contract","confidence":2.5}`)
	if !ok {
		t.Fatal("must parse")
	}
	if clamp01(got.Confidence) != 1 {
		t.Fatalf("2.5 must clamp to 1, got %v", clamp01(got.Confidence))
	}
	got, ok = parseClassify(`{"doc_type":"contract","confidence":-0.5}`)
	if !ok {
		t.Fatal("must parse")
	}
	if clamp01(got.Confidence) != 0 {
		t.Fatalf("-0.5 must clamp to 0, got %v", clamp01(got.Confidence))
	}
}

func TestParseClassifyExtraFieldsIgnored(t *testing.T) {
	got, ok := parseClassify(`{"doc_type":"other","confidence":0.1,"model":"x","_debug":true}`)
	if !ok || got.DocType != "other" || got.Confidence != 0.1 {
		t.Fatalf("extra fields must be ignored, got %+v ok=%v", got, ok)
	}
}

// --- clamp01 boundaries ---

func TestClamp01Table(t *testing.T) {
	tests := []struct {
		name string
		in   float64
		want float64
	}{
		{name: "large negative", in: -100, want: 0},
		{name: "just below zero", in: -0.001, want: 0},
		{name: "zero", in: 0, want: 0},
		{name: "mid", in: 0.37, want: 0.37},
		{name: "one", in: 1, want: 1},
		{name: "just above one", in: 1.001, want: 1},
		{name: "large positive", in: 99, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clamp01(tt.in); got != tt.want {
				t.Fatalf("clamp01(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// --- joinCSV ---

func TestJoinCSVTable(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want string
	}{
		{name: "nil", in: nil, want: ""},
		{name: "empty", in: []string{}, want: ""},
		{name: "single", in: []string{"contract"}, want: "contract"},
		{name: "two", in: []string{"a", "b"}, want: "a, b"},
		{name: "three", in: []string{"contract", "application", "other"}, want: "contract, application, other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := joinCSV(tt.in); got != tt.want {
				t.Fatalf("joinCSV(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// --- buildClassifyUser ---

func TestBuildClassifyUserShapes(t *testing.T) {
	t.Run("no doc types omits hints", func(t *testing.T) {
		got := buildClassifyUser("текст", Schema{})
		if strings.Contains(got, "Known types") {
			t.Fatalf("hints must be omitted without doc types:\n%s", got)
		}
		if !strings.Contains(got, "текст") || !strings.Contains(got, `"""`) {
			t.Fatalf("data + delimiters must be present:\n%s", got)
		}
	})
	t.Run("with doc types lists hints", func(t *testing.T) {
		got := buildClassifyUser("текст", testSchema())
		if !strings.Contains(got, "Known types in the active schema: contract, other") {
			t.Fatalf("hints missing:\n%s", got)
		}
	})
	t.Run("exact boundary not truncated", func(t *testing.T) {
		text := strings.Repeat("x", classifyChars) // exactly classifyChars bytes
		if got := buildClassifyUser(text, Schema{}); !strings.Contains(got, text) {
			t.Fatal("boundary text must survive intact")
		}
	})
	t.Run("over boundary truncates", func(t *testing.T) {
		full := strings.Repeat("x", classifyChars) + "TAIL"
		got := buildClassifyUser(full, Schema{})
		if strings.Contains(got, "TAIL") {
			t.Fatal("over-long text must truncate the tail")
		}
		if !strings.Contains(got, strings.Repeat("x", classifyChars)) {
			t.Fatal("truncated head must be preserved")
		}
	})
	t.Run("empty text keeps delimiters", func(t *testing.T) {
		got := buildClassifyUser("", Schema{})
		if strings.Count(got, `"""`) < 2 {
			t.Fatalf("empty text must keep both delimiters:\n%s", got)
		}
	})
}

// --- schemaIDPtr / schemaVersion / itoa ---

func TestSchemaIDPtr(t *testing.T) {
	if got := schemaIDPtr(Schema{}); got != nil {
		t.Fatalf("zero schema must yield nil, got %v", got)
	}
	id := uuid.New()
	got := schemaIDPtr(Schema{ID: id})
	if got == nil || *got != id {
		t.Fatalf("want pointer to %v, got %v", id, got)
	}
	// Must be a copy: mutating the result must not alias anything.
	*got = uuid.Nil
	if id == uuid.Nil {
		t.Fatal("input must not be aliased")
	}
}

func TestSchemaVersion(t *testing.T) {
	tests := []struct {
		name    string
		version int
		want    string
	}{
		{name: "zero", version: 0, want: "v0"},
		{name: "one", version: 1, want: "v1"},
		{name: "two digits", version: 12, want: "v12"},
		{name: "three digits", version: 100, want: "v100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := schemaVersion(Schema{Version: tt.version}); got != tt.want {
				t.Fatalf("schemaVersion(%d) = %q, want %q", tt.version, got, tt.want)
			}
		})
	}
}

func TestItoaClassify(t *testing.T) {
	tests := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{7, "7"},
		{42, "42"},
		{1000, "1000"},
	}
	for _, tt := range tests {
		if got := itoa(tt.in); got != tt.want {
			t.Fatalf("itoa(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
