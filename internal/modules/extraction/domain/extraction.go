package domain

import (
	"regexp"
	"time"
)

// FieldValue is one extracted field with provenance (openapi FieldValue).
type FieldValue struct {
	Value      any
	Confidence float64
	Status     string // extracted | low_confidence | missing | corrected | confirmed
	Source     *FieldSource
}

// FieldSource is the grounding pointer (openapi FieldSource).
type FieldSource struct {
	PageNo int
	Quote  string
}

// Statuses for extracted fields.
const (
	StatusExtracted    = "extracted"
	StatusLowConf      = "low_confidence"
	StatusMissing      = "missing"
	StatusCorrected    = "corrected"
	StatusConfirmed    = "confirmed"
)

// ValidOutcomes mirrors the openapi Outcome enum.
var ValidOutcomes = []string{"recognized", "rejected", "not_considered", "other"}

// binRe validates the 12-digit BIN (openapi pattern ^[0-9]{12}$).
var binRe = regexp.MustCompile(`^[0-9]{12}$`)

// IsValidBIN reports whether bin is 12 digits.
func IsValidBIN(bin string) bool { return binRe.MatchString(bin) }

// IsValidOutcome reports whether outcome is a known enum value.
func IsValidOutcome(outcome string) bool {
	for _, v := range ValidOutcomes {
		if v == outcome {
			return true
		}
	}
	return false
}

// IsValidDate reports whether s parses as YYYY-MM-DD.
func IsValidDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// MergeChunk picks the winning value across chunked long-doc candidates:
// max confidence among entries with a valid (grounded) quote. Ungrounded
// entries only win when nothing grounded exists. Null values are never
// winners (TC-EXT-02: the model returning null means "absent", not a value;
// surfacing it as extracted would launder a missing field into the registry).
func MergeChunk(cands []FieldValue, grounded []bool) FieldValue {
	best := -1
	for i, c := range cands {
		if i < len(grounded) && !grounded[i] {
			continue
		}
		if c.Value == nil {
			continue
		}
		if best < 0 || c.Confidence > cands[best].Confidence {
			best = i
		}
	}
	if best >= 0 {
		return cands[best]
	}
	best = -1
	for i, c := range cands {
		if c.Value == nil {
			continue
		}
		if best < 0 || c.Confidence > cands[best].Confidence {
			best = i
		}
	}
	if best >= 0 {
		return cands[best]
	}
	return FieldValue{Status: StatusMissing}
}
