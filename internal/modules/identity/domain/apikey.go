package domain

import (
	"crypto/subtle"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

const apiKeyPrefix = "dsk_live_"

// APIKey is a service credential: prefix indexed, secret stored as hash,
// optional per-key scopes + allowed_ips CIDR allowlist.
type APIKey struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Name      string
	Prefix    string
	KeyHash   [32]byte
	Scopes    []string
	AllowedIP []string // CIDR strings; empty = any
	ExpiresAt *time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
	LastUsed  *time.Time
}

// KeyPrefixOf extracts the lookup prefix from a presented key.
func KeyPrefixOf(raw string) string {
	if !strings.HasPrefix(raw, apiKeyPrefix) {
		return ""
	}
	// Prefix = first 12 chars after dsk_live_ (indexed lookup, then constant-time compare).
	rest := strings.TrimPrefix(raw, apiKeyPrefix)
	if len(rest) < 12 {
		return raw
	}
	return apiKeyPrefix + rest[:12]
}

// IsUsable reports whether the key may authenticate right now.
func (k *APIKey) IsUsable(now time.Time) bool {
	if k == nil || k.RevokedAt != nil {
		return false
	}
	if k.ExpiresAt != nil && !now.Before(*k.ExpiresAt) {
		return false
	}
	return true
}

// AllowsIP checks the CIDR allowlist; empty = any IP.
func (k *APIKey) AllowsIP(ip string) bool {
	if len(k.AllowedIP) == 0 {
		return true
	}
	parsed := net.ParseIP(strings.TrimSpace(strings.Split(ip, ":")[0]))
	// Handle "host:port" and bare IPs leniently; unparseable = deny.
	if parsed == nil {
		parsed = net.ParseIP(ip)
	}
	if parsed == nil {
		return false
	}
	for _, cidr := range k.AllowedIP {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		if !strings.Contains(cidr, "/") {
			if cidr == parsed.String() {
				return true
			}
			continue
		}
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			continue
		}
		if network.Contains(parsed) {
			return true
		}
	}
	return false
}

// ConstantTimeEqual compares hashes without leaking prefix timing.
func ConstantTimeEqual(a, b [32]byte) bool {
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// ValidateKeyInput checks create-key input.
func ValidateKeyInput(name string, scopes []string) error {
	var errs []kernel.FieldError
	if strings.TrimSpace(name) == "" {
		errs = append(errs, kernel.FieldError{Field: "name", Code: "required", Message: "name is required"})
	}
	if len(scopes) == 0 {
		errs = append(errs, kernel.FieldError{Field: "scopes", Code: "required", Message: "at least one scope"})
	}
	for _, s := range scopes {
		if !validScope(s) {
			errs = append(errs, kernel.FieldError{Field: "scopes", Code: "enum", Message: "unknown scope " + s})
		}
	}
	if len(errs) > 0 {
		return &kernel.ValidationError{Detail: "invalid api key", Fields: errs}
	}
	return nil
}

func validScope(s string) bool {
	switch s {
	case ScopeDocumentsRead, ScopeDocumentsWrite, ScopeReviewWrite, ScopeCasesRead,
		ScopeExport, ScopeStatsRead, ScopeSchemasWrite, ScopeUsersWrite,
		ScopeAPIKeysWrite, ScopeAuditRead:
		return true
	default:
		return false
	}
}
