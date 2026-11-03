// Package application holds identity use cases: login, refresh rotation,
// users and API keys. It depends on domain + kernel only; ports are
// implemented in infrastructure.
package application

import (
	"context"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/identity/domain"
)

// UserStore persists users.
type UserStore interface {
	GetByLogin(ctx context.Context, login string) (*domain.User, error)
	GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error)
	Create(ctx context.Context, u *domain.User, passwordHash string) error
	Update(ctx context.Context, u *domain.User) error
	List(ctx context.Context, limit int, cursor string) ([]domain.User, string, error)
	IncrementFailed(ctx context.Context, id uuid.UUID, lockedUntil *time.Time) error
	ResetFailed(ctx context.Context, id uuid.UUID, at time.Time) error
}

// SessionStore persists refresh token chains.
type SessionStore interface {
	CreateFamily(ctx context.Context, userID uuid.UUID, token domain.RefreshToken) error
	GetByHash(ctx context.Context, hash [32]byte) (*domain.RefreshToken, error)
	MarkUsed(ctx context.Context, id uuid.UUID, at time.Time) error
	Rotate(ctx context.Context, oldID uuid.UUID, next domain.RefreshToken, at time.Time) error
	RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error
	RevokeToken(ctx context.Context, hash [32]byte) error
}

// APIKeyStore persists service credentials.
type APIKeyStore interface {
	Create(ctx context.Context, k *domain.APIKey) error
	GetByPrefix(ctx context.Context, prefix string) ([]domain.APIKey, error)
	Revoke(ctx context.Context, id uuid.UUID, at time.Time) error
	TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error
}

// PasswordHasher wraps argon2id; LDAP binds bypass it.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, hash string) bool
}

// TokenIssuer mints/verifies EdDSA access tokens.
type TokenIssuer interface {
	IssueAccess(user *domain.User, scopes []string, ttl time.Duration) (token string, expiresIn int64, err error)
	VerifyAccess(token string) (userID uuid.UUID, role domain.Role, scopes []string, err error)
}

// LDAPClient binds + searches the directory. DisabledByDefault returns a
// stub error unless LDAP.Enabled; real bind only when enabled.
type LDAPClient interface {
	Authenticate(ctx context.Context, login, password string) (displayName string, groups []string, err error)
	Enabled() bool
	RoleForGroups(groups []string) domain.Role
}
