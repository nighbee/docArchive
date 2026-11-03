// Package domain holds the review entities, value objects and business rules:
// the human review queue: claiming, correcting and approving extractions.
// It must not import any other layer or infrastructure library.
package domain

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// LeaseDuration is how long a claim stays with an operator before it lapses
// back to the open queue (lazy expiry on list/claim + scheduler sweep).
const LeaseDuration = 30 * time.Minute

// Status is the API status of a review task. The database used `approved`
// before migration 00003 renamed it to `done`; NormalizeStatus maps the
// legacy value defensively so old rows still read correctly.
type Status string

const (
	StatusOpen    Status = "open"
	StatusClaimed Status = "claimed"
	StatusDone    Status = "done"
	// statusApprovedLegacy is the pre-00003 DB value, kept for reads only.
	statusApprovedLegacy Status = "approved"
)

// NormalizeStatus maps legacy DB values to API values: approved -> done.
func NormalizeStatus(s string) Status {
	if Status(s) == statusApprovedLegacy {
		return StatusDone
	}
	return Status(s)
}

// DBValue renders the status for writes (always the post-00003 spelling).
func (s Status) DBValue() string { return string(NormalizeStatus(string(s))) }

// Task is one human-review item for an extraction.
type Task struct {
	ID                uuid.UUID
	ExtractionID      uuid.UUID
	DocumentID        uuid.UUID
	BatchID           *uuid.UUID
	Reasons           []string
	Status            Status
	AssigneeID        *uuid.UUID
	ClaimedAt         *time.Time
	LeaseExpiresAt    *time.Time
	OverallConfidence *float64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// IsLeaseExpired reports whether a claimed task lapsed back to open.
// A claimed task without any lease timestamp is treated as expired
// (defensive: it can only come from a pre-lease row).
func (t *Task) IsLeaseExpired(now time.Time) bool {
	if t.Status != StatusClaimed {
		return false
	}
	if t.LeaseExpiresAt != nil {
		return !now.Before(*t.LeaseExpiresAt)
	}
	if t.ClaimedAt != nil {
		return !now.Before(t.ClaimedAt.Add(LeaseDuration))
	}
	return true
}

// Claim assigns an open task to a user, or extends the lease when the owner
// re-claims. A second claimer gets TaskAlreadyClaimed; a finished task
// cannot be claimed again.
func (t *Task) Claim(userID uuid.UUID, now time.Time) error {
	switch NormalizeStatus(string(t.Status)) {
	case StatusOpen:
		t.Status = StatusClaimed
		t.AssigneeID = &userID
		t.ClaimedAt = &now
		lease := now.Add(LeaseDuration)
		t.LeaseExpiresAt = &lease
		t.UpdatedAt = now
		return nil
	case StatusClaimed:
		if t.AssigneeID != nil && *t.AssigneeID == userID {
			lease := now.Add(LeaseDuration)
			t.LeaseExpiresAt = &lease
			t.UpdatedAt = now
			return nil
		}
		return kernel.TaskAlreadyClaimed("task already claimed", map[string]any{"assignee_id": assigneeOf(t)})
	case StatusDone:
		return kernel.InvalidState("task is already done")
	default:
		return kernel.InvalidState(fmt.Sprintf("cannot claim task in status %q", t.Status))
	}
}

// Release returns a claimed task to the open queue.
func (t *Task) Release(now time.Time) {
	t.Status = StatusOpen
	t.AssigneeID = nil
	t.ClaimedAt = nil
	t.LeaseExpiresAt = nil
	t.UpdatedAt = now
}

func assigneeOf(t *Task) any {
	if t.AssigneeID == nil {
		return nil
	}
	return t.AssigneeID.String()
}

// Counts is the queue header for GET /review-tasks.
type Counts struct {
	Open    int `json:"open"`
	Claimed int `json:"claimed"`
}

// FieldCorrection is one audited field change on an extraction.
type FieldCorrection struct {
	Field    string
	OldValue any
	NewValue any
	UserID   uuid.UUID
}

// ExtractionSnapshot is the review-owned read of an extraction row
// (review never imports the extraction module; it reads the table directly).
type ExtractionSnapshot struct {
	ID             uuid.UUID
	DocumentID     uuid.UUID
	CaseID         *uuid.UUID
	SchemaID       uuid.UUID
	Fields         map[string]FieldValue
	Status         string
	Version        int
	RequiredFields []string
}

// FieldValue mirrors the openapi FieldValue shape.
type FieldValue struct {
	Value      any
	Confidence float64
	Status     string
	Source     map[string]any
}

// MissingRequired returns the required fields that are still missing
// (absent or status missing/empty), minus the operator-accepted missing_ok.
func (e *ExtractionSnapshot) MissingRequired(missingOK []string) []string {
	allowed := map[string]bool{}
	for _, f := range missingOK {
		allowed[strings.TrimSpace(f)] = true
	}
	var out []string
	for _, req := range e.RequiredFields {
		fv, ok := e.Fields[req]
		if !ok || fv.Status == "missing" || fv.Value == nil || fv.Value == "" {
			if !allowed[req] {
				out = append(out, req)
			}
		}
	}
	return out
}

// ValidateFieldValue is the minimal per-value check for manual corrections.
// Full JSON-Schema + quote-grounding validation lives in the extraction
// worker (B3); this keeps obviously bad values out of the review path.
// TODO(B3): unify with internal/modules/extraction validators once they land.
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
	case strings.Contains(name, "date"):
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
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// listCursor is the opaque pagination position for the confidence-ordered
// review list: ORDER BY COALESCE(overall_confidence,2), id.
type listCursor struct {
	Confidence float64 `json:"c"`
	ID         string  `json:"id"`
}

// EncodeListCursor builds the opaque cursor from the last row of a page.
// NULL confidence sorts last, so nil is encoded as 2 (above the 0..1 range).
func EncodeListCursor(conf *float64, id uuid.UUID) string {
	c := 2.0
	if conf != nil {
		c = *conf
	}
	body, _ := json.Marshal(listCursor{Confidence: c, ID: id.String()})
	return base64.RawURLEncoding.EncodeToString(body)
}

// DecodeListCursor parses the cursor; empty input means "first page".
func DecodeListCursor(s string) (float64, uuid.UUID, error) {
	if strings.TrimSpace(s) == "" {
		return 0, uuid.Nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return 0, uuid.Nil, kernel.BadRequest("malformed cursor")
	}
	var cur listCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return 0, uuid.Nil, kernel.BadRequest("malformed cursor")
	}
	id, err := uuid.Parse(cur.ID)
	if err != nil || id == uuid.Nil {
		return 0, uuid.Nil, kernel.BadRequest("malformed cursor")
	}
	return cur.Confidence, id, nil
}
