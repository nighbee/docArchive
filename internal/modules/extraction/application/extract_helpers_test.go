// Package application tests the extract pure helpers not covered in
// extract_test.go: validateValue directly, containsOverall, validateChunk
// grounding/clamp edges, buildExtractUser hint ordering, routeDecision
// sorting/overall math and chunkText edge cases. Handle (LLM/DB) is skipped.
package application

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"docarchive/internal/modules/extraction/domain"
)

// --- validateValue (direct; replaces the old checkFieldValue) ---

// testClock pins "now" for date plausibility checks.
func testClock() time.Time { return time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC) }

// validBIN / validBIN2 pass the RK control-digit check (domain.BINChecksumOK);
// 123456789012 used by older fixtures does not.
const (
	validBIN  = "123456789013"
	validBIN2 = "987654321010"
)

func TestValidateValue(t *testing.T) {
	tests := []struct {
		name      string
		field     string
		value     any
		wantCanon any
		wantCodes []string
	}{
		{name: "valid BIN passes", field: "applicant_bin", value: validBIN, wantCanon: validBIN},
		{name: "BIN with spaces normalised", field: "applicant_bin", value: "1234 5678 9013", wantCanon: validBIN},
		{name: "checksum-failing BIN flagged", field: "applicant_bin", value: "123456789012", wantCanon: "123456789012", wantCodes: []string{"invalid_bin"}},
		{name: "short BIN flagged", field: "applicant_bin", value: "123", wantCanon: "123", wantCodes: []string{"invalid_bin"}},
		{name: "numeric BIN canonicalised", field: "applicant_bin", value: float64(123456789013), wantCanon: validBIN},
		{name: "BIN match case-insensitive", field: "Applicant_BIN", value: validBIN, wantCanon: validBIN},
		{name: "nested BIN validated", field: "applicant", value: map[string]any{"name": "ТОО", "bin": "123456789012"},
			wantCanon: map[string]any{"name": "ТОО", "bin": "123456789012"}, wantCodes: []string{"invalid_bin"}},
		{name: "nested BIN canonical", field: "applicant", value: map[string]any{"name": "ТОО", "bin": "1234-5678-9013"},
			wantCanon: map[string]any{"name": "ТОО", "bin": validBIN}},
		{name: "nested null BIN is absent", field: "counterparty", value: map[string]any{"name": "АО", "bin": nil},
			wantCanon: map[string]any{"name": "АО", "bin": nil}},
		{name: "valid outcome passes", field: "outcome", value: "recognized", wantCanon: "recognized"},
		{name: "uppercase outcome canonical", field: "outcome", value: "RECOGNIZED", wantCanon: "recognized"},
		{name: "russian outcome canonical", field: "outcome", value: "отказано", wantCanon: "rejected"},
		{name: "bad outcome flagged", field: "outcome", value: "maybe", wantCanon: "maybe", wantCodes: []string{"invalid_outcome"}},
		{name: "valid ISO date passes", field: "contract_date", value: "2026-01-15", wantCanon: "2026-01-15"},
		{name: "dotted date canonical ISO", field: "contract_date", value: "15.01.2026", wantCanon: "2026-01-15"},
		{name: "future date out of range", field: "contract_date", value: "2030-01-01", wantCanon: "2030-01-01", wantCodes: []string{"date_out_of_range"}},
		{name: "garbage date flagged", field: "filing_date", value: "tomorrow", wantCanon: "tomorrow", wantCodes: []string{"invalid_date"}},
		{name: "case number canonical", field: "case_number", value: "1245/21", wantCanon: "1245/21"},
		{name: "case number malformed", field: "case_number", value: "дело 12", wantCanon: "дело 12", wantCodes: []string{"invalid_case_number"}},
		{name: "unrelated field passes", field: "notes", value: "anything", wantCanon: "anything"},
		{name: "unrelated object passes", field: "meta", value: map[string]any{"x": "y"}, wantCanon: map[string]any{"x": "y"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			canon, codes := validateValue(testClock, tt.field, tt.value)
			if !reflect.DeepEqual(canon, tt.wantCanon) {
				t.Fatalf("canonical = %#v, want %#v", canon, tt.wantCanon)
			}
			if len(codes) != len(tt.wantCodes) || (len(codes) > 0 && !reflect.DeepEqual(codes, tt.wantCodes)) {
				t.Fatalf("codes = %v, want %v", codes, tt.wantCodes)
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

func TestValidateChunkNumericBINCanonicalised(t *testing.T) {
	// A JSON number BIN is canonicalised to the 12-digit string (WP-X); a
	// checksum-failing one is still flagged.
	full := "БИН 123456789013 в тексте"
	schema := testSchema()
	got := validateChunk(
		`{"applicant_bin":{"value":123456789013,"confidence":0.9,"page_no":1,"quote":"БИН 123456789013"}}`,
		full, schema)
	if f := got["applicant_bin"]; f.Status != domain.StatusExtracted || f.Confidence != 0.9 || f.Value != validBIN {
		t.Fatalf("numeric valid BIN must canonicalise: %+v", f)
	}
	full = "БИН 123456789012 в тексте"
	got = validateChunk(
		`{"applicant_bin":{"value":123456789012,"confidence":0.9,"page_no":1,"quote":"БИН 123456789012"}}`,
		full, schema)
	if f := got["applicant_bin"]; f.Status != domain.StatusLowConf || f.Confidence != 0 {
		t.Fatalf("checksum-failing BIN must be low_confidence/0: %+v", f)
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
