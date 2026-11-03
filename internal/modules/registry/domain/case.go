// Package domain holds the registry entities: cases (appeals), linking
// documents to cases, search and export. It must not import any other layer
// or infrastructure library.
package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// defaultRequiredFields is the completeness denominator when no active
// extraction schema declares its own list: applicant, counterparty,
// contract_date, outcome (plan §11.1).
var defaultRequiredFields = []string{"applicant", "counterparty", "contract_date", "outcome"}

// Organization is a registry party (applicant/counterparty).
type Organization struct {
	Name string  `json:"name"`
	BIN  *string `json:"bin,omitempty"`
}

// Contract identifies the disputed agreement.
type Contract struct {
	Number  string  `json:"number"`
	Date    *string `json:"date,omitempty"`
	Subject string  `json:"subject"`
}

// FieldProvenance is one case field with its source document.
type FieldProvenance struct {
	Value            any             `json:"value"`
	SourceDocumentID *uuid.UUID      `json:"source_document_id,omitempty"`
	PageNo           *int            `json:"page_no,omitempty"`
	Status           string          `json:"status"`
}

// Case is the registry row with denormalized extraction data.
type Case struct {
	ID              uuid.UUID
	CaseNumber      string
	FiledAt         *time.Time
	Applicant       *Organization
	Counterparty    *Organization
	Contract        Contract
	Circumstance    string
	Outcome         string
	HasMissing      bool
	Version         int
	UpdatedAt       time.Time
	Fields          map[string]FieldProvenance
	DocumentsCount  int
	Documents       []CaseDocument
	RequiredFields  []string
}

// CaseDocument is a lightweight linked document for GET /cases/{id}.
type CaseDocument struct {
	ID                uuid.UUID
	BatchID           uuid.UUID
	CaseID            *uuid.UUID
	Title             string
	DocType           string
	Status            string
	PageCount         int
	OverallConfidence *float64
	CreatedAt         time.Time
}

// RequiredList returns the schema's required fields, or the 4-field default.
func (c *Case) RequiredList() []string {
	if len(c.RequiredFields) > 0 {
		return c.RequiredFields
	}
	return defaultRequiredFields
}

// DefaultRequiredFields exposes the fallback denominator for tests.
func DefaultRequiredFields() []string {
	out := make([]string, len(defaultRequiredFields))
	copy(out, defaultRequiredFields)
	return out
}

// filled reports whether a case-level slot has a value in the legacy columns.
// Manual PATCH writes go through the fields JSONB alongside these columns;
// both count toward completeness.
func (c *Case) filled(name string, manual map[string]any) bool {
	if manual != nil {
		if v, ok := manual[name]; ok && !isEmptyValue(v) {
			return true
		}
	}
	switch name {
	case "applicant":
		return c.Applicant != nil && strings.TrimSpace(c.Applicant.Name) != ""
	case "counterparty":
		return c.Counterparty != nil && strings.TrimSpace(c.Counterparty.Name) != ""
	case "contract_date":
		return c.Contract.Date != nil && strings.TrimSpace(*c.Contract.Date) != ""
	case "contract_no", "contract_number":
		return strings.TrimSpace(c.Contract.Number) != ""
	case "contract_subject":
		return strings.TrimSpace(c.Contract.Subject) != ""
	case "outcome":
		return strings.TrimSpace(c.Outcome) != ""
	case "circumstance":
		return strings.TrimSpace(c.Circumstance) != ""
	default:
		if c.Fields != nil {
			if fv, ok := c.Fields[name]; ok && !isEmptyValue(fv.Value) && fv.Status != "missing" {
				return true
			}
		}
		return false
	}
}

// Completeness is filled required fields / total required fields.
func (c *Case) Completeness(manual map[string]any) float64 {
	req := c.RequiredList()
	if len(req) == 0 {
		return 1
	}
	filled := 0
	for _, name := range req {
		if c.filled(name, manual) {
			filled++
		}
	}
	return float64(filled) / float64(len(req))
}

// CompletenessOf is the pure helper used by table tests.
func CompletenessOf(filled, total int) float64 {
	if total <= 0 {
		return 1
	}
	if filled < 0 {
		filled = 0
	}
	if filled > total {
		filled = total
	}
	return float64(filled) / float64(total)
}

func isEmptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	default:
		return false
	}
}

// ValidatePatchValue is the minimal per-value check for manual case
// corrections; mirrors review.ValidateFieldValue without importing it
// (modules never import each other).
// TODO(B3): unify field validators in a shared kernel/fields helper.
func ValidatePatchValue(field string, value any) error {
	return validateField(field, value)
}

func validateField(field string, value any) error {
	name := strings.ToLower(strings.TrimSpace(field))
	s, _ := value.(string)
	switch {
	case strings.Contains(name, "bin"):
		if s == "" {
			return fieldErr(field, "BIN is required")
		}
		if len(s) != 12 || !allDigits(s) {
			return fieldErr(field, "BIN must be 12 digits")
		}
		return nil
	case strings.Contains(name, "date") || strings.Contains(name, "filed_at"):
		if s == "" {
			return fieldErr(field, "date is required")
		}
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(s)); err != nil {
			return fieldErr(field, "want ISO date YYYY-MM-DD")
		}
		return nil
	case name == "outcome":
		switch strings.TrimSpace(s) {
		case "recognized", "rejected", "not_considered", "other", "":
			return nil
		default:
			return fieldErr(field, "unknown outcome")
		}
	default:
		return nil
	}
}

func fieldErr(field, msg string) error {
	return &kernel.ValidationError{Detail: "invalid field value",
		Fields: []kernel.FieldError{{Field: field, Code: "invalid", Message: msg}}}
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ETag derives the case validator from updated_at (+version per plan §4.4).
// Documented here: the version alone would collide across rows on clock
// skew, so we hash (updated_at nanos, version) into a short opaque tag.
func (c *Case) ETag() string {
	return FormatCaseETag(c.UpdatedAt, c.Version)
}

// FormatCaseETag builds the quoted ETag for a case row.
func FormatCaseETag(updatedAt time.Time, version int) string {
	return kernel.FormatVersion(etagVersion(updatedAt, version))
}

func etagVersion(updatedAt time.Time, version int) int {
	n := int(updatedAt.UnixNano()%900000) + 100000 + version*1000003
	if n < 1 {
		n = 1
	}
	return n%1000000 + 1
}

// SearchScope is the ?scope= value of GET /search.
type SearchScope string

const (
	ScopeCases SearchScope = "cases"
	ScopePages SearchScope = "pages"
	ScopeAll   SearchScope = "all"
)

// IsPhrase reports whether the raw query is a quoted phrase ("...").
// Phrased queries use phraseto_tsquery; everything else uses plainto_tsquery.
func IsPhrase(q string) bool {
	t := strings.TrimSpace(q)
	return len(t) >= 2 && strings.HasPrefix(t, `"`) && strings.HasSuffix(t, `"`)
}

// PhraseBody strips the surrounding quotes of a phrase query.
func PhraseBody(q string) string {
	t := strings.TrimSpace(q)
	if IsPhrase(t) {
		return strings.TrimSpace(t[1 : len(t)-1])
	}
	return t
}

// GuardCell prefixes spreadsheet cells starting with =+-@ with a single
// quote so Excel/LibreOffice never evaluate them as formulas (TC-EXP-02).
func GuardCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@':
		return "'" + s
	default:
		return s
	}
}
