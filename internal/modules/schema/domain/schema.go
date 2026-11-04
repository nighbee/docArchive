// Package domain holds the schema entities, value objects and business rules: versioned extraction schemas. It must not import any other layer or infrastructure library.
package domain

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// DocType is a classifier label the active schema documents in doc_types.
type DocType string

const (
	DocContract       DocType = "contract"
	DocApplication    DocType = "application"
	DocConclusion     DocType = "conclusion"
	DocCorrespondence DocType = "correspondence"
	DocOther          DocType = "other"
)

// ValidDocType reports whether d is one of the spec DocType enum values.
func ValidDocType(d string) bool {
	switch DocType(d) {
	case DocContract, DocApplication, DocConclusion, DocCorrespondence, DocOther:
		return true
	default:
		return false
	}
}

// DefaultConfidenceThreshold is the spec default when the client omits it.
const DefaultConfidenceThreshold = 0.85

const maxSchemaName = 200

// Schema is one immutable version of an extraction schema. Old versions are
// never updated or deleted; activation flips is_active (the partial unique
// index extraction_schemas_one_active enforces one active version per name).
// Schemas carry no document content, so the admin content restriction (§B4)
// does not apply to them.
type Schema struct {
	ID                  uuid.UUID
	Name                string
	Version             int
	Description         string
	DocTypes            []string
	ConfidenceThreshold float64
	RequiredFields      []string
	JSONSchema          map[string]any
	FieldHints          map[string]string
	IsActive            bool
	CreatedBy           *uuid.UUID
	CreatedAt           time.Time
}

// NewSchemaInput carries the openapi ExtractionSchemaInput fields.
// ConfidenceThreshold nil means "use the spec default 0.85".
type NewSchemaInput struct {
	Name                string
	JSONSchema          json.RawMessage
	Description         string
	DocTypes            []string
	ConfidenceThreshold *float64
	RequiredFields      []string
	FieldHints          map[string]string
	CreatedBy           *uuid.UUID
}

// NewSchema validates input and returns the versioned schema row to persist.
// Version comes from the caller (max+1 per name, assigned by the use case).
func NewSchema(version int, in NewSchemaInput) (*Schema, error) {
	var errs []kernel.FieldError

	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxSchemaName {
		errs = append(errs, kernel.FieldError{Field: "name", Code: "length", Message: "1–200 characters"})
	}
	if version < 1 {
		errs = append(errs, kernel.FieldError{Field: "version", Code: "range", Message: "version must be >= 1"})
	}

	parsed, err := parseJSONSchema(in.JSONSchema)
	if err != nil {
		errs = append(errs, kernel.FieldError{Field: "json_schema", Code: "invalid", Message: err.Error()})
	}
	if err == nil {
		for _, f := range in.RequiredFields {
			if strings.TrimSpace(f) == "" {
				errs = append(errs, kernel.FieldError{Field: "required_fields", Code: "required", Message: "required field names must not be blank"})
				break
			}
			if !schemaHasField(parsed, strings.TrimSpace(f)) {
				errs = append(errs, kernel.FieldError{Field: "required_fields", Code: "missing", Message: "required field " + f + " is not present in json_schema"})
			}
		}
	}

	for _, d := range in.DocTypes {
		if !ValidDocType(d) {
			errs = append(errs, kernel.FieldError{Field: "doc_types", Code: "enum", Message: "contract|application|conclusion|correspondence|other"})
			break
		}
	}

	threshold := DefaultConfidenceThreshold
	if in.ConfidenceThreshold != nil {
		threshold = *in.ConfidenceThreshold
	}
	if threshold < 0 || threshold > 1 {
		errs = append(errs, kernel.FieldError{Field: "confidence_threshold", Code: "range", Message: "must be between 0 and 1"})
	}

	if len(errs) > 0 {
		return nil, &kernel.ValidationError{Detail: "invalid extraction schema", Fields: errs}
	}

	docTypes := append([]string(nil), in.DocTypes...)
	if docTypes == nil {
		docTypes = []string{}
	}
	required := append([]string(nil), in.RequiredFields...)
	if required == nil {
		required = []string{}
	}
	hints := map[string]string{}
	for k, v := range in.FieldHints {
		hints[k] = v
	}

	return &Schema{
		ID: uuid.New(), Name: name, Version: version,
		Description: in.Description, DocTypes: docTypes,
		ConfidenceThreshold: threshold, RequiredFields: required,
		JSONSchema: parsed, FieldHints: hints,
		CreatedBy: in.CreatedBy,
	}, nil
}

// parseJSONSchema decodes the raw json_schema. It accepts either a JSON
// object or a JSON string holding a JSON object (double-encoded clients).
// Anything else (arrays, primitives, null, malformed) is rejected so the
// stored json_schema column always holds an object validators can walk.
func parseJSONSchema(raw json.RawMessage) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, errInvalidSchema("json_schema must be a JSON object")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		// Maybe double-encoded: a string containing JSON.
		var s string
		if jerr := json.Unmarshal(raw, &s); jerr != nil {
			return nil, errInvalidSchema("json_schema must parse as JSON")
		}
		if jerr := json.Unmarshal([]byte(s), &obj); jerr != nil {
			return nil, errInvalidSchema("json_schema string must contain a JSON object")
		}
	}
	if obj == nil {
		return nil, errInvalidSchema("json_schema must be a JSON object, not null")
	}
	return obj, nil
}

// schemaHasField reports whether a required field is declared by the schema:
// inside `properties` when present, else as a top-level key.
func schemaHasField(schema map[string]any, field string) bool {
	if props, ok := schema["properties"].(map[string]any); ok {
		_, ok := props[field]
		return ok
	}
	_, ok := schema[field]
	return ok
}

type invalidSchemaError struct{ msg string }

func errInvalidSchema(msg string) error { return &invalidSchemaError{msg: msg} }

func (e *invalidSchemaError) Error() string { return e.msg }

// ReprocessMode selects which documents get fresh extract jobs on activate.
type ReprocessMode string

const (
	ReprocessNone        ReprocessMode = "none"
	ReprocessMissingOnly ReprocessMode = "missing_only"
	ReprocessAll         ReprocessMode = "all"
)

// ParseReprocessMode maps the request value (empty = none per spec default)
// to a mode; unknown values are a 422 validation failure.
func ParseReprocessMode(raw string) (ReprocessMode, error) {
	switch ReprocessMode(strings.TrimSpace(raw)) {
	case "", ReprocessNone:
		return ReprocessNone, nil
	case ReprocessMissingOnly:
		return ReprocessMissingOnly, nil
	case ReprocessAll:
		return ReprocessAll, nil
	default:
		return "", kernel.ValidationFailed("invalid reprocess mode", []kernel.FieldError{
			{Field: "reprocess", Code: "enum", Message: "none|missing_only|all"},
		})
	}
}
