package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/google/uuid"
)

// RefreshFamily groups rotation-chain members; reuse of any superseded member
// revokes the whole family (spec TC-SEC-05).
type RefreshFamily struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	RevokedAt *time.Time
}

// RefreshToken is one opaque 256-bit token, stored as SHA-256 hash.
type RefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	FamilyID  uuid.UUID
	TokenHash [32]byte
	ExpiresAt time.Time
	UsedAt    *time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
}

// HashRefreshToken hashes the raw token for storage/lookup.
func HashRefreshToken(raw string) [32]byte {
	return sha256.Sum256([]byte(raw))
}

// HashHex renders the stored hash for SQL bytea comparison.
func HashHex(h [32]byte) string { return hex.EncodeToString(h[:]) }

// IsUsable reports whether the token may be rotated right now.
func (t *RefreshToken) IsUsable(now time.Time) bool {
	if t == nil {
		return false
	}
	if t.RevokedAt != nil || t.UsedAt != nil {
		return false
	}
	return now.Before(t.ExpiresAt)
}
