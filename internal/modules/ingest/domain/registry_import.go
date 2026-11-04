package domain

import (
	"strings"

	"docarchive/internal/kernel"
)

// RegistryMapping is the validated column mapping for POST .../registry-import.
type RegistryMapping struct {
	Sheet     string            `json:"sheet"`
	HeaderRow int               `json:"header_row"`
	Columns   map[string]string `json:"columns"` // logical field -> 1-based column letter or header name
}

// RequiredRegistryFields are the logical fields an import must map.
var RequiredRegistryFields = []string{"case_number", "applicant_name"}

// RegistryImportResult is the 202 response payload.
type RegistryImportResult struct {
	ImportID  string
	RowsTotal int
	Status    string // queued
}

// ValidateRegistryMapping checks sheet/header/required columns. Pure.
func ValidateRegistryMapping(m RegistryMapping) error {
	var errs []kernel.FieldError
	if m.HeaderRow < 1 {
		errs = append(errs, kernel.FieldError{Field: "mapping.header_row", Code: "range", Message: "header_row must be >= 1"})
	}
	for _, req := range RequiredRegistryFields {
		v, ok := m.Columns[req]
		if !ok || strings.TrimSpace(v) == "" {
			errs = append(errs, kernel.FieldError{Field: "mapping.columns." + req, Code: "required", Message: req + " column is required"})
		}
	}
	if len(errs) > 0 {
		return &kernel.ValidationError{Detail: "invalid registry mapping", Fields: errs}
	}
	return nil
}

// NormalizeRegistryRows drops fully-empty rows; returns rows kept.
func NormalizeRegistryRows(rows [][]string) [][]string {
	out := rows[:0]
	for _, r := range rows {
		empty := true
		for _, c := range r {
			if strings.TrimSpace(c) != "" {
				empty = false
				break
			}
		}
		if !empty {
			out = append(out, r)
		}
	}
	return out
}
