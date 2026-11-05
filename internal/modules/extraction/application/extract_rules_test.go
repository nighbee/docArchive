// Package application tests the WP-X rules: domain validators wired into
// chunk validation and routing reasons, calibrated routing (with a
// no-calibration regression), the registry cross-check and the
// guided-decoding reply schemas.
package application

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/extraction/domain"
)

// --- problemCode ---

func TestProblemCodeCoversDomainMessages(t *testing.T) {
	now := testClock()
	cases := []struct {
		name  string
		field string
		value any
		want  string
	}{
		{"non-digit BIN", "bin", "12345678901X", "invalid_bin"},
		{"short BIN", "bin", "123", "invalid_bin"},
		{"checksum BIN", "bin", "123456789012", "invalid_bin"},
		{"bad date", "contract_date", "not a date", "invalid_date"},
		{"future date", "filed_at", "2031-01-01", "date_out_of_range"},
		{"old date", "filed_at", "2001-01-01", "date_out_of_range"},
		{"case number format", "case_number", "abc", "invalid_case_number"},
		{"case number year", "case_number", "12/15", "case_number_out_of_range"},
		{"outcome", "outcome", "maybe", "invalid_outcome"},
		{"circumstance", "circumstance", "solar flare", "invalid_circumstance"},
		{"period not object", "circumstance_period", "2021", "invalid_period"},
		{"period order", "circumstance_period", map[string]any{"from": "2021-05-01", "to": "2021-01-01"}, "period_order"},
		{"empty", "outcome", "  ", "empty_value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, problems := domain.ValidateFieldAt(func() time.Time { return now }, c.field, c.value)
			if len(problems) == 0 {
				t.Fatalf("fixture must produce a domain problem")
			}
			if got := problemCode(problems[len(problems)-1]); got != c.want {
				t.Fatalf("problemCode(%q) = %q, want %q", problems[len(problems)-1], got, c.want)
			}
			if !validationCodes[problemCode(problems[0])] {
				t.Fatalf("code %q missing from validationCodes", problemCode(problems[0]))
			}
		})
	}
	if problemCode("something new") != "invalid_value" {
		t.Fatal("unknown messages must map to invalid_value")
	}
}

// --- X.1: validation in validateChunkDoc + routing reasons ---

func rulesSchema() Schema {
	return Schema{
		ID:                  uuid.New(),
		RequiredFields:      []string{"case_number", "applicant"},
		ConfidenceThreshold: 0.8,
		JSONSchema:          map[string]any{"type": "object"},
	}
}

func TestValidateChunkDocCanonicalisesAndFlags(t *testing.T) {
	full := "Обращение № 1245/21 от 15.01.2026 г.\nТОО «Пример», БИН 1234 5678 9012\nРешение: отказано"
	doc := docText{full: full}
	reply := `{
	  "case_number":{"value":"1245/21","confidence":0.9,"page_no":1,"quote":"Обращение № 1245/21"},
	  "contract_date":{"value":"15.01.2026","confidence":0.9,"page_no":1,"quote":"от 15.01.2026 г."},
	  "applicant":{"value":{"name":"ТОО «Пример»","bin":"1234 5678 9012"},"confidence":0.95,"page_no":1,"quote":"ТОО «Пример», БИН 1234 5678 9012"},
	  "outcome":{"value":"отказано","confidence":0.9,"page_no":1,"quote":"Решение: отказано"},
	  "notes":{"value":"free","confidence":0.9,"page_no":1,"quote":"Решение: отказано"}
	}`
	got := validateChunkDocAt(testClock, reply, doc, rulesSchema(), domain.DefaultGroundingMinRatio)

	if f := got["contract_date"]; f.Value != "2026-01-15" || f.Confidence != 0.9 || f.Status != domain.StatusExtracted {
		t.Fatalf("date must be canonical ISO and keep confidence: %+v", f)
	}
	if f := got["outcome"]; f.Value != "rejected" || f.Status != domain.StatusExtracted {
		t.Fatalf("outcome must be canonical: %+v", f)
	}
	app := got["applicant"]
	if app.Confidence != 0 || app.Status != domain.StatusLowConf {
		t.Fatalf("checksum-failing nested BIN must zero confidence: %+v", app)
	}
	if m := app.Value.(map[string]any); m["bin"] != "123456789012" {
		t.Fatalf("nested BIN must be digit-normalised even when invalid: %v", m)
	}
	if f := got["notes"]; f.Value != "free" || f.Status != domain.StatusExtracted {
		t.Fatalf("unknown field must pass through: %+v", f)
	}
}

func TestBuildRowPreciseValidationReasons(t *testing.T) {
	svc := NewExtractService(nil, nil, nil, nil, 0.8, WithClock(testClock))
	fields := map[string]domain.FieldValue{
		"case_number":   fv("1245/21", 0.95, domain.StatusExtracted),
		"applicant":     fv(map[string]any{"name": "ТОО", "bin": "123456789012"}, 0, domain.StatusLowConf),
		"contract_date": fv("2030-02-01", 0, domain.StatusLowConf),
	}
	row, reasons, err := svc.buildRow(context.Background(), uuid.New(), rulesSchema(), []chunkOut{{fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"date_out_of_range:contract_date", "invalid_bin:applicant", "low_confidence:overall"}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("reasons = %v, want %v (precise reasons supersede low_confidence:<field>)", reasons, want)
	}
	if row.AutoApproved || row.Status != "pending_review" {
		t.Fatalf("invalid fields must route to review: %+v", row)
	}
}

func TestBuildRowCrossFieldRules(t *testing.T) {
	svc := NewExtractService(nil, nil, nil, nil, 0.5, WithClock(testClock))
	fields := map[string]domain.FieldValue{
		"case_number":   fv("1245/21", 0.95, domain.StatusExtracted),
		"applicant":     fv(map[string]any{"name": "А", "bin": validBIN}, 0.95, domain.StatusExtracted),
		"counterparty":  fv(map[string]any{"name": "Б", "bin": validBIN}, 0.95, domain.StatusExtracted),
		"contract_date": fv("2021-06-01", 0.95, domain.StatusExtracted),
		"filed_at":      fv("2021-03-01", 0.95, domain.StatusExtracted),
		"period_from":   fv("2021-05-01", 0.95, domain.StatusExtracted),
		"period_to":     fv("2021-04-01", 0.95, domain.StatusExtracted),
	}
	_, reasons, err := svc.buildRow(context.Background(), uuid.New(), rulesSchema(), []chunkOut{{fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"date_order:contract_date,filed_at", "period_order:period_from,period_to", "same_bin:applicant,counterparty"}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
}

func TestHandleInvalidBINReachesReviewTask(t *testing.T) {
	schema := rulesSchema()
	schema.ConfidenceThreshold = 0.4 // overall 0.475 passes; only the BIN routes
	reader := fakeReader{text: "Обращение № 1245/21\nТОО «Пример», БИН 123456789012", schema: schema}
	llm := &fakeLLM{reply: func(ChatRequest) (string, error) {
		return `{"case_number":{"value":"1245/21","confidence":0.95,"page_no":1,"quote":"Обращение № 1245/21"},` +
			`"applicant":{"value":{"name":"ТОО «Пример»","bin":"123456789012"},"confidence":0.95,"page_no":1,"quote":"ТОО «Пример», БИН 123456789012"}}`, nil
	}}
	store := &fakeStore{}
	svc := NewExtractService(reader, llm, store, nil, 0.4, WithClock(testClock))
	c, err := svc.Handle(context.Background(), jobFor(uuid.New()))
	if err != nil {
		t.Fatal(err)
	}
	runCommit(t, c)
	if len(store.tasks) != 1 || store.tasks[0].Reason != "invalid_bin:applicant" {
		t.Fatalf("review task = %+v, want reason invalid_bin:applicant", store.tasks)
	}
}

// --- X.2: calibration + no-calibration regression ---

// regressionFixtures are routing inputs whose outputs must not change when
// no calibration is configured.
func regressionFixtures() []map[string]domain.FieldValue {
	return []map[string]domain.FieldValue{
		{},
		{"applicant": fv("ТОО", 0.95, domain.StatusExtracted), "contract_date": fv("2026-01-15", 0.9, domain.StatusExtracted)},
		{"applicant": fv("ТОО", 0.3, domain.StatusExtracted), "contract_date": fv("2026-01-15", 0.9, domain.StatusExtracted)},
		{"applicant": fv("ТОО", 0.95, domain.StatusLowConf), "contract_date": fv("2026-01-15", 0.95, domain.StatusExtracted)},
		{"contract_date": fv("2026-01-15", 0.95, domain.StatusExtracted)},
		{"zeta": fv("z", 0.1, domain.StatusExtracted), "alpha": fv("a", 0.1, domain.StatusExtracted)},
		{"applicant": fv("a", 0.8, domain.StatusExtracted), "contract_date": fv("2026-01-15", 0.79999, domain.StatusExtracted)},
	}
}

func TestRouteWithNilCalibrationIsRouteDecision(t *testing.T) {
	for i, fields := range regressionFixtures() {
		for _, thr := range []float64{0, 0.5, 0.8, 0.85, 1} {
			o1, r1 := routeDecision(fields, testSchema(), thr)
			o2, r2 := routeWith(fields, testSchema(), thr, nil)
			if o1 != o2 || !reflect.DeepEqual(r1, r2) {
				t.Fatalf("fixture %d thr %v: routeWith(nil) = %v %v, routeDecision = %v %v", i, thr, o2, r2, o1, r1)
			}
		}
	}
}

// TestBuildRowNoCalibrationRegression pins buildRow's routing output for
// inputs without validation problems: with no calibration and no registry it
// is exactly today's routeDecision (values, confidences, overall, reasons).
func TestBuildRowNoCalibrationRegression(t *testing.T) {
	svc := NewExtractService(nil, nil, nil, nil, 0.8, WithClock(testClock))
	golden := [][]string{
		{"low_confidence:overall", "missing_field:applicant", "missing_field:contract_date"},
		{},
		{"low_confidence:applicant", "low_confidence:overall"},
		{"low_confidence:applicant"},
		{"missing_field:applicant"},
		{"low_confidence:alpha", "low_confidence:zeta", "low_confidence:overall", "missing_field:applicant", "missing_field:contract_date"},
		{"low_confidence:contract_date", "low_confidence:overall"},
	}
	for i, fields := range regressionFixtures() {
		wantOverall, wantReasons := routeDecision(fields, testSchema(), 0.8)
		row, reasons, err := svc.buildRow(context.Background(), uuid.New(), testSchema(), []chunkOut{{fields: fields}})
		if err != nil {
			t.Fatal(err)
		}
		if row.OverallConfidence != wantOverall || !reflect.DeepEqual(reasons, wantReasons) {
			t.Fatalf("fixture %d: got %v %v, want %v %v", i, row.OverallConfidence, reasons, wantOverall, wantReasons)
		}
		g := append([]string{}, golden[i]...)
		r := append([]string{}, reasons...)
		sort.Strings(g)
		sort.Strings(r)
		if !reflect.DeepEqual(r, g) && !(len(r) == 0 && len(g) == 0) {
			t.Fatalf("fixture %d: reasons %v drifted from golden %v", i, reasons, golden[i])
		}
		for name, f := range fields {
			if !reflect.DeepEqual(row.Fields[name], f) {
				t.Fatalf("fixture %d: field %s changed: %+v -> %+v", i, name, f, row.Fields[name])
			}
		}
	}
}

func testCalibration() *domain.CalibrationReport {
	return &domain.CalibrationReport{
		GlobalThreshold: 0.8,
		// Global curve: raw 0.5 -> 0.95 (an under-confident model).
		Global: domain.Calibrator{Points: []domain.CalibrationPoint{{X: 0, Y: 0}, {X: 0.5, Y: 0.95}, {X: 1, Y: 1}}},
		Fields: map[string]domain.FieldCalibration{
			// outcome is over-confident: raw 0.9 -> 0.6, and needs 0.7.
			"outcome": {
				Calibrator: domain.Calibrator{Points: []domain.CalibrationPoint{{X: 0, Y: 0}, {X: 0.9, Y: 0.6}, {X: 1, Y: 0.7}}},
				Threshold:  domain.ThresholdResult{Threshold: 0.7},
			},
			// applicant: identity curve but the precision target is unattainable.
			"applicant": {Threshold: domain.ThresholdResult{Threshold: domain.NeverAutoApprove}},
			// case_number: identity curve, threshold 0.5.
			"case_number": {Threshold: domain.ThresholdResult{Threshold: 0.5}},
		},
	}
}

func TestRouteWithCalibration(t *testing.T) {
	cal := testCalibration()
	schema := Schema{}
	tests := []struct {
		name        string
		fields      map[string]domain.FieldValue
		wantReasons []string
		wantOverall float64
	}{
		{
			name:        "global curve lifts an unknown field over the threshold",
			fields:      map[string]domain.FieldValue{"contract_no": fv("К-42", 0.5, domain.StatusExtracted)},
			wantReasons: []string{}, wantOverall: 0.95,
		},
		{
			name:        "per-field curve and threshold send an over-confident field to review",
			fields:      map[string]domain.FieldValue{"outcome": fv("recognized", 0.9, domain.StatusExtracted)},
			wantReasons: []string{"low_confidence:outcome", "low_confidence:overall"}, wantOverall: 0.6,
		},
		{
			name:        "per-field threshold lower than global approves",
			fields:      map[string]domain.FieldValue{"case_number": fv("1245/21", 0.6, domain.StatusExtracted), "contract_no": fv("К", 1, domain.StatusExtracted)},
			wantReasons: []string{}, wantOverall: 0.8,
		},
		{
			name:        "unattainable target never auto-approves",
			fields:      map[string]domain.FieldValue{"applicant": fv("ТОО", 1, domain.StatusExtracted)},
			wantReasons: []string{"low_confidence:applicant"}, wantOverall: 1,
		},
		{
			name:        "low_confidence status still reviews",
			fields:      map[string]domain.FieldValue{"contract_no": fv("К", 1, domain.StatusLowConf)},
			wantReasons: []string{"low_confidence:contract_no"}, wantOverall: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			overall, reasons := routeWith(tt.fields, schema, 0.8, cal)
			if !reflect.DeepEqual(reasons, tt.wantReasons) {
				t.Fatalf("reasons = %v, want %v", reasons, tt.wantReasons)
			}
			if d := overall - tt.wantOverall; d > 1e-9 || d < -1e-9 {
				t.Fatalf("overall = %v, want %v", overall, tt.wantOverall)
			}
		})
	}
}

func TestBuildRowCalibratedKeepsRawFieldConfidence(t *testing.T) {
	svc := NewExtractService(nil, nil, nil, nil, 0.8, WithCalibration(testCalibration()), WithClock(testClock))
	fields := map[string]domain.FieldValue{"contract_no": fv("К-42", 0.5, domain.StatusExtracted)}
	row, reasons, err := svc.buildRow(context.Background(), uuid.New(), Schema{}, []chunkOut{{fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reasons) != 0 || !row.AutoApproved {
		t.Fatalf("calibrated 0.95 must auto-approve: %v", reasons)
	}
	if row.Fields["contract_no"].Confidence != 0.5 || row.OverallConfidence != 0.95 {
		t.Fatalf("field confidence must stay raw, overall calibrated: %+v %v", row.Fields["contract_no"], row.OverallConfidence)
	}
}

// --- X.3: registry cross-check ---

type fakeRegistry struct {
	values map[string]any
	found  bool
	err    error
	keys   []RegistryKey
}

func (r *fakeRegistry) LookupRegistry(_ context.Context, _ uuid.UUID, key RegistryKey) (map[string]any, bool, error) {
	r.keys = append(r.keys, key)
	return r.values, r.found, r.err
}

func registryFields() map[string]domain.FieldValue {
	return map[string]domain.FieldValue{
		"case_number":   fv("1245/21", 0.97, domain.StatusExtracted),
		"applicant":     fv(map[string]any{"name": "ТОО «Пример»", "bin": validBIN}, 0.8, domain.StatusExtracted),
		"counterparty":  fv(map[string]any{"name": "АО «НК «КТЖ»"}, 0.8, domain.StatusExtracted),
		"contract_date": fv("2021-01-15", 0.8, domain.StatusExtracted),
		"outcome":       fv("rejected", 0.9, domain.StatusExtracted),
	}
}

func TestRegistryCrossCheck(t *testing.T) {
	reg := &fakeRegistry{found: true, values: map[string]any{
		"case_number":   "1245/21",
		"applicant":     map[string]any{"name": "Пример", "bin": "1234 5678 9013"},
		"counterparty":  map[string]any{"name": "ТОО Другой"},
		"contract_date": "15.01.2021",
		"outcome":       "recognized",
		"filed_at":      "2021-03-01", // not extracted: ignored
	}}
	svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(reg, 0), WithClock(testClock))
	row, reasons, err := svc.buildRow(context.Background(), uuid.New(), rulesSchema(), []chunkOut{{fields: registryFields()}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.keys) != 1 || reg.keys[0] != (RegistryKey{CaseNumber: "1245/21", ApplicantBIN: validBIN}) {
		t.Fatalf("lookup key = %+v", reg.keys)
	}
	want := []string{"registry_mismatch:counterparty", "registry_mismatch:outcome"}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
	approx := func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
	if c := row.Fields["case_number"].Confidence; c != 1 {
		t.Fatalf("agreeing case_number must be capped at 1, got %v", c)
	}
	if c := row.Fields["applicant"].Confidence; !approx(c, 0.85) {
		t.Fatalf("applicant (BIN agrees) must gain the default 0.05 bonus, got %v", c)
	}
	if c := row.Fields["contract_date"].Confidence; !approx(c, 0.85) {
		t.Fatalf("contract_date (same date, other format) must gain the bonus, got %v", c)
	}
	if f := row.Fields["outcome"]; f.Value != "rejected" || f.Confidence != 0.9 {
		t.Fatalf("mismatching value must be kept untouched: %+v", f)
	}
}

func TestRegistryCrossCheckBonusConfigurableAndSkipsLowConf(t *testing.T) {
	reg := &fakeRegistry{found: true, values: map[string]any{"case_number": "1245/21", "outcome": "rejected"}}
	fields := registryFields()
	fields["outcome"] = fv("rejected", 0, domain.StatusLowConf)
	svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(reg, 0.02), WithClock(testClock))
	row, _, err := svc.buildRow(context.Background(), uuid.New(), rulesSchema(), []chunkOut{{fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	if c := row.Fields["case_number"].Confidence; c-0.99 > 1e-9 || 0.99-c > 1e-9 {
		t.Fatalf("bonus 0.02 expected, got %v", c)
	}
	if c := row.Fields["outcome"].Confidence; c != 0 {
		t.Fatalf("low_confidence fields get no bonus, got %v", c)
	}
}

func TestRegistryCrossCheckNoOps(t *testing.T) {
	schema := rulesSchema()
	base := NewExtractService(nil, nil, nil, nil, 0.5, WithClock(testClock))
	wantRow, wantReasons, _ := base.buildRow(context.Background(), uuid.Nil, schema, []chunkOut{{fields: registryFields()}})
	// overall is a float sum over a map (iteration order): compare it with a
	// tolerance and everything else exactly.
	same := func(row ExtractionRow) bool {
		d := row.OverallConfidence - wantRow.OverallConfidence
		r, w := row, wantRow
		r.OverallConfidence, w.OverallConfidence = 0, 0
		return d < 1e-9 && d > -1e-9 && reflect.DeepEqual(r, w)
	}

	for name, reg := range map[string]*fakeRegistry{
		"not found":    {found: false},
		"lookup error": {err: errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(reg, 0), WithClock(testClock))
			row, reasons, err := svc.buildRow(context.Background(), uuid.Nil, schema, []chunkOut{{fields: registryFields()}})
			if err != nil {
				t.Fatalf("advisory lookup must not fail the job: %v", err)
			}
			if !same(row) || !reflect.DeepEqual(reasons, wantReasons) {
				t.Fatalf("must be a no-op: %+v %v vs %+v %v", row, reasons, wantRow, wantReasons)
			}
		})
	}
	t.Run("nil port", func(t *testing.T) {
		svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(nil, 0.3), WithClock(testClock))
		row, reasons, err := svc.buildRow(context.Background(), uuid.Nil, schema, []chunkOut{{fields: registryFields()}})
		if err != nil || !same(row) || !reflect.DeepEqual(reasons, wantReasons) {
			t.Fatalf("nil port must be a no-op: %v %v", reasons, err)
		}
	})
	t.Run("cancellation propagates", func(t *testing.T) {
		reg := &fakeRegistry{err: context.Canceled}
		svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(reg, 0))
		if _, _, err := svc.buildRow(context.Background(), uuid.Nil, rulesSchema(), []chunkOut{{fields: registryFields()}}); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
	t.Run("no usable key skips lookup", func(t *testing.T) {
		reg := &fakeRegistry{found: true}
		svc := NewExtractService(nil, nil, nil, nil, 0.5, WithRegistryLookup(reg, 0))
		fields := map[string]domain.FieldValue{
			"case_number": fv("1245/21", 0, domain.StatusLowConf), // untrusted key
			"applicant":   fv(map[string]any{"bin": validBIN}, 0.9, domain.StatusExtracted),
		}
		if _, _, err := svc.buildRow(context.Background(), uuid.Nil, Schema{}, []chunkOut{{fields: fields}}); err != nil {
			t.Fatal(err)
		}
		if len(reg.keys) != 0 {
			t.Fatalf("BIN without contract_no is ambiguous; lookup must be skipped, got %+v", reg.keys)
		}
	})
}

func TestRegistryAgrees(t *testing.T) {
	tests := []struct {
		name           string
		field          string
		ext, reg       any
		agree, compare bool
	}{
		{"same case number", "case_number", "1245/21", " 1245/21 ", true, true},
		{"different case number", "case_number", "1245/21", "1246/21", false, true},
		{"BIN decides over name", "applicant", map[string]any{"name": "А", "bin": validBIN}, map[string]any{"name": "Б", "bin": validBIN}, true, true},
		{"BIN differs", "applicant", map[string]any{"name": "А", "bin": validBIN}, map[string]any{"name": "А", "bin": validBIN2}, false, true},
		{"name containment", "counterparty", map[string]any{"name": "АО «НК «КТЖ»"}, map[string]any{"name": "ао нк ктж"}, true, true},
		{"object vs scalar not comparable", "applicant", map[string]any{"name": "А"}, "А", false, false},
		{"empty registry not comparable", "applicant", map[string]any{"name": "А"}, map[string]any{"name": ""}, false, false},
		{"dates across formats", "contract_date", "2021-01-15", "15.01.2021", true, true},
		{"unparseable date not comparable", "contract_date", "2021-01-15", "n/a", false, false},
		{"outcome synonyms", "outcome", "rejected", "отказано", true, true},
		{"free text names", "contract_subject", "поставка угля", "Поставка  угля.", true, true},
		{"free text differs", "contract_subject", "поставка угля", "аренда", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agree, cmp := registryAgrees(tt.field, tt.ext, tt.reg)
			if agree != tt.agree || cmp != tt.compare {
				t.Fatalf("registryAgrees = %v/%v, want %v/%v", agree, cmp, tt.agree, tt.compare)
			}
		})
	}
}

// --- X.4: reply schemas ---

func loadForceMajeureSchema(t *testing.T) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "configs", "extraction-schemas", "force_majeure", "v1", "schema.json"))
	if err != nil {
		t.Fatalf("read schema.json: %v", err)
	}
	var js map[string]any
	if err := json.Unmarshal(b, &js); err != nil {
		t.Fatal(err)
	}
	return js
}

func assertWrapper(t *testing.T, name string, got any, fieldSchema any) {
	t.Helper()
	w, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("%s: wrapper missing", name)
	}
	if w["type"] != "object" || w["additionalProperties"] != false {
		t.Fatalf("%s: wrapper must be a closed object: %v", name, w)
	}
	if !reflect.DeepEqual(w["required"], []any{"value", "quote"}) {
		t.Fatalf("%s: required = %v", name, w["required"])
	}
	props := w["properties"].(map[string]any)
	if len(props) != 4 {
		t.Fatalf("%s: wrapper properties = %v", name, props)
	}
	if !reflect.DeepEqual(props["value"], fieldSchema) {
		t.Fatalf("%s: value schema = %v, want the field's schema %v", name, props["value"], fieldSchema)
	}
	if props["confidence"].(map[string]any)["type"] != "number" ||
		props["page_no"].(map[string]any)["type"] != "integer" ||
		props["quote"].(map[string]any)["type"] != "string" {
		t.Fatalf("%s: wrapper member types wrong: %v", name, props)
	}
}

func TestExtractResponseSchemaWrapsEveryField(t *testing.T) {
	js := loadForceMajeureSchema(t)
	got := extractResponseSchema(js)
	if got["type"] != "object" || got["additionalProperties"] != false {
		t.Fatalf("top level must be a closed object: %v", got)
	}
	if _, ok := got["required"]; ok {
		t.Fatal("no field may be required at the top level (unknown fields are omitted)")
	}
	srcProps := js["properties"].(map[string]any)
	props := got["properties"].(map[string]any)
	if len(props) != len(srcProps) {
		t.Fatalf("fields = %d, want %d", len(props), len(srcProps))
	}
	for name, ps := range srcProps {
		assertWrapper(t, name, props[name], ps)
	}
	// The raw schema (raw values, required business fields) must not leak
	// through as the reply schema: that was the bug.
	if reflect.DeepEqual(got, js) {
		t.Fatal("reply schema must differ from the raw extraction schema")
	}
	if extractResponseSchema(map[string]any{"type": "object"}) != nil || extractResponseSchema(nil) != nil {
		t.Fatal("schemas without properties must disable guided decoding (nil)")
	}
}

func TestMergedResponseSchemaEnvelope(t *testing.T) {
	js := loadForceMajeureSchema(t)
	got := mergedResponseSchema(js)
	if got["type"] != "object" || got["additionalProperties"] != false {
		t.Fatalf("envelope must be a closed object: %v", got)
	}
	if !reflect.DeepEqual(got["required"], []any{"doc_type", "confidence", "fields"}) {
		t.Fatalf("required = %v", got["required"])
	}
	props := got["properties"].(map[string]any)
	dt := props["doc_type"].(map[string]any)
	if dt["type"] != "string" || len(dt["enum"].([]any)) != len(domain.ValidDocTypes) {
		t.Fatalf("doc_type = %v", dt)
	}
	if props["confidence"].(map[string]any)["type"] != "number" {
		t.Fatalf("confidence = %v", props["confidence"])
	}
	if !reflect.DeepEqual(props["fields"], extractResponseSchema(js)) {
		t.Fatal("fields must be the extract reply schema")
	}
	if mergedResponseSchema(map[string]any{}) != nil {
		t.Fatal("no properties must disable guided decoding")
	}
}

func TestLLMCallsSendReplySchemas(t *testing.T) {
	js := loadForceMajeureSchema(t)
	schema := rulesSchema()
	schema.JSONSchema = js
	reader := fakeReader{text: "Обращение № 1245/21", schema: schema}
	var mu = make(chan ChatRequest, 4)
	llm := &fakeLLM{reply: func(req ChatRequest) (string, error) {
		mu <- req
		if req.System == mergedSystem {
			return `{"doc_type":"conclusion","confidence":0.9,"fields":{}}`, nil
		}
		return `{}`, nil
	}}
	svc := NewExtractService(reader, llm, &fakeStore{}, nil, 0.8)
	if _, err := svc.Handle(context.Background(), jobFor(uuid.New())); err != nil {
		t.Fatal(err)
	}
	if req := <-mu; !reflect.DeepEqual(req.JSONSchema, extractResponseSchema(js)) {
		t.Fatalf("extract call must send the wrapper schema, got %v", req.JSONSchema)
	}
	if _, err := NewClassifyService(reader, llm, &fakeStore{}, WithMergedExtract(svc)).Handle(context.Background(), jobFor(uuid.New())); err != nil {
		t.Fatal(err)
	}
	if req := <-mu; !reflect.DeepEqual(req.JSONSchema, mergedResponseSchema(js)) {
		t.Fatalf("merged call must send the envelope schema, got %v", req.JSONSchema)
	}
}

// --- combineReasons / metricReason ---

func TestCombineReasons(t *testing.T) {
	route := []string{"low_confidence:applicant", "low_confidence:outcome", "missing_field:x", "low_confidence:overall"}
	got := combineReasons(route,
		map[string][]string{"applicant": {"invalid_bin:applicant"}},
		[]string{"registry_mismatch:outcome", "registry_mismatch:outcome"})
	want := []string{"invalid_bin:applicant", "low_confidence:outcome", "missing_field:x", "registry_mismatch:outcome", "low_confidence:overall"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("combineReasons = %v, want %v", got, want)
	}
	if r := combineReasons(route, nil, nil); !reflect.DeepEqual(r, route) {
		t.Fatalf("no extras must return route unchanged: %v", r)
	}
}

func TestMetricReason(t *testing.T) {
	for in, want := range map[string]string{
		"invalid_bin:applicant":             "invalid_value",
		"date_out_of_range:contract_date":   "invalid_value",
		"date_order:contract_date,filed_at": "invalid_value",
		"low_confidence:overall":            "low_confidence",
		"missing_field:x":                   "missing_field",
		"registry_mismatch:outcome":         "registry_mismatch",
	} {
		if got := metricReason(in); got != want {
			t.Fatalf("metricReason(%q) = %q, want %q", in, got, want)
		}
	}
	countRouting(nil) // must not panic
	countRouting([]string{"invalid_bin:applicant"})
	if !strings.HasPrefix(metricReason("x"), "x") {
		t.Fatal("unknown reasons pass through (pipemetrics buckets them)")
	}
}
