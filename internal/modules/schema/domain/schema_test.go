package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// --- TDD edge cases: schema immutability inputs, reprocess modes (TC-EXT-10) ---

func validInput() NewSchemaInput {
	return NewSchemaInput{
		Name:           "force_majeure",
		JSONSchema:     json.RawMessage(`{"type":"object","properties":{"case_number":{},"applicant":{},"outcome":{}}}`),
		DocTypes:       []string{"contract", "application"},
		RequiredFields: []string{"case_number"},
	}
}

func TestNewSchemaEdges(t *testing.T) {
	if _, err := NewSchema(1, validInput()); err != nil {
		t.Fatalf("valid schema rejected: %v", err)
	}
	// Default threshold 0.85 when omitted.
	s, _ := NewSchema(2, validInput())
	if s.ConfidenceThreshold != DefaultConfidenceThreshold {
		t.Fatalf("default threshold = %v, want 0.85", s.ConfidenceThreshold)
	}
	// Threshold boundaries 0 and 1 are legal; outside is not.
	for _, th := range []float64{0, 1} {
		in := validInput()
		in.ConfidenceThreshold = &th
		if _, err := NewSchema(1, in); err != nil {
			t.Fatalf("threshold %v must be legal: %v", th, err)
		}
	}
	for _, th := range []float64{-0.1, 1.1} {
		in := validInput()
		in.ConfidenceThreshold = &th
		if _, err := NewSchema(1, in); err == nil {
			t.Fatalf("threshold %v must be rejected", th)
		}
	}
	// Version 0 rejected (versions start at 1, assigned max+1).
	if _, err := NewSchema(0, validInput()); err == nil {
		t.Fatal("version 0 must be rejected")
	}
	// Required field not in json_schema rejected.
	bad := validInput()
	bad.RequiredFields = []string{"ghost_field"}
	if _, err := NewSchema(1, bad); err == nil {
		t.Fatal("undeclared required field must be rejected")
	}
	// Blank required field name rejected.
	blank := validInput()
	blank.RequiredFields = []string{"  "}
	if _, err := NewSchema(1, blank); err == nil {
		t.Fatal("blank required field must be rejected")
	}
	// Array json_schema rejected.
	arr := validInput()
	arr.JSONSchema = json.RawMessage(`[1,2,3]`)
	if _, err := NewSchema(1, arr); err == nil {
		t.Fatal("array schema must be rejected")
	}
	// Bad doc_type rejected.
	dt := validInput()
	dt.DocTypes = []string{"invoice"}
	if _, err := NewSchema(1, dt); err == nil {
		t.Fatal("unknown doc_type must be rejected")
	}
	// Double-encoded string schema accepted (client sent a string of JSON).
	inner, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{"case_number": map[string]any{}}})
	outer, _ := json.Marshal(string(inner))
	dbl := validInput()
	dbl.JSONSchema = outer
	if _, err := NewSchema(1, dbl); err != nil {
		t.Fatalf("double-encoded schema must parse: %v", err)
	}
}

func TestParseReprocessMode(t *testing.T) {
	for in, want := range map[string]ReprocessMode{
		"": ReprocessNone, "none": ReprocessNone,
		"missing_only": ReprocessMissingOnly, "all": ReprocessAll,
		"  all  ": ReprocessAll,
	} {
		got, err := ParseReprocessMode(in)
		if err != nil || got != want {
			t.Errorf("ParseReprocessMode(%q) = %v,%v want %v,nil", in, got, err, want)
		}
	}
	if _, err := ParseReprocessMode("everything"); err == nil {
		t.Fatal("unknown mode must fail")
	}
	if !strings.Contains(errMode().Error(), "invalid reprocess mode") {
		t.Fatal("error detail must name the problem")
	}
}

func errMode() error {
	_, err := ParseReprocessMode("everything")
	return err
}
