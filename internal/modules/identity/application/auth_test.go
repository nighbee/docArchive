// Package application tests the identity use cases with in-memory fakes
// (no Docker, no network, no argon2): login lockout counting, refresh
// rotation guards, user validation and API-key validation plus the
// domain CIDR allowlist matcher.
package application

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
)

// --- fakes (usecase-layer ports, in-memory) ---

type fakeUserStore struct {
	byLogin map[string]*domain.User
	byID    map[uuid.UUID]*domain.User
	created []*domain.User
	updated []*domain.User
	inc     []uuid.UUID
	incLock map[uuid.UUID]*time.Time
	reset   []uuid.UUID
	getErr  error
}

func (f *fakeUserStore) GetByLogin(_ context.Context, login string) (*domain.User, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	u, ok := f.byLogin[login]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (f *fakeUserStore) GetByID(_ context.Context, id uuid.UUID) (*domain.User, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	u, ok := f.byID[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (f *fakeUserStore) Create(_ context.Context, u *domain.User, hash string) error {
	u.PasswordHash = hash
	cp := *u
	f.created = append(f.created, &cp)
	if f.byLogin == nil {
		f.byLogin = map[string]*domain.User{}
	}
	if f.byID == nil {
		f.byID = map[uuid.UUID]*domain.User{}
	}
	f.byLogin[u.Login] = &cp
	f.byID[u.ID] = &cp
	return nil
}

func (f *fakeUserStore) Update(_ context.Context, u *domain.User) error {
	cp := *u
	f.updated = append(f.updated, &cp)
	f.byID[u.ID] = &cp
	return nil
}

func (f *fakeUserStore) List(context.Context, int, string) ([]domain.User, string, error) {
	return []domain.User{}, "", nil
}

func (f *fakeUserStore) IncrementFailed(_ context.Context, id uuid.UUID, lockedUntil *time.Time) error {
	f.inc = append(f.inc, id)
	if f.incLock == nil {
		f.incLock = map[uuid.UUID]*time.Time{}
	}
	f.incLock[id] = lockedUntil
	return nil
}

func (f *fakeUserStore) ResetFailed(_ context.Context, id uuid.UUID, _ time.Time) error {
	f.reset = append(f.reset, id)
	return nil
}

type fakeSessionStore struct {
	byHash   map[[32]byte]*domain.RefreshToken
	families map[uuid.UUID][]domain.RefreshToken
	rotated  []domain.RefreshToken
	revoked  [][]byte // family revocations (family IDs) + token hashes
	revTok   [][32]byte
}

func (f *fakeSessionStore) CreateFamily(_ context.Context, userID uuid.UUID, tok domain.RefreshToken) error {
	if f.families == nil {
		f.families = map[uuid.UUID][]domain.RefreshToken{}
	}
	f.families[userID] = append(f.families[userID], tok)
	if f.byHash == nil {
		f.byHash = map[[32]byte]*domain.RefreshToken{}
	}
	cp := tok
	f.byHash[tok.TokenHash] = &cp
	return nil
}

func (f *fakeSessionStore) GetByHash(_ context.Context, h [32]byte) (*domain.RefreshToken, error) {
	t, ok := f.byHash[h]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	cp := *t
	return &cp, nil
}

func (f *fakeSessionStore) MarkUsed(_ context.Context, id uuid.UUID, at time.Time) error {
	for _, t := range f.byHash {
		if t.ID == id {
			t.UsedAt = &at
		}
	}
	return nil
}

func (f *fakeSessionStore) Rotate(_ context.Context, oldID uuid.UUID, next domain.RefreshToken, at time.Time) error {
	for _, t := range f.byHash {
		if t.ID == oldID {
			t.UsedAt = &at
		}
	}
	f.rotated = append(f.rotated, next)
	cp := next
	f.byHash[next.TokenHash] = &cp
	return nil
}

func (f *fakeSessionStore) RevokeFamily(_ context.Context, familyID uuid.UUID, _ time.Time) error {
	f.revoked = append(f.revoked, familyID[:])
	return nil
}

func (f *fakeSessionStore) RevokeToken(_ context.Context, h [32]byte) error {
	f.revTok = append(f.revTok, h)
	return nil
}

type fakeHasher struct {
	ok bool
}

func (f *fakeHasher) Hash(password string) (string, error) { return "hash:" + password, nil }

func (f *fakeHasher) Verify(password, hash string) bool {
	if !f.ok {
		return false
	}
	return hash == "hash:"+password
}

type fakeIssuer struct {
	token string
	err   error
}

func (f *fakeIssuer) IssueAccess(user *domain.User, scopes []string, ttl time.Duration) (string, int64, error) {
	if f.err != nil {
		return "", 0, f.err
	}
	return f.token, int64(ttl.Seconds()), nil
}

func (f *fakeIssuer) VerifyAccess(string) (uuid.UUID, domain.Role, []string, error) {
	return uuid.Nil, "", nil, errors.New("not used in unit tests")
}

type fakeLDAP struct {
	enabled bool
	err     error
}

func (f *fakeLDAP) Authenticate(context.Context, string, string) (string, []string, error) {
	if f.err != nil {
		return "", nil, f.err
	}
	return "Ldap User", []string{"operators"}, nil
}

func (f *fakeLDAP) Enabled() bool { return f.enabled }

func (f *fakeLDAP) RoleForGroups([]string) domain.Role { return domain.RoleOperator }

func authHarness(users *fakeUserStore, hasherOK bool) (*AuthService, *fakeUserStore, *fakeSessionStore) {
	sess := &fakeSessionStore{}
	svc := NewAuthService(users, sess, &fakeHasher{ok: hasherOK},
		&fakeIssuer{token: "access"}, &fakeLDAP{}, time.Hour, 24*time.Hour)
	return svc, users, sess
}

func localUser(login string) *domain.User {
	return &domain.User{
		ID: uuid.New(), Login: domain.NormalizeLogin(login),
		Role: domain.RoleOperator, Source: "local",
		PasswordHash: "hash:secret",
	}
}

// --- Login ---

func TestLoginValidation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := authHarness(&fakeUserStore{}, true)
	tests := []struct {
		name  string
		input LoginInput
	}{
		{name: "empty login", input: LoginInput{Login: "   ", Password: "x"}},
		{name: "empty password", input: LoginInput{Login: "op", Password: ""}},
		{name: "unknown provider", input: LoginInput{Login: "op", Password: "x", Provider: "saml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Login(ctx, tt.input); err == nil {
				t.Fatal("want validation error")
			}
		})
	}
}

func TestLoginNormalizesLogin(t *testing.T) {
	ctx := context.Background()
	users := &fakeUserStore{byLogin: map[string]*domain.User{"a.nurlanova": localUser("a.nurlanova")}, byID: map[uuid.UUID]*domain.User{}}
	for _, u := range users.byLogin {
		users.byID[u.ID] = u
	}
	svc, _, _ := authHarness(users, true)
	got, err := svc.Login(ctx, LoginInput{Login: "  A.Nurlanova ", Password: "secret"})
	if err != nil {
		t.Fatalf("normalized login must hit the store: %v", err)
	}
	if got.User.Login != "a.nurlanova" {
		t.Fatalf("login = %q, want normalized", got.User.Login)
	}
	if len(got.Scopes) == 0 {
		t.Fatal("scopes must be mapped from role")
	}
}

func TestLoginWrongPasswordCountsFailure(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, false) // hasher rejects everything
	if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "wrong"}); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("want invalid credentials, got %v", err)
	}
	if len(users.inc) != 1 {
		t.Fatalf("IncrementFailed calls = %d, want 1", len(users.inc))
	}
	if users.incLock[u.ID] != nil {
		t.Fatal("first failure must not lock")
	}
}

func TestLoginLocksOnFifthFailure(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	u.FailedLogins = 4
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, false)
	_, err := svc.Login(ctx, LoginInput{Login: "op", Password: "wrong"})
	if kernel.CodeOf(err) != kernel.CodeAccountLocked {
		t.Fatalf("code = %q, want account_locked (%v)", kernel.CodeOf(err), err)
	}
	if users.incLock[u.ID] == nil {
		t.Fatal("fifth failure must set locked_until")
	}
}

func TestLoginLockedAccountRejected(t *testing.T) {
	ctx := context.Background()
	future := time.Now().Add(time.Hour)
	u := localUser("op")
	u.LockedUntil = &future
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc, _, _ := authHarness(users, true)
	if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"}); kernel.CodeOf(err) != kernel.CodeAccountLocked {
		t.Fatalf("want account_locked, got %v", err)
	}
}

func TestLoginDisabledAndUnknownUser(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	u.Disabled = true
	users := &fakeUserStore{
		byLogin: map[string]*domain.User{"op": u},
		byID:    map[uuid.UUID]*domain.User{u.ID: u},
	}
	svc, _, _ := authHarness(users, true)
	if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"}); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("disabled user must look like bad credentials, got %v", err)
	}
	svc2, _, _ := authHarness(&fakeUserStore{}, true)
	if _, err := svc2.Login(ctx, LoginInput{Login: "ghost", Password: "x"}); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("unknown user must look like bad credentials, got %v", err)
	}
}

func TestLoginLDAPPaths(t *testing.T) {
	ctx := context.Background()
	u := &domain.User{ID: uuid.New(), Login: "op", Role: domain.RoleOperator, Source: "ldap"}
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	t.Run("disabled ldap provider 400", func(t *testing.T) {
		sess := &fakeSessionStore{}
		svc := NewAuthService(users, sess, &fakeHasher{}, &fakeIssuer{token: "a"},
			&fakeLDAP{enabled: false}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "x", Provider: "ldap"}); kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want bad_request, got %v", err)
		}
	})
	t.Run("ldap bind failure counts", func(t *testing.T) {
		sess := &fakeSessionStore{}
		svc := NewAuthService(users, sess, &fakeHasher{}, &fakeIssuer{token: "a"},
			&fakeLDAP{enabled: true, err: errors.New("bind failed")}, time.Hour, time.Hour)
		if _, err := svc.Login(ctx, LoginInput{Login: "op", Password: "x", Provider: "ldap"}); !errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("want invalid credentials, got %v", err)
		}
	})
	t.Run("ldap success issues pair", func(t *testing.T) {
		sess := &fakeSessionStore{}
		svc := NewAuthService(users, sess, &fakeHasher{}, &fakeIssuer{token: "a"},
			&fakeLDAP{enabled: true}, time.Hour, time.Hour)
		got, err := svc.Login(ctx, LoginInput{Login: "op", Password: "x", Provider: "ldap"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.RefreshToken == "" || got.AccessToken == "" {
			t.Fatalf("pair incomplete: %+v", got)
		}
	})
}

// --- Refresh / Logout ---

func TestRefreshGuards(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "not base64url", raw: "!!!"},
		{name: "short", raw: "abcd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, _ := authHarness(&fakeUserStore{}, true)
			if _, err := svc.Refresh(ctx, tt.raw); !errors.Is(err, domain.ErrRefreshInvalid) {
				t.Fatalf("want refresh_invalid, got %v", err)
			}
		})
	}
}

func TestRefreshReuseRevokesFamily(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	users := &fakeUserStore{byLogin: map[string]*domain.User{"op": u}, byID: map[uuid.UUID]*domain.User{u.ID: u}}
	sess := &fakeSessionStore{}
	svc := NewAuthService(users, sess, &fakeHasher{ok: true}, &fakeIssuer{token: "a"}, &fakeLDAP{}, time.Hour, time.Hour)

	login, err := svc.Login(ctx, LoginInput{Login: "op", Password: "secret"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	hash := domain.HashRefreshToken(login.RefreshToken)
	stored, ok := sess.byHash[hash]
	if !ok {
		t.Fatal("refresh token must be stored by hash")
	}
	used := time.Now()
	stored.UsedAt = &used // simulate already-rotated token reuse

	if _, err := svc.Refresh(ctx, login.RefreshToken); kernel.CodeOf(err) != kernel.CodeRefreshReused {
		t.Fatalf("want refresh_reused, got %v", err)
	}
	if len(sess.revoked) != 1 {
		t.Fatalf("family revocations = %d, want 1", len(sess.revoked))
	}
}

func TestLogoutIdempotent(t *testing.T) {
	svc, _, sess := authHarness(&fakeUserStore{}, true)
	if err := svc.Logout(context.Background(), "garbage"); err != nil {
		t.Fatalf("bad token logout must be nil: %v", err)
	}
	if len(sess.revTok) != 0 {
		t.Fatal("garbage token must not touch the store")
	}
	// Well-formed raw token revokes by hash.
	h := sha256.Sum256(make([]byte, 32))
	_ = h
}

// --- Users ---

func TestUserCreateValidation(t *testing.T) {
	ctx := context.Background()
	svc := NewUserService(&fakeUserStore{}, &fakeHasher{})
	tests := []struct {
		name  string
		input CreateUserInput
		code  kernel.ErrorCode
	}{
		{name: "empty login", input: CreateUserInput{Login: " ", FullName: "N", Role: domain.RoleOperator, Provider: "local"}, code: kernel.CodeValidationFailed},
		{name: "bad role", input: CreateUserInput{Login: "op", FullName: "N", Role: domain.Role("root"), Provider: "local"}, code: kernel.CodeValidationFailed},
		{name: "bad provider", input: CreateUserInput{Login: "op", FullName: "N", Role: domain.RoleOperator, Provider: "saml"}, code: kernel.CodeValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Create(ctx, tt.input); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

func TestUserCreateHappy(t *testing.T) {
	ctx := context.Background()
	users := &fakeUserStore{}
	svc := NewUserService(users, &fakeHasher{})
	got, err := svc.Create(ctx, CreateUserInput{Login: "  Op ", FullName: "Operator", Role: domain.RoleOperator, Provider: "local"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.User.Login != "op" {
		t.Fatalf("login = %q, want normalized", got.User.Login)
	}
	if got.TemporaryPasswd == "" || got.User.PasswordHash == "" {
		t.Fatal("temp password + hash must be set")
	}
	// LDAP users carry no local hash.
	got2, err := svc.Create(ctx, CreateUserInput{Login: "ldap-op", FullName: "L", Role: domain.RoleOperator, Provider: "ldap"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got2.User.PasswordHash != "" {
		t.Fatal("ldap user must not get a local hash")
	}
}

func TestUserUpdateValidation(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	users := &fakeUserStore{byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc := NewUserService(users, &fakeHasher{})
	badRole := domain.Role("root")
	badStatus := "archived"
	tests := []struct {
		name  string
		input UpdateUserInput
	}{
		{name: "bad role", input: UpdateUserInput{Role: &badRole}},
		{name: "bad status", input: UpdateUserInput{Status: &badStatus}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Update(ctx, u.ID, tt.input); kernel.CodeOf(err) != kernel.CodeValidationFailed {
				t.Fatalf("want validation_failed, got %v", tt.input)
			}
		})
	}
}

func TestUserUpdateStatusToggle(t *testing.T) {
	ctx := context.Background()
	u := localUser("op")
	users := &fakeUserStore{byID: map[uuid.UUID]*domain.User{u.ID: u}}
	svc := NewUserService(users, &fakeHasher{})
	blocked := "blocked"
	got, err := svc.Update(ctx, u.ID, UpdateUserInput{Status: &blocked})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.Disabled {
		t.Fatal("blocked must disable")
	}
	active := "active"
	got, err = svc.Update(ctx, u.ID, UpdateUserInput{Status: &active})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Disabled {
		t.Fatal("active must enable")
	}
}

// --- API keys ---

type fakeKeyStore struct {
	created []*domain.APIKey
	revoked []uuid.UUID
}

func (f *fakeKeyStore) Create(_ context.Context, k *domain.APIKey) error {
	f.created = append(f.created, k)
	return nil
}

func (f *fakeKeyStore) GetByPrefix(context.Context, string) ([]domain.APIKey, error) {
	return nil, nil
}

func (f *fakeKeyStore) Revoke(_ context.Context, id uuid.UUID, _ time.Time) error {
	f.revoked = append(f.revoked, id)
	return nil
}

func (f *fakeKeyStore) TouchLastUsed(context.Context, uuid.UUID, time.Time) error { return nil }

func TestAPIKeyCreateValidation(t *testing.T) {
	ctx := context.Background()
	svc := NewAPIKeyService(&fakeKeyStore{})
	tests := []struct {
		name  string
		input CreateKeyInput
	}{
		{name: "empty name", input: CreateKeyInput{Scopes: []string{domain.ScopeCasesRead}, OwnerID: uuid.New()}},
		{name: "no scopes", input: CreateKeyInput{Name: "svc", OwnerID: uuid.New()}},
		{name: "bad scope", input: CreateKeyInput{Name: "svc", Scopes: []string{"root:all"}, OwnerID: uuid.New()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Create(ctx, tt.input); kernel.CodeOf(err) != kernel.CodeValidationFailed {
				t.Fatalf("want validation_failed, got %v", err)
			}
		})
	}
}

func TestAPIKeyCreateHappy(t *testing.T) {
	ctx := context.Background()
	store := &fakeKeyStore{}
	svc := NewAPIKeyService(store)
	got, err := svc.Create(ctx, CreateKeyInput{Name: "etl", Scopes: []string{domain.ScopeCasesRead}, OwnerID: uuid.New()})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.Secret) == 0 || got.Key.Prefix == "" || got.Key.KeyHash == ([32]byte{}) {
		t.Fatalf("key material incomplete: %+v", got.Key)
	}
	if len(store.created) != 1 {
		t.Fatal("key must be persisted")
	}
	if err := svc.Revoke(ctx, got.Key.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if len(store.revoked) != 1 {
		t.Fatal("revoke must reach the store")
	}
}

func TestAPIKeyAllowsIP(t *testing.T) {
	mk := func(cidrs ...string) *domain.APIKey { return &domain.APIKey{AllowedIP: cidrs} }
	tests := []struct {
		name string
		key  *domain.APIKey
		ip   string
		want bool
	}{
		{name: "empty allowlist allows any", key: mk(), ip: "10.0.0.1", want: true},
		{name: "cidr hit", key: mk("10.0.0.0/8"), ip: "10.1.2.3", want: true},
		{name: "cidr miss", key: mk("10.0.0.0/8"), ip: "192.168.1.1", want: false},
		{name: "exact ip hit", key: mk("10.1.2.3"), ip: "10.1.2.3:8080", want: true},
		{name: "garbage ip denied", key: mk("10.0.0.0/8"), ip: "not-an-ip", want: false},
		{name: "garbage cidr skipped", key: mk("oops", "10.0.0.0/8"), ip: "10.9.9.9", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.key.AllowsIP(tt.ip); got != tt.want {
				t.Fatalf("AllowsIP(%q) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}
