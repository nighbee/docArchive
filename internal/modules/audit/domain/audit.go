// Package domain holds the audit entities: the append-only audit log.
// It depends on stdlib + kernel only.
package domain

import (
	"time"

	"github.com/google/uuid"
)

// Entry is one audit row. Diff carries field names + old/new values only —
// never document text or file bytes (spec §13.1).
type Entry struct {
	ID         int64
	At         time.Time
	ActorID    *uuid.UUID
	ActorLogin string
	Action     string
	Entity     string
	EntityID   string
	Diff       map[string]any
	IP         string
}

// Filter scopes the audit-log list query.
type Filter struct {
	ActorID  *uuid.UUID
	Action   string
	Entity   string
	EntityID string
	From     *time.Time
	To       *time.Time
	Limit    int
	Cursor   DecodedCursor
}

// DecodedCursor resumes keyset pagination over (at, id).
type DecodedCursor struct {
	At time.Time
	ID int64
}
