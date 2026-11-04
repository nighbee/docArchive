// Package application tests toCaseRow/counterpartyName edge cases not
// covered in link_test.go: nil values, non-string scalars, map shapes and
// full-column mapping. Link with a fake store is covered there; this file
// exercises only the pure row builders.
package application

import "testing"

func TestToCaseRowNilAndEmpty(t *testing.T) {
	row := toCaseRow(nil)
	if row != (CaseRow{}) {
		t.Fatalf("nil fields must map to zero row, got %+v", row)
	}
	row = toCaseRow(map[string]FieldValue{})
	if row != (CaseRow{}) {
		t.Fatalf("empty fields must map to zero row, got %+v", row)
	}
}

func TestToCaseRowNonStringScalars(t *testing.T) {
	row := toCaseRow(map[string]FieldValue{
		"case_number":      {Value: 123},                    // int, not string
		"contract_no":      {Value: true},                   // bool
		"contract_date":    {Value: []string{"2026-01"}},    // slice
		"contract_subject": {Value: map[string]any{"x": 1}}, // map without name
		"outcome":          {Value: nil},
		"decision_basis":   {Value: 3.14},
		"filed_at":         {Value: struct{}{}},
	})
	if row.CaseNumber != "" || row.ContractNo != "" || row.ContractDate != "" ||
		row.ContractSubject != "" || row.Outcome != "" || row.DecisionBasis != "" || row.FiledAt != "" {
		t.Fatalf("non-string scalars must map to empty, got %+v", row)
	}
}

func TestToCaseRowFullMapping(t *testing.T) {
	row := toCaseRow(map[string]FieldValue{
		"case_number":      {Value: "CN-1"},
		"applicant":        {Value: map[string]any{"name": "ТОО Ромашка", "bin": "123456789012"}},
		"contract_no":      {Value: "CNT-7"},
		"contract_date":    {Value: "2026-01-15"},
		"contract_subject": {Value: "аренда"},
		"circumstance":     {Value: "форс-мажор"},
		"outcome":          {Value: "recognized"},
		"decision_basis":   {Value: "п.3 договора"},
		"filed_at":         {Value: "2026-02-01"},
	})
	if row.CaseNumber != "CN-1" || row.ApplicantName != "ТОО Ромашка" || row.ApplicantBIN != "123456789012" {
		t.Fatalf("case/applicant mis-mapped: %+v", row)
	}
	if row.ContractNo != "CNT-7" || row.ContractDate != "2026-01-15" || row.ContractSubject != "аренда" {
		t.Fatalf("contract mis-mapped: %+v", row)
	}
	if row.Circumstance != "форс-мажор" || row.Outcome != "recognized" ||
		row.DecisionBasis != "п.3 договора" || row.FiledAt != "2026-02-01" {
		t.Fatalf("tail columns mis-mapped: %+v", row)
	}
	if row.LowConfidence {
		t.Fatal("toCaseRow must not set LowConfidence (Link decides it)")
	}
}

func TestToCaseRowApplicantVariants(t *testing.T) {
	t.Run("string applicant keeps name, empty bin", func(t *testing.T) {
		row := toCaseRow(map[string]FieldValue{"applicant": {Value: "  ТОО Поле  "}})
		if row.ApplicantName != "ТОО Поле" || row.ApplicantBIN != "" {
			t.Fatalf("got %+v", row)
		}
	})
	t.Run("map applicant trims", func(t *testing.T) {
		row := toCaseRow(map[string]FieldValue{
			"applicant": {Value: map[string]any{"name": " N ", "bin": " 123456789012 "}},
		})
		if row.ApplicantName != "N" || row.ApplicantBIN != "123456789012" {
			t.Fatalf("got %+v", row)
		}
	})
	t.Run("int applicant yields empty", func(t *testing.T) {
		row := toCaseRow(map[string]FieldValue{"applicant": {Value: 42}})
		if row.ApplicantName != "" || row.ApplicantBIN != "" {
			t.Fatalf("got %+v", row)
		}
	})
	t.Run("nil applicant yields empty", func(t *testing.T) {
		row := toCaseRow(map[string]FieldValue{"applicant": {Value: nil}})
		if row.ApplicantName != "" || row.ApplicantBIN != "" {
			t.Fatalf("got %+v", row)
		}
	})
	t.Run("map without name keeps bin", func(t *testing.T) {
		row := toCaseRow(map[string]FieldValue{
			"applicant": {Value: map[string]any{"bin": "123456789012"}},
		})
		if row.ApplicantName != "" || row.ApplicantBIN != "123456789012" {
			t.Fatalf("got %+v", row)
		}
	})
}

func TestCounterpartyNameShapes(t *testing.T) {
	tests := []struct {
		name   string
		fields map[string]FieldValue
		want   string
	}{
		{name: "absent", fields: map[string]FieldValue{}, want: ""},
		{name: "nil fields", fields: nil, want: ""},
		{name: "string", fields: map[string]FieldValue{"counterparty": {Value: "ТОО Контрагент"}}, want: "ТОО Контрагент"},
		{name: "empty string", fields: map[string]FieldValue{"counterparty": {Value: ""}}, want: ""},
		{name: "map with name", fields: map[string]FieldValue{"counterparty": {Value: map[string]any{"name": "N", "bin": "1"}}}, want: "N"},
		{name: "map without name", fields: map[string]FieldValue{"counterparty": {Value: map[string]any{"bin": "1"}}}, want: ""},
		{name: "map name non-string", fields: map[string]FieldValue{"counterparty": {Value: map[string]any{"name": 7}}}, want: ""},
		{name: "empty map", fields: map[string]FieldValue{"counterparty": {Value: map[string]any{}}}, want: ""},
		{name: "nil value", fields: map[string]FieldValue{"counterparty": {Value: nil}}, want: ""},
		{name: "int value", fields: map[string]FieldValue{"counterparty": {Value: 9}}, want: ""},
		{name: "bool value", fields: map[string]FieldValue{"counterparty": {Value: true}}, want: ""},
		{name: "slice value", fields: map[string]FieldValue{"counterparty": {Value: []string{"x"}}}, want: ""},
		{name: "wrong key ignored", fields: map[string]FieldValue{"counter_party": {Value: "x"}}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := counterpartyName(tt.fields); got != tt.want {
				t.Fatalf("counterpartyName = %q, want %q", got, tt.want)
			}
			// toCaseRow must mirror it.
			if got := toCaseRow(tt.fields).Counterparty; got != tt.want {
				t.Fatalf("toCaseRow.Counterparty = %q, want %q", got, tt.want)
			}
		})
	}
}
