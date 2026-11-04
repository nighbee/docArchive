// Package application extra auth tests: Login store-error propagation,
// provider/source mismatch, past-lockout success, fourth-failure counting,
// Refresh happy rotation + guard matrix, Logout revocation and Me.
// Lockout basics (4th ok / 5th locks / locked rejected / disabled /
// unknown / LDAP paths) live in auth_test.go; this file covers the rest
// with the same in-memory fakes (no Docker, no argon2).
package application

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
)

// --- error-injecting stores (embed the fakes, override one method) ---

type errUserStore struct {
	*fakeUserStore
	resetErr error
	incErr   error
}

func (f *errUserStore) ResetFailed(context.Context, uuid.UUID, time.Time) error {
	if f.resetErr != nil {
		return f.resetErr
	}
	return f.fakeUserStore.ResetFailed(context.Background(), uuid.Nil, time.Now())
}

func (f *errUserStore) IncrementFailed(context.Context, uuid.UUID, *time.Time) error {
	if f.incErr != nil {
		return f.incErr
	}
	return f.fakeUserStore.IncrementFailed(context.Background(), uuid.Nil, nil)
}

type errSessionStore struct {
	*fakeSessionStore
	createErr error
}

func (f *errSessionStore) CreateFamily(context.Context, uuid.UUID, domain.RefreshToken) error {
	if f.createErr != nil {
		return f.createErr
	}
	return nil
}

// --- Login: provider/source + store errors ---

func TestLoginLDAPUserViaLocalProviderFails(t *testing.T) {
	ctx := context.Background()
	u := &domain.User{ID: uuid.New(), Login: "op", Role: domain.RoleOperator, Source: "ldap"}
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, true)
	// Empty provider defaults to local; an ldap-sourced user has no local hash.
	if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "x"}); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("want invalid credentials, got %v", err)
	}
	if len(users.inc) != 1 {
		t.Fatalf("failure must be counted, inc = %d", len(users.inc))
	}
}

func TestLoginFourthFailureNoLock(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	u.FailedLogins = 3
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, false)
	if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "wrong"}); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("4th failure must be invalid credentials, got %v", err)
	}
	if users.incLock[u.ID] != nil {
		t.Fatal("4th failure must not lock")
	}
}

func TestLoginPastLockoutSucceeds(t *testing.T) {
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	u := localUser("op")
	u.LockedUntil = &past // expired lock no longer blocks
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, true)
	got, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"})
	if err != nil {
		t.Fatalf("expired lockout must not block: %v", err)
	}
	if got.User == nil {
		t.Fatal("want authenticated user")
	}
}

func TestLoginStoreErrorPropagation(t *testing.T) {
	ctx := context.Background()
	t.Run("ResetFailed error surfaces", func(t *testing.T) {
		boom := errors.New("users down")
		u := localUser("op")
		users := &errUserStore{fakeUserStore: &fakeUserStore{
			byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u},
		}, resetErr: boom}
		svc := NewAuthService(users, &fakeSessionStore{}, &fakeHasher{ok: true},
			&fakeIssuer{token: "a"}, &fakeLDAP{}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"}); !errors.Is(err, boom) {
			t.Fatalf("want %v, got %v", boom, err)
		}
	})
	t.Run("IncrementFailed error surfaces", func(t *testing.T) {
		boom := errors.New("users down")
		u := localUser("op")
		users := &errUserStore{fakeUserStore: &fakeUserStore{
			byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u},
		}, incErr: boom}
		svc := NewAuthService(users, &fakeSessionStore{}, &fakeHasher{},
			&fakeIssuer{token: "a"}, &fakeLDAP{}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "wrong"}); !errors.Is(err, boom) {
			t.Fatalf("want %v, got %v", boom, err)
		}
	})
	t.Run("CreateFamily error surfaces", func(t *testing.T) {
		boom := errors.New("sessions down")
		u := localUser("op")
		users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
		sess := &errSessionStore{fakeSessionStore: &fakeSessionStore{}, createErr: boom}
		svc := NewAuthService(users, sess, &fakeHasher{ok: true},
			&fakeIssuer{token: "a"}, &fakeLDAP{}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"}); !errors.Is(err, boom) {
			t.Fatalf("want %v, got %v", boom, err)
		}
	})
	t.Run("IssueAccess error surfaces", func(t *testing.T) {
		boom := errors.New("issuer down")
		u := localUser("op")
		users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
		svc := NewAuthService(users, &fakeSessionStore{}, &fakeHasher{ok: true},
			&fakeIssuer{err: boom}, &fakeLDAP{}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"}); !errors.Is(err, boom) {
			t.Fatalf("want %v, got %v", boom, err)
		}
	})
}

// --- Refresh ---

func wellFormedRaw(seed byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func refreshHarness() (*AuthService, *fakeUserStore, *fakeSessionStore, *domain.User) {
	u := localUser("op")
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	sess := &fakeSessionStore{}
	svc := NewAuthService(users, sess, &fakeHasher{ok: true},
		&fakeIssuer{token: "a"}, &fakeLDAP{}, time.Hour, 24*time.Hour)
	return svc, users, sess, u
}

func storeRefresh(t *testing.T, sess *fakeSessionStore, u *domain.User, raw string, mutate func(*domain.RefreshToken)) {
	t.Helper()
	hash := domain.HashRefreshToken(raw)
	stored := &domain.RefreshToken{
		ID: uuid.New(), UserID: u.ID, FamilyID: uuid.New(),
		TokenHash: hash, ExpiresAt: time.Now().Add(time.Hour),
	}
	if mutate != nil {
		mutate(stored)
	}
	if sess.byHash == nil {
		sess.byHash = map[[32]byte]*domain.RefreshToken{}
	}
	cp := *stored
	sess.byHash[hash] = &cp
}

func TestRefreshHappyRotation(t *testing.T) {
	ctx := context.Background()
	svc, _, sess, u := refreshHarness()
	raw := wellFormedRaw(1)
	storeRefresh(t, sess, u, raw, nil)

	got, err := svc.Refresh(ctx, raw)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got.RefreshToken == "" || got.RefreshToken == raw {
		t.Fatal("rotation must issue a fresh refresh token")
	}
	if got.AccessToken == "" || got.User.ID != u.ID {
		t.Fatalf("pair incomplete: %+v", got)
	}
	if len(sess.rotated) != 1 {
		t.Fatalf("Rotate calls = %d, want 1", len(sess.rotated))
	}
	// Old token marked used; new token stored by hash.
	old := sess.byHash[domain.HashRefreshToken(raw)]
	if old == nil || old.UsedAt == nil {
		t.Fatal("old token must be marked used")
	}
	if _, ok := sess.byHash[domain.HashRefreshToken(got.RefreshToken)]; !ok {
		t.Fatal("next token must be stored by hash")
	}
}

func TestRefreshGuardMatrix(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name  string
		setup func(t *testing.T, svc *AuthService, sess *fakeSessionStore, u *domain.User) string
	}{
		{name: "unknown well-formed token", setup: func(t *testing.T, _ *AuthService, _ *fakeSessionStore, _ *domain.User) string {
			return wellFormedRaw(9)
		}},
		{name: "revoked token", setup: func(t *testing.T, _ *AuthService, sess *fakeSessionStore, u *domain.User) string {
			raw := wellFormedRaw(2)
			at := time.Now()
			storeRefresh(t, sess, u, raw, func(rt *domain.RefreshToken) { rt.RevokedAt = &at })
			return raw
		}},
		{name: "expired token", setup: func(t *testing.T, _ *AuthService, sess *fakeSessionStore, u *domain.User) string {
			raw := wellFormedRaw(3)
			storeRefresh(t, sess, u, raw, func(rt *domain.RefreshToken) { rt.ExpiresAt = time.Now().Add(-time.Hour) })
			return raw
		}},
		{name: "disabled user", setup: func(t *testing.T, _ *AuthService, sess *fakeSessionStore, u *domain.User) string {
			u.Disabled = true
			raw := wellFormedRaw(4)
			storeRefresh(t, sess, u, raw, nil)
			return raw
		}},
		{name: "missing user", setup: func(t *testing.T, _ *AuthService, sess *fakeSessionStore, u *domain.User) string {
			raw := wellFormedRaw(5)
			ghost := &domain.User{ID: uuid.New()}
			storeRefresh(t, sess, ghost, raw, nil)
			return raw
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, sess, u := refreshHarness()
			raw := tt.setup(t, svc, sess, u)
			if _, err := svc.Refresh(ctx, raw); !errors.Is(err, domain.ErrRefreshInvalid) {
				t.Fatalf("want refresh_invalid, got %v", err)
			}
		})
	}
}

// --- Logout / Me ---

func TestLogoutValidTokenRevokes(t *testing.T) {
	ctx := context.Background()
	svc, _, sess := authHarness(&fakeUserStore{}, true)
	raw := wellFormedRaw(7)
	if err := svc.Logout(ctx, raw); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if len(sess.revTok) != 1 || sess.revTok[0] != domain.HashRefreshToken(raw) {
		t.Fatalf("must revoke by token hash, got %v", sess.revTok)
	}
}

func TestMeLookup(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	users := &fakeUserStore{byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, true)
	got, err := svc.Me(ctx, u.ID)
	if err != nil {
		t.Fatalf("Me: %v", err)
	}
	if got.ID != u.ID {
		t.Fatalf("Me = %v, want %v", got.ID, u.ID)
	}
	if _, err := svc.Me(ctx, uuid.New()); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("unknown user must be not found, got %v", err)
	}
}
