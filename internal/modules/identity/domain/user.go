// Package domain holds the identity entities, value objects and business rules:
// users, roles, sessions, API keys and LDAP. It depends on stdlib + kernel only.
package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// Role is the caller's RBAC role. Service accounts are users rows with role service.
type Role string

const (
	RoleOperator Role = "operator"
	RoleAnalyst  Role = "analyst"
	RoleManager  Role = "manager"
	RoleAdmin    Role = "admin"
	RoleService  Role = "service"
)

// Scopes from the spec RBAC matrix.
const (
	ScopeDocumentsRead  = "documents:read"
	ScopeDocumentsWrite = "documents:write"
	ScopeReviewWrite    = "review:write"
	ScopeCasesRead      = "cases:read"
	ScopeExport         = "export"
	ScopeStatsRead      = "stats:read"
	ScopeSchemasWrite   = "schemas:write"
	ScopeUsersWrite     = "users:write"
	ScopeAPIKeysWrite   = "apikeys:write"
	ScopeAuditRead      = "audit:read"
)

// roleScopes is the spec matrix:
// operator{documents:write,documents:read,review:write,cases:read},
// analyst{documents:read,cases:read,export,stats:read},
// manager{cases:read,export,stats:read,audit:read},
// admin{schemas:write,users:write,apikeys:write,audit:read,stats:read} + per-key service.
var roleScopes = map[Role][]string{
	RoleOperator: {ScopeDocumentsWrite, ScopeDocumentsRead, ScopeReviewWrite, ScopeCasesRead},
	RoleAnalyst:  {ScopeDocumentsRead, ScopeCasesRead, ScopeExport, ScopeStatsRead},
	RoleManager:  {ScopeCasesRead, ScopeExport, ScopeStatsRead, ScopeAuditRead},
	RoleAdmin:    {ScopeSchemasWrite, ScopeUsersWrite, ScopeAPIKeysWrite, ScopeAuditRead, ScopeStatsRead},
	RoleService:  {},
}

// ScopesForRole returns the static scopes for a role (service gets per-key scopes).
func ScopesForRole(r Role) []string {
	s, ok := roleScopes[r]
	if !ok {
		return nil
	}
	out := make([]string, len(s))
	copy(out, s)
	return out
}

// ValidRole reports whether r is a known role.
func ValidRole(r Role) bool {
	_, ok := roleScopes[r]
	return ok
}

// User is an identity row: local, LDAP or service account.
type User struct {
	ID           uuid.UUID
	Login        string
	DisplayName  string
	Role         Role
	Source       string // local | ldap
	PasswordHash string // argon2id PHC; empty for ldap/service
	FailedLogins int
	LockedUntil  *time.Time
	Disabled     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastLoginAt  *time.Time
}

// NormalizeLogin trims and lowercases a login for lookup.
func NormalizeLogin(login string) string {
	return strings.ToLower(strings.TrimSpace(login))
}

// Can reports whether the user's role grants a scope.
// Service accounts carry per-key scopes; pass them via extra.
func (u *User) Can(scope string, extra ...string) bool {
	for _, s := range ScopesForRole(u.Role) {
		if s == scope {
			return true
		}
	}
	for _, s := range extra {
		if s == scope {
			return true
		}
	}
	return false
}

// IsLocked reports whether the account is currently locked.
func (u *User) IsLocked(now time.Time) bool {
	return u.LockedUntil != nil && now.Before(*u.LockedUntil)
}

// ValidateForCreate checks a new user row (temp password returned once by app layer).
func ValidateForCreate(login, displayName string, role Role, source string) error {
	var errs []kernel.FieldError
	if NormalizeLogin(login) == "" {
		errs = append(errs, kernel.FieldError{Field: "login", Code: "required", Message: "login is required"})
	}
	if strings.TrimSpace(displayName) == "" {
		errs = append(errs, kernel.FieldError{Field: "full_name", Code: "required", Message: "full_name is required"})
	}
	if !ValidRole(role) {
		errs = append(errs, kernel.FieldError{Field: "role", Code: "enum", Message: "operator|analyst|manager|admin|service"})
	}
	if source != "local" && source != "ldap" {
		errs = append(errs, kernel.FieldError{Field: "provider", Code: "enum", Message: "local|ldap"})
	}
	if len(errs) > 0 {
		return &kernel.ValidationError{Detail: "invalid user", Fields: errs}
	}
	return nil
}
