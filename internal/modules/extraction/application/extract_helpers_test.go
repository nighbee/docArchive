// Package application tests the extract pure helpers not covered in
// extract_test.go: checkFieldValue directly, containsOverall, validateChunk
// grounding/clamp edges, buildExtractUser hint ordering, routeDecision
// sorting/overall math and chunkText edge cases. Handle (LLM/DB) is skipped.
package application

import (
	"strings"
	"testing"

	"docarchive/internal/modules/extraction/domain"
)

// --- checkFieldValue (direct) ---

func TestCheckFieldValue(t *testing.T) {
	schema := testSchema()
	tests := []struct {
		name   string
		field  string
		value  any
		wantOK bool // true = "" (no violation)
	}{
		{name: "valid BIN passes", field: "applicant_bin", value: "123456789012", wantOK: true},
		{name: "short BIN flagged", field: "applicant_bin", value: "123", wantOK: false},
		{name: "non-string BIN flagged", field: "applicant_bin", value: 123456789012, wantOK: false},
		{name: "nil BIN flagged", field: "bin", value: nil, wantOK: false},
		{name: "BIN substring in name", field: "counterparty_bin_code", value: "nope", wantOK: false},
		{name: "BIN match case-insensitive", field: "Applicant_BIN", value: "123456789012", wantOK: true},
		{name: "valid outcome passes", field: "outcome", value: "recognized", wantOK: true},
		{name: "outcome rejected passes", field: "outcome", value: "rejected", wantOK: true},
		{name: "bad outcome flagged", field: "outcome", value: "maybe", wantOK: false},
		{name: "uppercase outcome flagged", field: "outcome", value: "RECOGNIZED", wantOK: false},
		{name: "non-string outcome flagged", field: "decision_outcome", value: 7, wantOK: false},
		{name: "valid ISO date passes", field: "contract_date", value: "2026-01-15", wantOK: true},
		{name: "dotted date flagged", field: "contract_date", value: "15.01.2026", wantOK: false},
		{name: "date substring in name", field: "filing_date", value: "tomorrow", wantOK: false},
		{name: "non-string date flagged", field: "filed_date", value: 20260115, wantOK: false},
		{name: "unrelated field always passes", field: "notes", value: "anything", wantOK: true},
		{name: "unrelated nil passes", field: "notes", value: nil, wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkFieldValue(tt.field, tt.value, schema)
			if tt.wantOK && got != "" {
				t.Fatalf("checkFieldValue(%q, %v) = %q, want no violation", tt.field, tt.value, got)
			}
			if !tt.wantOK && got != domain.StatusLowConf {
				t.Fatalf("checkFieldValue(%q, %v) = %q, want %q", tt.field, tt.value, got, domain.StatusLowConf)
			}
		})
	}
}

// --- containsOverall ---

func TestContainsOverall(t *testing.T) {
	tests := []struct {
		name    string
		reasons []string
		want    bool
	}{
		{name: "nil", reasons: nil, want: false},
		{name: "empty", reasons: []string{}, want: false},
		{name: "field-only", reasons: []string{"low_confidence:applicant"}, want: false},
		{name: "overall present", reasons: []string{"missing_field:x", "low_confidence:overall"}, want: true},
		{name: "overall alone", reasons: []string{"low_confidence:overall"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := containsOverall(tt.reasons); got != tt.want {
				t.Fatalf("containsOverall(%v) = %v, want %v", tt.reasons, got, tt.want)
			}
		})
	}
}

// --- validateChunk extras ---

func TestValidateChunkEmptyObject(t *testing.T) {
	got := validateChunk(`{}`, "some text", testSchema())
	if len(got) != 0 {
		t.Fatalf("empty object must yield empty map, got %v", got)
	}
}

func TestValidateChunkArrayYieldsEmpty(t *testing.T) {
	got := validateChunk(`[{"value":"x"}]`, "x", testSchema())
	if len(got) != 0 {
		t.Fatalf("non-object JSON must yield empty map, got %v", got)
	}
}

func TestValidateChunkGroundingNormalizesQuotes(t *testing.T) {
	full := "ТОО «Ромашка» заключила договор"
	schema := testSchema()
	got := validateChunk(
		`{"applicant":{"value":"x","confidence":0.9,"page_no":1,"quote":"тоо \"ромашка\""}}`,
		full, schema)
	f := got["applicant"]
	if f.Status != domain.StatusExtracted || f.Confidence != 0.9 {
		t.Fatalf("normalized quote must ground: %+v", f)
	}
}

func TestValidateChunkClampsConfidence(t *testing.T) {
	full := "договор № К-42"
	schema := testSchema()
	got := validateChunk(
		`{"contract_no":{"value":"К-42","confidence":5,"page_no":1,"quote":"договор № К-42"}}`,
		full, schema)
	if f := got["contract_no"]; f.Confidence != 1 {
		t.Fatalf("confidence 5 must clamp to 1, got %+v", f)
	}
	got = validateChunk(
		`{"contract_no":{"value":"К-42","confidence":-3,"page_no":1,"quote":"договор № К-42"}}`,
		full, schema)
	if f := got["contract_no"]; f.Confidence != 0 {
		t.Fatalf("confidence -3 must clamp to 0, got %+v", f)
	}
}

func TestValidateChunkNonStringBINFlagged(t *testing.T) {
	full := "БИН 123456789012 в тексте"
	schema := testSchema()
	got := validateChunk(
		`{"applicant_bin":{"value":123456789012,"confidence":0.9,"page_no":1,"quote":"БИН 123456789012"}}`,
		full, schema)
	if f := got["applicant_bin"]; f.Status != domain.StatusLowConf || f.Confidence != 0 {
		t.Fatalf("numeric BIN must be low_confidence/0: %+v", f)
	}
}

func TestValidateChunkEmptyQuoteNeverGrounds(t *testing.T) {
	got := validateChunk(
		`{"notes":{"value":"free text","confidence":0.9,"page_no":1,"quote":""}}`,
		"free text here", testSchema())
	if f := got["notes"]; f.Status != domain.StatusLowConf || f.Confidence != 0 {
		t.Fatalf("empty quote must zero confidence: %+v", f)
	}
}

// --- buildExtractUser extras ---

func TestBuildExtractUserHintSorting(t *testing.T) {
	schema := Schema{
		JSONSchema: map[string]any{"type": "object"},
		FieldHints: map[string]string{"zeta": "last", "alpha": "first", "mid": "middle"},
	}
	got := buildExtractUser("chunk", 0, 1, schema)
	ia, im, iz := strings.Index(got, "- alpha: first"), strings.Index(got, "- mid: middle"), strings.Index(got, "- zeta: last")
	if ia < 0 || im < 0 || iz < 0 {
		t.Fatalf("all hints must be present:\n%s", got)
	}
	if !(ia < im && im < iz) {
		t.Fatalf("hints must be alphabetical:\n%s", got)
	}
}

func TestBuildExtractUserFirstChunkNumber(t *testing.T) {
	got := buildExtractUser("c", 0, 3, testSchema())
	if !strings.Contains(got, "OCR text chunk 1/3") {
		t.Fatalf("first chunk must be numbered 1/3:\n%s", got)
	}
}

func TestBuildExtractUserEmbedsSchemaJSON(t *testing.T) {
	got := buildExtractUser("c", 0, 1, testSchema())
	if !strings.Contains(got, `"type":"object"`) {
		t.Fatalf("schema JSON must be embedded:\n%s", got)
	}
	if !strings.Contains(got, "Required: applicant, contract_date") {
		t.Fatalf("required list must be present:\n%s", got)
	}
}

// --- mergeChunks extras ---

func TestMergeChunksGroundedBeatsUngrounded(t *testing.T) {
	grounded := fv("grounded value", 0.4, domain.StatusExtracted)
	ungrounded := fv("invented", 0.0, domain.StatusLowConf)
	got := mergeChunks([]chunkOut{
		{fields: map[string]domain.FieldValue{"applicant": ungrounded}},
		{fields: map[string]domain.FieldValue{"applicant": grounded}},
	})
	if got["applicant"] != grounded {
		t.Fatalf("grounded candidate must win, got %+v", got["applicant"])
	}
}

func TestMergeChunksUngroundedWinsWhenAlone(t *testing.T) {
	// MergeChunk falls back to ungrounded entries when nothing grounded
	// exists (better a flagged value than a silent drop).
	only := fv("flagged", 0.0, domain.StatusLowConf)
	got := mergeChunks([]chunkOut{{fields: map[string]domain.FieldValue{"applicant": only}}})
	if got["applicant"] != only {
		t.Fatalf("lone ungrounded must survive, got %+v", got["applicant"])
	}
}

func TestMergeChunksNullNeverWins(t *testing.T) {
	nullFV := domain.FieldValue{Value: nil, Confidence: 0.9, Status: domain.StatusExtracted}
	got := mergeChunks([]chunkOut{{fields: map[string]domain.FieldValue{"applicant": nullFV}}})
	if got["applicant"].Status != domain.StatusMissing {
		t.Fatalf("null value must map to missing, got %+v", got["applicant"])
	}
}

// --- routeDecision extras ---

func TestRouteDecisionOverallMath(t *testing.T) {
	fields := map[string]domain.FieldValue{
		"applicant":     fv("a", 0.9, domain.StatusExtracted),
		"contract_date": fv("d", 0.7, domain.StatusExtracted),
	}
	overall, reasons := routeDecision(fields, testSchema(), 0.5)
	if overall != 0.8 {
		t.Fatalf("overall = %v, want 0.8", overall)
	}
	if len(reasons) != 0 {
		t.Fatalf("threshold 0.5 must auto-approve, got %v", reasons)
	}
}

func TestRouteDecisionEmptyOverallZero(t *testing.T) {
	overall, _ := routeDecision(map[string]domain.FieldValue{}, Schema{}, 0.5)
	if overall != 0.0 {
		t.Fatalf("empty fields overall = %v, want 0", overall)
	}
}

func TestRouteDecisionReasonsSorted(t *testing.T) {
	fields := map[string]domain.FieldValue{
		"zeta":  fv("z", 0.1, domain.StatusExtracted),
		"alpha": fv("a", 0.1, domain.StatusExtracted),
	}
	_, reasons := routeDecision(fields, Schema{}, 0.8)
	// Field reasons are sorted; the overall reason is appended after sorting.
	want := []string{"low_confidence:alpha", "low_confidence:zeta", "low_confidence:overall"}
	if len(reasons) != len(want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
	for i := range want {
		if reasons[i] != want[i] {
			t.Fatalf("reasons = %v, want %v", reasons, want)
		}
	}
}

// --- chunkText extras ---

func TestChunkTextEmpty(t *testing.T) {
	chunks := chunkText("")
	if len(chunks) != 1 {
		t.Fatalf("empty text must yield one chunk, got %d", len(chunks))
	}
}
