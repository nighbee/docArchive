package domain

import (
	"testing"
)

func TestMergeChunk(t *testing.T) {
	grounded := func(v any, c float64) FieldValue {
		return FieldValue{Value: v, Confidence: c, Status: StatusExtracted}
	}
	tests := []struct {
		name     string
		cands    []FieldValue
		grounded []bool
		wantVal  any
		wantStat string
	}{
		{
			name:     "max confidence grounded wins",
			cands:    []FieldValue{grounded("a", 0.6), grounded("b", 0.9), grounded("c", 0.7)},
			grounded: []bool{true, true, true},
			wantVal:  "b", wantStat: StatusExtracted,
		},
		{
			name:     "ungrounded high confidence skipped",
			cands:    []FieldValue{grounded("hallucinated", 0.99), grounded("real", 0.7)},
			grounded: []bool{false, true},
			wantVal:  "real", wantStat: StatusExtracted,
		},
		{
			name:     "all ungrounded falls back to max",
			cands:    []FieldValue{grounded("x", 0.4), grounded("y", 0.6)},
			grounded: []bool{false, false},
			wantVal:  "y", wantStat: StatusExtracted,
		},
		{
			name: "empty missing", cands: nil, grounded: nil,
			wantVal: nil, wantStat: StatusMissing,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MergeChunk(tt.cands, tt.grounded)
			if got.Status != tt.wantStat {
				t.Fatalf("want status %s, got %s", tt.wantStat, got.Status)
			}
			if tt.wantVal != nil && got.Value != tt.wantVal {
				t.Fatalf("want %v, got %v", tt.wantVal, got.Value)
			}
		})
	}
}

func TestValidators(t *testing.T) {
	tests := []struct {
		name string
		got  bool
		want bool
	}{
		{"valid bin", IsValidBIN("000000000000"), true},
		{"short bin", IsValidBIN("123"), false},
		{"bin letters", IsValidBIN("12345678901a"), false},
		{"valid outcome", IsValidOutcome("recognized"), true},
		{"bad outcome", IsValidOutcome("maybe"), false},
		{"valid date", IsValidDate("2021-05-01"), true},
		{"bad date", IsValidDate("01.05.2021"), false},
		{"valid doctype", IsValidDocType("contract"), true},
		{"bad doctype", IsValidDocType("invoice"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("want %v", tt.want)
			}
		})
	}
}

// --- TDD edge cases: hallucination guards, ties, nil handling (TC-EXT-02/03/07) ---

func TestMergeChunkEdges(t *testing.T) {
	grounded := func(v any, c float64) FieldValue {
		return FieldValue{Value: v, Confidence: c, Status: StatusExtracted}
	}
	t.Run("tie keeps first max", func(t *testing.T) {
		got := MergeChunk(
			[]FieldValue{grounded("first", 0.8), grounded("second", 0.8)},
			[]bool{true, true},
		)
		if got.Value != "first" {
			t.Fatalf("tie must keep first, got %v", got.Value)
		}
	})
	t.Run("zero confidence grounded still wins over ungrounded", func(t *testing.T) {
		got := MergeChunk(
			[]FieldValue{grounded("sure", 0.0), grounded("guess", 0.99)},
			[]bool{true, false},
		)
		if got.Value != "sure" {
			t.Fatalf("grounded 0.0 must beat ungrounded 0.99, got %v", got.Value)
		}
	})
	t.Run("nil value grounded counts as missing", func(t *testing.T) {
		// TC-EXT-02: a field the model returns as null must surface missing,
		// never an invented value.
		got := MergeChunk(
			[]FieldValue{{Value: nil, Confidence: 0.9, Status: StatusExtracted}},
			[]bool{true},
		)
		if got.Value != nil {
			t.Fatalf("null value must stay null, got %v", got.Value)
		}
		if got.Status == StatusExtracted && got.Value == nil {
			t.Fatalf("null extracted value must not claim extracted status: %+v", got)
		}
	})
	t.Run("mismatched lengths fall back safely", func(t *testing.T) {
		got := MergeChunk([]FieldValue{grounded("a", 0.5)}, nil)
		if got.Value != "a" {
			t.Fatalf("length mismatch must fall back, got %+v", got)
		}
	})
}
