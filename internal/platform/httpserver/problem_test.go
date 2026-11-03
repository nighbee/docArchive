package httpserver

import (
	"errors"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/requestid"

	"docarchive/internal/kernel"
)

func TestProblemMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"not found", kernel.ErrNotFound, 404, "not_found"},
		{"forbidden", kernel.ErrForbidden, 403, "forbidden"},
		{"account locked", kernel.AccountLocked("locked"), 423, "account_locked"},
		{"refresh reused", kernel.RefreshReused("reuse"), 401, "refresh_reused"},
		{"invalid credentials", kernel.InvalidCredentials(""), 401, "invalid_credentials"},
		{"task claimed", kernel.TaskAlreadyClaimed("taken", map[string]any{"assignee": "x"}), 409, "task_already_claimed"},
		{"unknown", errors.New("boom"), 500, "internal_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
			app.Use(requestid.New(requestid.Config{Header: "X-Request-Id"}))
			app.Get("/x", func(c *fiber.Ctx) error { return tt.err })
			resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d want %d", resp.StatusCode, tt.wantStatus)
			}
			body, _ := io.ReadAll(resp.Body)
			if !containsCode(string(body), tt.wantCode) {
				t.Fatalf("body missing code %q: %s", tt.wantCode, body)
			}
			if resp.Header.Get("X-Request-Id") == "" {
				t.Fatal("X-Request-Id must be echoed even on errors")
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	app := fiber.New()
	app.Use(SecurityHeaders())
	app.Get("/x", func(c *fiber.Ctx) error { return c.SendString("ok") })
	resp, err := app.Test(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Fatalf("%s = %q want %q", k, got, want)
		}
	}
}

type testLogger struct{}

func (testLogger) Error(string, ...any) {}

func containsCode(body string, code string) bool {
	return len(body) > 0 && (searchJSON([]byte(body), code))
}

func searchJSON(body []byte, code string) bool {
	// Minimal substring check keeps this test stdlib-only.
	for i := 0; i+len(code) <= len(body); i++ {
		if string(body[i:i+len(code)]) == code {
			return true
		}
	}
	return false
}
