package kernel

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Opaque cursor: base64url(created_at RFC3339Nano + "|" + id).
// Handlers never expose raw offsets; all list queries use keyset pagination
// WHERE (created_at, id) < (cursor) to avoid drift on concurrent inserts.

type cursorPayload struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

// EncodeCursor builds an opaque cursor from a row timestamp and id.
func EncodeCursor(at time.Time, id string) string {
	body, err := json.Marshal(cursorPayload{At: at.UTC(), ID: id})
	if err != nil {
		// JSON of two scalar fields cannot fail; fall back to a plain join.
		body = []byte(at.UTC().Format(time.RFC3339Nano) + "|" + id)
	}
	return base64.RawURLEncoding.EncodeToString(body)
}

// DecodedCursor is the parsed position a keyset query resumes from.
type DecodedCursor struct {
	At time.Time
	ID string
}

// DecodeCursor parses an opaque cursor. Empty input means "first page".
func DecodeCursor(cursor string) (DecodedCursor, error) {
	if cursor == "" {
		return DecodedCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return DecodedCursor{}, fmt.Errorf("%w: malformed cursor: %v", ErrBadRequest, err)
	}
	var p cursorPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		// Back-compat: "RFC3339Nano|id" plain form.
		parts := strings.SplitN(string(raw), "|", 2)
		if len(parts) != 2 {
			return DecodedCursor{}, fmt.Errorf("%w: malformed cursor", ErrBadRequest)
		}
		at, err := time.Parse(time.RFC3339Nano, parts[0])
		if err != nil {
			return DecodedCursor{}, fmt.Errorf("%w: malformed cursor time: %v", ErrBadRequest, err)
		}
		return DecodedCursor{At: at, ID: parts[1]}, nil
	}
	if p.ID == "" || p.At.IsZero() {
		return DecodedCursor{}, fmt.Errorf("%w: malformed cursor", ErrBadRequest)
	}
	return DecodedCursor{At: p.At, ID: p.ID}, nil
}

// KeysetFragment returns the SQL fragment + args for keyset pagination over
// (created_at, id). Pass the decoded cursor and the next bind index:
// e.g. "AND (created_at, id) < ($3, $4)" with args appended.
func KeysetFragment(cur DecodedCursor, startIdx int) (string, []any) {
	if cur.ID == "" || cur.At.IsZero() {
		return "", nil
	}
	return fmt.Sprintf("AND (created_at, id) < ($%d, $%d)", startIdx, startIdx+1),
		[]any{cur.At, cur.ID}
}

// ParseLimit validates the ?limit= query value: 1..200, default 50.
// Invalid values are a 400 bad_request (not silently clamped) so clients
// notice contract drift; ClampLimit remains for internal defensive use.
func ParseLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultPageLimit, nil
	}
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(raw), "%d", &n); err != nil {
		return 0, BadRequest("limit must be an integer 1..200")
	}
	// Reject trailing garbage ("10x", "10.5").
	trimmed := strings.TrimSpace(raw)
	if fmt.Sprintf("%d", n) != trimmed {
		return 0, BadRequest("limit must be an integer 1..200")
	}
	if n < 1 || n > MaxPageLimit {
		return 0, BadRequest("limit must be between 1 and 200")
	}
	return n, nil
}
