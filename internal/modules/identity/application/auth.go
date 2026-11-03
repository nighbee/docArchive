package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
)

// MaxFailedLogins locks the account; LockoutTTL matches the spec 15 min.
const (
	MaxFailedLogins = 5
	LockoutTTL      = 15 * time.Minute
)

// AuthService implements login / refresh / logout with brute-force lockout
// and refresh-family rotation (reuse revokes the whole family).
type AuthService struct {
	users    UserStore
	sessions SessionStore
	hasher   PasswordHasher
	issuer   TokenIssuer
	ldap     LDAPClient
	access   time.Duration
	refresh  time.Duration
	now      func() time.Time
}

func NewAuthService(users UserStore, sessions SessionStore, hasher PasswordHasher,
	issuer TokenIssuer, ldap LDAPClient, accessTTL, refreshTTL time.Duration) *AuthService {
	return &AuthService{users: users, sessions: sessions, hasher: hasher,
		issuer: issuer, ldap: ldap, access: accessTTL, refresh: refreshTTL, now: time.Now}
}

// Tokens is the issued session pair.
type Tokens struct {
	AccessToken  string
	ExpiresIn    int64
	RefreshToken string // opaque 256-bit, base64url
	User         *domain.User
	Scopes       []string
}

type LoginInput struct {
	Login    string
	Password string
	Provider string // local | ldap
}

// Login verifies credentials (local argon2id or LDAP bind), enforces lockout,
// and issues an access + refresh pair.
func (s *AuthService) Login(ctx context.Context, in LoginInput) (*Tokens, error) {
	login := domain.NormalizeLogin(in.Login)
	if login == "" || in.Password == "" {
		return nil, domain.ErrInvalidCredentials
	}
	now := s.now()
	user, err := s.users.GetByLogin(ctx, login)
	if err != nil {
		return nil, domain.ErrInvalidCredentials
	}
	if user.Disabled {
		return nil, domain.ErrInvalidCredentials
	}
	if user.IsLocked(now) {
		return nil, kernel.AccountLocked(fmt.Sprintf("account locked until %s", user.LockedUntil.Format(time.RFC3339)))
	}

	provider := in.Provider
	if provider == "" {
		provider = "local"
	}
	switch provider {
	case "local":
		if user.Source != "local" || !s.hasher.Verify(in.Password, user.PasswordHash) {
			return nil, s.recordFailure(ctx, user, now)
		}
	case "ldap":
		if !s.ldap.Enabled() {
			return nil, kernel.BadRequest("ldap provider is disabled")
		}
		display, groups, err := s.ldap.Authenticate(ctx, login, in.Password)
		if err != nil {
			return nil, s.recordFailure(ctx, user, now)
		}
		_ = display
		_ = groups
	default:
		return nil, kernel.BadRequest("provider must be local|ldap")
	}

	if err := s.users.ResetFailed(ctx, user.ID, now); err != nil {
		return nil, err
	}
	user.FailedLogins = 0
	user.LockedUntil = nil
	user.LastLoginAt = &now

	scopes := domain.ScopesForRole(user.Role)
	access, expiresIn, err := s.issuer.IssueAccess(user, scopes, s.access)
	if err != nil {
		return nil, err
	}
	raw, token, err := newRefreshToken(user.ID, now.Add(s.refresh))
	if err != nil {
		return nil, err
	}
	if err := s.sessions.CreateFamily(ctx, user.ID, token); err != nil {
		return nil, err
	}
	return &Tokens{AccessToken: access, ExpiresIn: expiresIn, RefreshToken: raw, User: user, Scopes: scopes}, nil
}

func (s *AuthService) recordFailure(ctx context.Context, user *domain.User, now time.Time) error {
	user.FailedLogins++
	if user.FailedLogins >= MaxFailedLogins {
		locked := now.Add(LockoutTTL)
		if err := s.users.IncrementFailed(ctx, user.ID, &locked); err != nil {
			return err
		}
		return kernel.AccountLocked(fmt.Sprintf("account locked until %s", locked.Format(time.RFC3339)))
	}
	if err := s.users.IncrementFailed(ctx, user.ID, nil); err != nil {
		return err
	}
	return domain.ErrInvalidCredentials
}

// Refresh rotates a refresh token: hash lookup, expiry check, then issue the
// next family member. Reuse of a used token revokes the whole family.
func (s *AuthService) Refresh(ctx context.Context, raw string) (*Tokens, error) {
	now := s.now()
	decoded, ok := decodeRefresh(raw)
	if !ok {
		return nil, domain.ErrRefreshInvalid
	}
	hash := domain.HashRefreshToken(string(decoded))
	stored, err := s.sessions.GetByHash(ctx, hash)
	if err != nil {
		return nil, domain.ErrRefreshInvalid
	}
	if stored.RevokedAt != nil {
		return nil, domain.ErrRefreshInvalid
	}
	if now.After(stored.ExpiresAt) {
		return nil, domain.ErrRefreshInvalid
	}
	if stored.UsedAt != nil {
		// Reuse: the token was already rotated — revoke the family (TC-SEC-05).
		_ = s.sessions.RevokeFamily(ctx, stored.FamilyID, now)
		return nil, kernel.RefreshReused("refresh token reuse detected; family revoked")
	}
	user, err := s.users.GetByID(ctx, stored.UserID)
	if err != nil {
		return nil, domain.ErrRefreshInvalid
	}
	if user.Disabled {
		return nil, domain.ErrRefreshInvalid
	}
	scopes := domain.ScopesForRole(user.Role)
	access, expiresIn, err := s.issuer.IssueAccess(user, scopes, s.access)
	if err != nil {
		return nil, err
	}
	nextRaw, next, err := newRefreshTokenInFamily(user.ID, stored.FamilyID, now.Add(s.refresh))
	if err != nil {
		return nil, err
	}
	if err := s.sessions.Rotate(ctx, stored.ID, next, now); err != nil {
		return nil, err
	}
	return &Tokens{AccessToken: access, ExpiresIn: expiresIn, RefreshToken: nextRaw, User: user, Scopes: scopes}, nil
}

// Logout revokes a single refresh token (idempotent).
func (s *AuthService) Logout(ctx context.Context, raw string) error {
	decoded, ok := decodeRefresh(raw)
	if !ok {
		return nil
	}
	return s.sessions.RevokeToken(ctx, domain.HashRefreshToken(string(decoded)))
}

// Me returns the user or kernel.ErrNotFound when documents:read is missing
// would apply at object layers; here /auth/me only needs authentication.
func (s *AuthService) Me(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return s.users.GetByID(ctx, id)
}

func newRefreshToken(userID uuid.UUID, expires time.Time) (string, domain.RefreshToken, error) {
	return newRefreshTokenInFamily(userID, uuid.New(), expires)
}

func newRefreshTokenInFamily(userID, familyID uuid.UUID, expires time.Time) (string, domain.RefreshToken, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", domain.RefreshToken{}, err
	}
	raw := base64.RawURLEncoding.EncodeToString(entropy[:])
	return raw, domain.RefreshToken{
		ID:        uuid.New(),
		UserID:    userID,
		FamilyID:  familyID,
		TokenHash: domain.HashRefreshToken(raw),
		ExpiresAt: expires,
	}, nil
}

func decodeRefresh(raw string) ([]byte, bool) {
	if raw == "" {
		return nil, false
	}
	// Tokens are base64url 32 bytes; accept raw storage for tests.
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return []byte(raw), true
	}
	return nil, false
}
