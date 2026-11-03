// Package domain holds the registry entities, value objects and business rules: cases (appeals), linking documents to cases, search and export. It must not import any other layer or infrastructure library.
package domain

import (
	"strings"
)

// MatchKind names the link-case match step (plan §9.3).
type MatchKind string

const (
	MatchCaseNumber  MatchKind = "case_number"
	MatchBinContract MatchKind = "bin_contract"
	MatchFuzzy       MatchKind = "fuzzy"
	MatchCreate      MatchKind = "create"
)

// FuzzyThreshold is the pg_trgm similarity floor for the fuzzy step (00004).
const FuzzyThreshold = 0.8

// ApplicantOf extracts the applicant name from an extraction fields map.
// Values may be plain strings or {name, bin} objects; both decode here so
// the application layer stays transport-agnostic.
func ApplicantOf(fields map[string]FieldValue) (name, bin string) {
	v, ok := fields["applicant"]
	if !ok {
		return "", ""
	}
	switch t := v.Value.(type) {
	case string:
		return strings.TrimSpace(t), ""
	case map[string]any:
		if n, ok := t["name"].(string); ok {
			name = strings.TrimSpace(n)
		}
		if b, ok := t["bin"].(string); ok {
			bin = strings.TrimSpace(b)
		}
		return name, bin
	}
	return "", ""
}

// StringField extracts a plain string field ("", false when absent/non-string).
func StringField(fields map[string]FieldValue, name string) (string, bool) {
	v, ok := fields[name]
	if !ok {
		return "", false
	}
	s, ok := v.Value.(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(s), s != ""
}

// FieldValue mirrors the extraction field (registry must not import extraction;
// both sides convert at the transport/jobs seam).
type FieldValue struct {
	Value      any
	Confidence float64
}
