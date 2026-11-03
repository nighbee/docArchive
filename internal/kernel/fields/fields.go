// Package kernel/fields is the shared field-value validation used by review
// corrections, registry patches and (via the same rules) extraction grounding
// checks. One implementation: BIN (12 digits), ISO dates (YYYY-MM-DD),
// outcome enum. Modules delegate here instead of duplicating validators.
package fields

import (
	"fmt"
	"strings"
	"time"
)

// ValidateFieldValue checks one manual-correction value.
func ValidateFieldValue(field string, value any) error {
	name := strings.ToLower(strings.TrimSpace(field))
	s, _ := value.(string)
	switch {
	case strings.Contains(name, "bin"):
		if s == "" {
			return fmt.Errorf("field %q: BIN is required", field)
		}
		if len(s) != 12 || !allDigits(s) {
			return fmt.Errorf("field %q: BIN must be 12 digits", field)
		}
		return nil
	case strings.Contains(name, "date") || strings.Contains(name, "filed_at"):
		if s == "" {
			return fmt.Errorf("field %q: date is required", field)
		}
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(s)); err != nil {
			return fmt.Errorf("field %q: want ISO date YYYY-MM-DD", field)
		}
		return nil
	case name == "outcome":
		switch strings.TrimSpace(s) {
		case "recognized", "rejected", "not_considered", "other":
			return nil
		default:
			return fmt.Errorf("field %q: unknown outcome %q", field, s)
		}
	default:
		return nil
	}
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
