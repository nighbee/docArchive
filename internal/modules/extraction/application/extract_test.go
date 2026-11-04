// Package application tests the extraction pure helpers: chunking, prompt
// building, per-chunk validation, merge and threshold routing. Handlers that
// need LLM/DB are covered by component tests with devmock; only the pure
// functions are exercised here.
package application

import (
	"strings"
	"testing"

	"docarchive/internal/modules/extraction/domain"
)

func testSchema() Schema {
	return Schema{
		RequiredFields:      []string{"applicant", "contract_date"},
		ConfidenceThreshold: 0.8,
		JSONSchema:          map[string]any{"type": "object"},
		FieldHints:          map[string]string{"applicant": "party name"},
		DocTypes:            []string{"contract", "other"},
	}
}

func fv(value any, conf float64, status string) domain.FieldValue {
	return domain.FieldValue{Value: value, Confidence: conf, Status: status}
}

// --- chunkText ---

func TestChunkText(t *testing.T) {
	tests := []struct {
		name       string
		length     int
		wantChunks int
	}{
		{name: "short stays one chunk", length: 100, wantChunks: 1},
		{name: "exact boundary one chunk", length: chunkSize, wantChunks: 1},
		{name: "just over splits", length: chunkSize + 1, wantChunks: 2},
		{name: "two full chunks and tail", length: 2*chunkSize + 100, wantChunks: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := chunkText(strings.Repeat("x", tt.length))
			if len(chunks) != tt.wantChunks {
				t.Fatalf("chunks = %d, want %d", len(chunks), tt.wantChunks)
			}
			joined := strings.Join(chunks, "")
			// Overlap duplication: every chunk after the first repeats
			// chunkOverlap bytes, so joined length is deterministic.
			want := tt.length + (len(chunks)-1)*chunkOverlap
			if len(joined) != want {
				t.Fatalf("joined length = %d, want %d (overlap duplicated)", len(joined), want)
			}
		})
	}
}

func TestChunkTextOverlapContinuity(t *testing.T) {
	// Distinct bytes per position; the tail of chunk[i] must equal the head
	// of chunk[i+1] (sliding 8k window with 500 overlap).
	var sb strings.Builder
	for i := 0; i < chunkSize+1000; i++ {
		sb.WriteByte(byte(i % 251)) // avoid NUL for readability; any bytes work
	}
	text := sb.String()
	chunks := chunkText(text)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}
	if len(chunks[0]) != chunkSize {
		t.Fatalf("first chunk = %d, want %d", len(chunks[0]), chunkSize)
	}
	tail := chunks[0][len(chunks[0])-chunkOverlap:]
	if !strings.HasPrefix(chunks[1], tail) {
		t.Fatal("second chunk must start with the first chunk's overlapped tail")
	}
	// The concatenation minus the known overlap prefix reconstructs the text.
	if chunks[0]+strings.TrimPrefix(chunks[1], tail) != text {
		t.Fatal("chunks must cover the full text exactly once")
	}
}

// --- buildExtractUser / buildClassifyUser ---

func TestBuildExtractUser(t *testing.T) {
	schema := testSchema()
	got := buildExtractUser("договор цессии", 2, 3, schema)
	for _, want := range []string{
		"OCR text chunk 3/3", "договор цессии",
		"Required: applicant, contract_date",
		"- applicant: party name",
		"\"\"\"",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt missing %q:\n%s", want, got)
		}
	}
}

func TestBuildExtractUserNoHints(t *testing.T) {
	schema := Schema{JSONSchema: map[string]any{}}
	got := buildExtractUser("x", 1, 1, schema)
	if strings.Contains(got, "Field hints:") || strings.Contains(got, "Required:") {
		t.Fatalf("prompt must omit empty hints/required sections:\n%s", got)
	}
}

func TestBuildClassifyUserTruncates(t *testing.T) {
	schema := testSchema()
	long := strings.Repeat("договор ", 2000)
	got := buildClassifyUser(long, schema)
	if len(got) > classifyChars+1500 {
		t.Fatalf("prompt = %d bytes, want truncation near %d", len(got), classifyChars)
	}
	if !strings.Contains(got, "Known types in the active schema: contract, other") {
		t.Fatalf("prompt must list schema doc types:\n%.200s", got)
	}
	short := buildClassifyUser("кратко", Schema{})
	if !strings.Contains(short, "кратко") || strings.Contains(short, "Known types") {
		t.Fatalf("short prompt wrong:\n%s", short)
	}
}

// --- parseClassify / clamp01 / joinCSV ---

func TestParseClassify(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    classifyOutput
		wantOK  bool
	}{
		{name: "valid", content: `{"doc_type":"contract","confidence":0.9}`, want: classifyOutput{DocType: "contract", Confidence: 0.9}, wantOK: true},
		{name: "malformed json", content: `{"doc_type":`, wantOK: false},
		{name: "missing doc_type", content: `{"confidence":0.5}`, wantOK: false},
		{name: "empty doc_type", content: `{"doc_type":"","confidence":0.5}`, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseClassify(tt.content)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestClamp01AndJoinCSV(t *testing.T) {
	if clamp01(-2) != 0 || clamp01(2) != 1 || clamp01(0.5) != 0.5 {
		t.Fatal("clamp01 must pin to [0,1]")
	}
	if joinCSV(nil) != "" || joinCSV([]string{"a", "b"}) != "a, b" {
		t.Fatalf("joinCSV wrong: %q / %q", joinCSV(nil), joinCSV([]string{"a", "b"}))
	}
}

// --- validateChunk ---

func TestValidateChunk(t *testing.T) {
	full := "ТОО Ромашка заключила договор № К-42 от 2026-01-15"
	schema := testSchema()
	tests := []struct {
		name    string
		content string
		check   func(t *testing.T, got map[string]domain.FieldValue)
	}{
		{
			name:    "malformed json yields empty",
			content: `{oops`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				if len(got) != 0 {
					t.Fatalf("want empty, got %v", got)
				}
			},
		},
		{
			name:    "grounded value keeps confidence",
			content: `{"applicant":{"value":"ТОО Ромашка","confidence":0.9,"page_no":1,"quote":"ТОО Ромашка"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				f := got["applicant"]
				if f.Value != "ТОО Ромашка" || f.Confidence != 0.9 || f.Status != domain.StatusExtracted {
					t.Fatalf("bad field: %+v", f)
				}
				if f.Source == nil || f.Source.PageNo != 1 {
					t.Fatalf("source lost: %+v", f.Source)
				}
			},
		},
		{
			name:    "ungrounded quote zeroes confidence",
			content: `{"applicant":{"value":"ТОО Ромашка","confidence":0.9,"page_no":1,"quote":"invented quote"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				f := got["applicant"]
				if f.Confidence != 0 || f.Status != domain.StatusLowConf {
					t.Fatalf("ungrounded must be low_confidence/0: %+v", f)
				}
			},
		},
		{
			name:    "bad BIN flagged",
			content: `{"applicant_bin":{"value":"123","confidence":0.9,"page_no":1,"quote":"договор № К-42"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				if f := got["applicant_bin"]; f.Status != domain.StatusLowConf || f.Confidence != 0 {
					t.Fatalf("bad BIN must be low_confidence/0: %+v", f)
				}
			},
		},
		{
			name:    "bad date flagged",
			content: `{"contract_date":{"value":"32.13.2026","confidence":0.9,"page_no":1,"quote":"от 2026-01-15"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				if f := got["contract_date"]; f.Status != domain.StatusLowConf {
					t.Fatalf("bad date must be low_confidence: %+v", f)
				}
			},
		},
		{
			name:    "bad outcome flagged",
			content: `{"outcome":{"value":"maybe","confidence":0.9,"page_no":1,"quote":"договор № К-42"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				if f := got["outcome"]; f.Status != domain.StatusLowConf {
					t.Fatalf("bad outcome must be low_confidence: %+v", f)
				}
			},
		},
		{
			name:    "good outcome passes",
			content: `{"outcome":{"value":"recognized","confidence":0.7,"page_no":1,"quote":"договор № К-42"}}`,
			check: func(t *testing.T, got map[string]domain.FieldValue) {
				t.Helper()
				if f := got["outcome"]; f.Status != domain.StatusExtracted || f.Confidence != 0.7 {
					t.Fatalf("good outcome must pass: %+v", f)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, validateChunk(tt.content, full, schema))
		})
	}
}

// --- mergeChunks ---

func TestMergeChunksPicksMaxConfidence(t *testing.T) {
	lo := fv("ТОО", 0.4, domain.StatusExtracted)
	hi := fv("ТОО Ромашка", 0.9, domain.StatusExtracted)
	got := mergeChunks([]chunkOut{{fields: map[string]domain.FieldValue{"applicant": lo}}, {fields: map[string]domain.FieldValue{"applicant": hi}}})
	if got["applicant"] != hi {
		t.Fatalf("want max-confidence winner, got %+v", got["applicant"])
	}
}

func TestMergeChunksMissingStaysMissing(t *testing.T) {
	got := mergeChunks([]chunkOut{{fields: map[string]domain.FieldValue{}}})
	if _, ok := got["applicant"]; ok {
		t.Fatalf("absent field must stay absent, got %v", got)
	}
}

// --- routeDecision ---

func TestRouteDecision(t *testing.T) {
	schema := testSchema()
	tests := []struct {
		name       string
		fields     map[string]domain.FieldValue
		threshold  float64
		wantAuto   bool // no reasons
		wantReason []string
	}{
		{
			name: "all confident approves",
			fields: map[string]domain.FieldValue{
				"applicant":     fv("ТОО", 0.95, domain.StatusExtracted),
				"contract_date": fv("2026-01-15", 0.9, domain.StatusExtracted),
			},
			threshold: 0.8, wantAuto: true,
		},
		{
			name: "low field review",
			fields: map[string]domain.FieldValue{
				"applicant":     fv("ТОО", 0.3, domain.StatusExtracted),
				"contract_date": fv("2026-01-15", 0.9, domain.StatusExtracted),
			},
			threshold: 0.8, wantReason: []string{"low_confidence:applicant", "low_confidence:overall"},
		},
		{
			name: "low_conf status review",
			fields: map[string]domain.FieldValue{
				"applicant":     fv("ТОО", 0.95, domain.StatusLowConf),
				"contract_date": fv("2026-01-15", 0.95, domain.StatusExtracted),
			},
			threshold: 0.8, wantReason: []string{"low_confidence:applicant"},
		},
		{
			name: "missing required review",
			fields: map[string]domain.FieldValue{
				"contract_date": fv("2026-01-15", 0.95, domain.StatusExtracted),
			},
			threshold: 0.8, wantReason: []string{"missing_field:applicant"},
		},
		{
			name:       "empty fields low overall",
			fields:     map[string]domain.FieldValue{},
			threshold:  0.8,
			wantReason: []string{"low_confidence:overall", "missing_field:applicant", "missing_field:contract_date"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			overall, reasons := routeDecision(tt.fields, schema, tt.threshold)
			if tt.wantAuto && len(reasons) != 0 {
				t.Fatalf("want auto-approve, got %v", reasons)
			}
			for _, want := range tt.wantReason {
				found := false
				for _, r := range reasons {
					if r == want {
						found = true
					}
				}
				if !found {
					t.Fatalf("reasons %v missing %q", reasons, want)
				}
			}
			if tt.wantAuto && overall < tt.threshold {
				t.Fatalf("overall = %v, want >= %v", overall, tt.threshold)
			}
		})
	}
}

// --- mapExtractStatus / schemaVersion / schemaIDPtr ---

func TestMapExtractStatus(t *testing.T) {
	if mapExtractStatus("approved", true) != "auto_approved" {
		t.Fatal("approved+auto must map to auto_approved")
	}
	if mapExtractStatus("approved", false) != "approved" {
		t.Fatal("approved without auto stays approved")
	}
	if mapExtractStatus("pending_review", false) != "pending_review" {
		t.Fatal("pending_review must pass through")
	}
}
