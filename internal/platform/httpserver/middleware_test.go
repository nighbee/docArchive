// Package httpserver middleware hardening + RBAC tests (in-memory Fiber app.Test).
// Layer: Interface Adapters (transport middleware). No Docker/DB.
package httpserver

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func TestSecurityHeaders_AllFourOn200(t *testing.T) {
	app := fiber.New()
	app.Use(SecurityHeaders())
	app.Get("/x", func(c *fiber.Ctx) error { return c.SendString("ok") })
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	}
	for k, v := range want {
		if got := resp.Header.Get(k); got != v {
			t.Fatalf("%s = %q want %q", k, got, v)
		}
	}
}

func TestSecurityHeaders_AllFourOnErrorPath(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	app.Use(SecurityHeaders())
	app.Get("/boom", func(c *fiber.Ctx) error { return NewProblem(500, "internal_error", "x") })
	resp, err := app.Test(httptest.NewRequest("GET", "/boom", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 500 {
		t.Fatalf("status = %d want 500", resp.StatusCode)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Fatalf("error path %s = %q want %q", k, got, want)
		}
	}
}

func TestRequireScope_Unauthenticated401(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	app.Get("/x", RequireScope("documents:read"), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401", resp.StatusCode)
	}
}

func TestRequireScope_MissingScope404Not403(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	app.Use(func(c *fiber.Ctx) error {
		SetAuthContext(c, &AuthContext{UserID: uuid.New(), Login: "op", Role: "operator", Scopes: []string{"documents:read"}})
		return c.Next()
	})
	app.Get("/x", RequireScope("documents:write"), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("BOLA: status = %d want 404 (never 403)", resp.StatusCode)
	}
}

func TestRequireScope_PresentScopeNext(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	app.Use(func(c *fiber.Ctx) error {
		SetAuthContext(c, &AuthContext{UserID: uuid.New(), Login: "op", Role: "operator", Scopes: []string{"documents:read", "documents:write"}})
		return c.Next()
	})
	app.Get("/x", RequireScope("documents:write"), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d want 200", resp.StatusCode)
	}
}

func TestAuthContext_HasScope(t *testing.T) {
	ac := &AuthContext{Scopes: []string{"documents:read"}}
	if !ac.HasScope("documents:read") {
		t.Fatal("HasScope should be true")
	}
	if ac.HasScope("documents:write") {
		t.Fatal("HasScope should be false for missing scope")
	}
	if ac.HasScope("") {
		t.Fatal("empty scope must not match")
	}
	empty := &AuthContext{}
	if empty.HasScope("x") {
		t.Fatal("empty scopes must not match")
	}
}

func TestAuthContext_SetGetRoundTrip(t *testing.T) {
	app := fiber.New()
	wantID := uuid.New()
	app.Get("/x", func(c *fiber.Ctx) error {
		SetAuthContext(c, &AuthContext{UserID: wantID, Login: "op", Role: "operator", Scopes: []string{"a"}})
		got, ok := AuthFromContext(c)
		if !ok || got == nil {
			return c.Status(500).SendString("missing")
		}
		if got.UserID != wantID || got.Login != "op" || !got.HasScope("a") {
			return c.Status(500).SendString("mismatch")
		}
		return c.SendString("ok")
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("round-trip status = %d want 200", resp.StatusCode)
	}

	app2 := fiber.New()
	app2.Get("/y", func(c *fiber.Ctx) error {
		if _, ok := AuthFromContext(c); ok {
			return c.Status(500).SendString("should be absent")
		}
		return c.SendString("ok")
	})
	resp2, err := app2.Test(httptest.NewRequest("GET", "/y", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("absent context should report ok=false, got %d", resp2.StatusCode)
	}
}
