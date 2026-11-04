// Identity transport edge cases: RequireScope multi-scope, AuthFromContext
// shape, SetAuthContext round-trip, HasScope edges, LDAP-disabled login,
// logout happy path. Layer: Interface Adapters (HTTP transport).
// No Docker/DB: reuses fakes from handler_test.go (idTestHandler,
// idTestApp, idSeedOp, doIdentity, idTestErrorHandler).
package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/httpserver"
)

// --- RequireScope with multiple scopes (any-match) ---

func scopedProbeApp(scopes ...string) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: idTestErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "op", Role: "operator", Scopes: scopes,
		})
		return c.Next()
	})
	app.Get("/probe", httpserver.RequireScope(
		domain.ScopeDocumentsRead, domain.ScopeCasesRead,
	), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	return app
}

func probe(t *testing.T, app *fiber.App) int {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/probe", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestIdentityRequireScope_AnyMatch(t *testing.T) {
	tests := []struct {
		name   string
		scopes []string
		want   int
	}{
		{name: "first scope matches", scopes: []string{domain.ScopeDocumentsRead}, want: 200},
		{name: "second scope matches", scopes: []string{domain.ScopeCasesRead}, want: 200},
		{name: "both scopes", scopes: []string{domain.ScopeDocumentsRead, domain.ScopeCasesRead}, want: 200},
		{name: "neither scope BOLA 404", scopes: []string{domain.ScopeAuditRead}, want: 404},
		{name: "empty scopes BOLA 404", scopes: nil, want: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := probe(t, scopedProbeApp(tt.scopes...)); got != tt.want {
				t.Fatalf("status = %d want %d", got, tt.want)
			}
		})
	}
}

func TestIdentityRequireScope_NoContext401(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: idTestErrorHandler})
	app.Get("/probe", httpserver.RequireScope(domain.ScopeCasesRead), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/probe", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401", resp.StatusCode)
	}
}

// --- AuthFromContext missing -> 401 shape ---

func TestIdentityAuthContext_Missing401Shape(t *testing.T) {
	// No auth middleware: /auth/me relies on AuthFromContext and must
	// render the RFC problem shape with code unauthorized.
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, body := doIdentity(t, app, http.MethodGet, "/auth/me", nil, nil, nil)
	if got != 401 {
		t.Fatalf("status = %d want 401 body=%s", got, body)
	}
	if !strings.Contains(body, "unauthorized") {
		t.Fatalf("body must carry unauthorized code: %s", body)
	}
}

// --- SetAuthContext round-trip ---

func TestIdentitySetAuthContext_RoundTrip(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: idTestErrorHandler})
	wantID := uuid.New()
	app.Get("/whoami", func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: wantID, Login: "op", Role: "operator",
			Scopes: []string{domain.ScopeCasesRead},
		})
		ac, ok := httpserver.AuthFromContext(c)
		if !ok || ac == nil {
			return c.Status(500).SendString("missing")
		}
		if ac.UserID != wantID || ac.Login != "op" || ac.Role != "operator" {
			return c.Status(500).SendString("mismatch")
		}
		if !ac.HasScope(domain.ScopeCasesRead) || ac.HasScope(domain.ScopeDocumentsWrite) {
			return c.Status(500).SendString("scope mismatch")
		}
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/whoami", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d want 200", resp.StatusCode)
	}
}

// --- HasScope edges ---

func TestIdentityHasScope_Edges(t *testing.T) {
	empty := &httpserver.AuthContext{}
	if empty.HasScope("x") {
		t.Fatal("empty scopes must not match")
	}
	ac := &httpserver.AuthContext{Scopes: []string{domain.ScopeCasesRead}}
	tests := []struct {
		name  string
		scope string
		want  bool
	}{
		{name: "present", scope: domain.ScopeCasesRead, want: true},
		{name: "absent", scope: domain.ScopeAuditRead, want: false},
		{name: "empty scope", scope: "", want: false},
		{name: "whitespace", scope: "  ", want: false},
		{name: "prefix is not match", scope: "cases", want: false},
		{name: "superstring is not match", scope: domain.ScopeCasesRead + ":extra", want: false},
		// No wildcards: the RBAC matrix is explicit — "*" must not unlock.
		{name: "wildcard does not match", scope: "*", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ac.HasScope(tt.scope); got != tt.want {
				t.Fatalf("HasScope(%q) = %v want %v", tt.scope, got, tt.want)
			}
		})
	}
}

// --- Login with LDAP provider when disabled -> error mapping ---

func TestIdentityLogin_LDAPDisabled400(t *testing.T) {
	// idTestLDAP.Enabled() == false, so provider=ldap maps to 400.
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, body := doIdentity(t, app, http.MethodPost, "/auth/login",
		[]byte(`{"login":"op","password":"secret","provider":"ldap"}`), nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400 body=%s", got, body)
	}
	if !strings.Contains(body, "bad_request") {
		t.Fatalf("body must carry bad_request code: %s", body)
	}
}

// --- Login happy path (local) ---

func TestIdentityLogin_LocalHappy200(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	got, body := doIdentity(t, app, http.MethodPost, "/auth/login",
		[]byte(`{"login":"op","password":"secret"}`), nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, "access_token") {
		t.Fatalf("body must carry access_token: %s", body)
	}
}

// --- Logout happy path ---

func TestIdentityLogout_Happy204(t *testing.T) {
	app := idTestApp(idTestHandler(idSeedOp()), nil)
	tests := []struct {
		name    string
		cookies map[string]string
	}{
		{name: "no cookie still 204", cookies: nil},
		{name: "garbage cookie still 204", cookies: map[string]string{"refresh_token": "bogus"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := doIdentity(t, app, http.MethodPost, "/auth/logout", nil, tt.cookies, nil)
			if got != 204 {
				t.Fatalf("status = %d want 204", got)
			}
		})
	}
}

// --- Role scopes sanity: operator must see review:write ---

func TestIdentityRoleScopes_OperatorMatrix(t *testing.T) {
	for _, want := range []string{
		domain.ScopeDocumentsRead, domain.ScopeDocumentsWrite,
		domain.ScopeReviewWrite, domain.ScopeCasesRead,
	} {
		found := false
		for _, s := range domain.ScopesForRole(domain.RoleOperator) {
			if s == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("operator scopes must include %q", want)
		}
	}
	if kernel.StatusOf(domain.ErrInvalidCredentials) == 200 {
		t.Fatal("sanity: invalid credentials must not map to 200")
	}
}

var _ = application.LoginInput{} // keep application import if wiring changes
