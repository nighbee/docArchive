// Package domain holds the extraction entities, value objects and business rules: document classification, LLM prompts, field extraction and JSON Schema validation. It must not import any other layer or infrastructure library.
package domain

import (
	"strings"
	"unicode"
)

// ValidDocTypes mirrors openapi DocType enum; classify must emit one of these.
var ValidDocTypes = []string{"contract", "application", "conclusion", "correspondence", "other"}

// IsValidDocType reports whether docType is a known enum value.
func IsValidDocType(docType string) bool {
	for _, v := range ValidDocTypes {
		if v == docType {
			return true
		}
	}
	return false
}

// NormalizeQuote collapses whitespace, unifies quotes («»""'' to "),
// and case-folds for names. Shared with the future eval harness: quote
// grounding compares normalized LLM quotes against normalized OCR text.
func NormalizeQuote(s string) string {
	var sb strings.Builder
	prevSpace := true // trim leading
	for _, r := range s {
		switch {
		case r == '«' || r == '»' || r == '"' || r == '\'' || r == '`' ||
			r == '“' || r == '”' || r == '‘' || r == '’':
			sb.WriteByte('"')
			prevSpace = false
		case unicode.IsSpace(r):
			if !prevSpace {
				sb.WriteByte(' ')
				prevSpace = true
			}
		default:
			sb.WriteRune(unicode.ToLower(r))
			prevSpace = false
		}
	}
	out := sb.String()
	return strings.TrimRight(out, " ")
}

// QuoteGrounded reports whether the normalized quote is a substring of the
// normalized haystack (concatenated OCR text). Empty quotes never ground.
func QuoteGrounded(quote, haystack string) bool {
	q := NormalizeQuote(quote)
	if q == "" {
		return false
	}
	return strings.Contains(NormalizeQuote(haystack), q)
}
