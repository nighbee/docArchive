// Identity transport tests: in-memory Fiber app.Test with stub application
// ports. Layer: Interface Adapters (HTTP transport). No Docker/DB.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/identity/infrastructure"
	"docarchive/internal/platform/httpserver"
	"docarchive/internal/platform/postgres"
)

// --- fakes (application ports, in-memory) ---

type idTestUserStore struct {
	byLogin map[string]*domain.User
	byID    map[uuid.UUID]*domain.User
}

func (f *idTestUserStore) GetByLogin(_ context.Context, login string) (*domain.User, error) {
	if u, ok := f.byLogin[login]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, kernel.ErrNotFound
}

func (f *idTestUserStore) GetByID(_ context.Context, id uuid.UUID) (*domain.User, error) {
	if u, ok := f.byID[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, kernel.ErrNotFound
}

func (f *idTestUserStore) Create(_ context.Context, _ *domain.User, _ string) error { return nil }
func (f *idTestUserStore) Update(_ context.Context, _ *domain.User) error           { return nil }
func (f *idTestUserStore) List(context.Context, int, string) ([]domain.User, string, error) {
	return nil, "", nil
}
func (f *idTestUserStore) IncrementFailed(_ context.Context, _ uuid.UUID, _ *time.Time) error {
	return nil
}
func (f *idTestUserStore) ResetFailed(_ context.Context, _ uuid.UUID, _ time.Time) error {
	return nil
}

type idTestSessionStore struct{}

func (idTestSessionStore) CreateFamily(_ context.Context, _ uuid.UUID, _ domain.RefreshToken) error {
	return nil
}
func (idTestSessionStore) GetByHash(_ context.Context, _ [32]byte) (*domain.RefreshToken, error) {
	return nil, kernel.ErrNotFound
}
func (idTestSessionStore) MarkUsed(_ context.Context, _ uuid.UUID, _ time.Time) error { return nil }
func (idTestSessionStore) Rotate(_ context.Context, _ uuid.UUID, _ domain.RefreshToken, _ time.Time) error {
	return nil
}
func (idTestSessionStore) RevokeFamily(_ context.Context, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (idTestSessionStore) RevokeToken(_ context.Context, _ [32]byte) error { return nil }

type idTestHasher struct{ ok bool }

func (f *idTestHasher) Hash(pw string) (string, error) { return "hash:" + pw, nil }
func (f *idTestHasher) Verify(pw, hash string) bool {
	return f.ok && hash == "hash:"+pw
}

type idTestIssuer struct {
	token string
	id    uuid.UUID
	err   error
}

func (f *idTestIssuer) IssueAccess(_ *domain.User, _ []string, ttl time.Duration) (string, int64, error) {
	if f.err != nil {
		return "", 0, f.err
	}
	return f.token, int64(ttl.Seconds()), nil
}

func (f *idTestIssuer) VerifyAccess(_ string) (uuid.UUID, domain.Role, []string, error) {
	if f.err != nil {
		return uuid.UUID{}, "", nil, f.err
	}
	return f.id, domain.RoleOperator, []string{"documents:read"}, nil
}

type idTestLDAP struct{}

func (idTestLDAP) Authenticate(context.Context, string, string) (string, []string, error) {
	return "", nil, nil
}
func (idTestLDAP) Enabled() bool                            { return false }
func (idTestLDAP) RoleForGroups([]string) domain.Role       { return domain.RoleOperator }

type idTestKeyStore struct{}

func (idTestKeyStore) Create(_ context.Context, _ *domain.APIKey) error { return nil }
func (idTestKeyStore) GetByPrefix(context.Context, string) ([]domain.APIKey, error) {
	return nil, nil
}
func (idTestKeyStore) Revoke(_ context.Context, _ uuid.UUID, _ time.Time) error { return nil }
func (idTestKeyStore) TouchLastUsed(_ context.Context, _ uuid.UUID, _ time.Time) error {
	return nil
}

// --- fixture ---

func idTestErrorHandler(c *fiber.Ctx, err error) error {
	return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
		"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
	})
}

func idTestHandler(users *idTestUserStore) *Handler {
	auth := application.NewAuthService(users, idTestSessionStore{}, &idTestHasher{ok: true},
		&idTestIssuer{token: "access"}, idTestLDAP{}, time.Hour, 24*time.Hour)
	userSvc := application.NewUserService(users, &idTestHasher{ok: true})
	keySvc := application.NewAPIKeyService(idTestKeyStore{})
	return NewHandler(auth, userSvc, keySvc)
}

func idTestApp(h *Handler, withAuth *httpserver.AuthContext) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: idTestErrorHandler})
	if withAuth != nil {
		ac := withAuth
		app.Use(func(c *fiber.Ctx) error {
			httpserver.SetAuthContext(c, ac)
			return c.Next()
		})
	}
	h.Register(app)
	return app
}

func doIdentity(t *testing.T, app *fiber.App, method, target string, body []byte, cookies map[string]string, headers map[string]string) (int, string) {
	t.Helper()
	var rdr *bytes.Reader
	if body == nil {
		rdr = bytes.NewReader(nil)
	} else {
		rdr = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for k, v := range cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(buf)
}

func idSeedOp() *idTestUserStore {
	u := &domain.User{ID: uuid.New(), Login: "op", DisplayName: "Op",
		Role: domain.RoleOperator, Source: "local", PasswordHash: "hash:secret"}
	return &idTestUserStore{
		byLogin: map[string]*domain.User{"op": u},
		byID:    map[uuid.UUID]*domain.User{u.ID: u},
	}
}

func TestIdentityLogin_BadJSON400(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, _ := doIdentity(t, app, http.MethodPost, "/auth/login", []byte(`{not-json`), nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestIdentityLogin_WrongProvider400(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, body := doIdentity(t, app, http.MethodPost, "/auth/login",
		[]byte(`{"login":"op","password":"secret","provider":"saml"}`), nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400 body=%s", got, body)
	}
}

func TestIdentityLogin_MissingFields401(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, _ := doIdentity(t, app, http.MethodPost, "/auth/login",
		[]byte(`{"login":"","password":""}`), nil, nil)
	if got != 401 {
		t.Fatalf("status = %d want 401", got)
	}
}

func TestIdentityMe_WithoutAuth401(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, _ := doIdentity(t, app, http.MethodGet, "/auth/me", nil, nil, nil)
	if got != 401 {
		t.Fatalf("status = %d want 401", got)
	}
}

func TestIdentityMe_WithAuthPreset200(t *testing.T) {
	users := idSeedOp()
	var wantID uuid.UUID
	for id := range users.byID {
		wantID = id
	}
	u := users.byID[wantID]
	ac := &httpserver.AuthContext{UserID: wantID, Login: u.Login, Role: string(u.Role), Scopes: []string{"x"}}
	app := idTestApp(idTestHandler(users), ac)
	got, body := doIdentity(t, app, http.MethodGet, "/auth/me", nil, nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out["login"] != "op" {
		t.Fatalf("login = %v want op", out["login"])
	}
}

func TestIdentityRefresh_WithoutCookie401(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, _ := doIdentity(t, app, http.MethodPost, "/auth/refresh", nil, nil, nil)
	if got != 401 {
		t.Fatalf("status = %d want 401", got)
	}
}

// --- Resolver with fake issuer ---

// stubRow fakes one user row for the infrastructure UserRepository.
type stubRow struct {
	id uuid.UUID
}

func (r stubRow) Scan(dest ...any) error {
	if len(dest) != 11 {
		return io.ErrUnexpectedEOF
	}
	*(dest[0].(*uuid.UUID)) = r.id
	*(dest[1].(*string)) = "op"
	*(dest[2].(*string)) = "Operator"
	*(dest[3].(*domain.Role)) = domain.RoleOperator
	*(dest[4].(*string)) = "local"
	*(dest[5].(*string)) = "hash:secret"
	*(dest[6].(*int)) = 0
	*(dest[7].(**time.Time)) = nil
	*(dest[8].(*bool)) = false
	now := time.Now()
	*(dest[9].(*time.Time)) = now
	*(dest[10].(*time.Time)) = now
	return nil
}

type stubQuerier struct {
	row pgx.Row
}

func (s stubQuerier) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (s stubQuerier) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, nil
}
func (s stubQuerier) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return s.row }

var _ postgres.Querier = stubQuerier{}

func resolverTestApp(issuer application.TokenIssuer, userID uuid.UUID) *fiber.App {
	users := infrastructure.NewUserRepository(stubQuerier{row: stubRow{id: userID}})
	keys := infrastructure.NewAPIKeyRepository(stubQuerier{row: stubRow{id: userID}})
	r := NewResolver(issuer, keys, users)
	app := fiber.New(fiber.Config{ErrorHandler: idTestErrorHandler})
	app.Use(r.Middleware())
	app.Get("/protected", func(c *fiber.Ctx) error {
		ac, ok := httpserver.AuthFromContext(c)
		if !ok {
			return c.Status(500).SendString("no auth context")
		}
		return c.JSON(fiber.Map{"user_id": ac.UserID.String(), "login": ac.Login})
	})
	return app
}

func TestResolver_BadToken401(t *testing.T) {
	issuer := &idTestIssuer{err: context.DeadlineExceeded}
	app := resolverTestApp(issuer, uuid.New())
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer junk.token.here")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401", resp.StatusCode)
	}
}

func TestResolver_ExpiredToken401(t *testing.T) {
	issuer := &idTestIssuer{err: context.Canceled}
	app := resolverTestApp(issuer, uuid.New())
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer expired.token.here")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401", resp.StatusCode)
	}
}

func TestResolver_NoToken401(t *testing.T) {
	issuer := &idTestIssuer{id: uuid.New()}
	app := resolverTestApp(issuer, issuer.id)
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401", resp.StatusCode)
	}
}

func TestResolver_ValidTokenSetsContext(t *testing.T) {
	wantID := uuid.New()
	issuer := &idTestIssuer{id: wantID}
	app := resolverTestApp(issuer, wantID)
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer valid.token.here")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d want 200 body=%s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["user_id"] != wantID.String() {
		t.Fatalf("user_id = %v want %s", out["user_id"], wantID)
	}
}
