// Rate limiter tests: in-memory token bucket over Fiber app.Test.
// Layer: Interface Adapters (transport middleware). No Docker/DB, no Redis:
// the limiter is documented in-memory; REDIS_URL only flips a log-once flag.
package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func TestLimiter_AllowBurstThenDeny(t *testing.T) {
	l := NewRateLimiter(3, nil, "")
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	ok, retry := l.Allow("k")
	if ok {
		t.Fatal("4th request over burst of 3 must be denied")
	}
	if retry <= 0 {
		t.Fatalf("denial must carry a positive retryAfter, got %v", retry)
	}
}

func TestLimiter_RefillOverTime(t *testing.T) {
	l := NewRateLimiter(60, nil, "") // 1 token/sec
	now := time.Now()
	l.now = func() time.Time { return now }
	for i := 0; i < 60; i++ {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("bucket must be empty after burst")
	}
	now = now.Add(2 * time.Second) // 2 tokens refill
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("refilled request %d should be allowed", i+1)
		}
	}
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("only 2 tokens should have refilled")
	}
}

func TestLimiter_NonPositiveFallsBackToDefault(t *testing.T) {
	l := NewRateLimiter(0, nil, "")
	if l.burst != DefaultPerMinute || l.rate != float64(DefaultPerMinute)/60.0 {
		t.Fatalf("non-positive perMinute must fall back to %d/min, got burst=%d rate=%v",
			DefaultPerMinute, l.burst, l.rate)
	}
}

func TestLimiter_RedisFlagIsLogOnly(t *testing.T) {
	// REDIS_URL must not change bucket behavior (documented in-memory stub).
	plain := NewRateLimiter(2, nil, "")
	withRedis := NewRateLimiter(2, nil, "redis://localhost:6379")
	for i := 0; i < 2; i++ {
		if ok, _ := plain.Allow("shared"); !ok {
			t.Fatal("plain limiter should allow")
		}
		if ok, _ := withRedis.Allow("shared"); !ok {
			t.Fatal("redis-flagged limiter must behave identically")
		}
	}
	if ok, _ := withRedis.Allow("shared"); ok {
		t.Fatal("redis-flagged limiter must deny over burst too")
	}
	if !withRedis.redis || plain.redis {
		t.Fatal("redis flag not recorded correctly")
	}
}

// limitApp mounts the general limiter on /g and the login limiter on /login.
func limitApp(general *Limiter) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	app.Get("/g", general.RateLimit(), func(c *fiber.Ctx) error { return c.SendString("ok") })
	app.Post("/login", general.LoginRateLimit(), func(c *fiber.Ctx) error { return c.SendString("ok") })
	return app
}

func doReq(t *testing.T, app *fiber.App, method, target, fwdFor string) int {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if fwdFor != "" {
		req.Header.Set("X-Forwarded-For", fwdFor)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestRateLimit_HTTPAllowsNThen429WithRetryAfter(t *testing.T) {
	general := NewRateLimiter(3, nil, "")
	app := limitApp(general)
	for i := 0; i < 3; i++ {
		if got := doReq(t, app, http.MethodGet, "/g", "10.0.0.1"); got != 200 {
			t.Fatalf("request %d = %d want 200", i+1, got)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/g", nil)
	req.Header.Set("X-Forwarded-For", "10.0.0.1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("429 must carry Retry-After")
	}
}

func TestRateLimit_LoginStricterThanGeneral(t *testing.T) {
	general := NewRateLimiter(30, nil, "") // roomy general bucket
	app := limitApp(general)
	for i := 0; i < 21; i++ {
		if got := doReq(t, app, http.MethodGet, "/g", "10.0.9.9"); got != 200 {
			t.Fatalf("general request %d = %d want 200 (general allows 30/min)", i+1, got)
		}
	}
	for i := 0; i < LoginPerMinute; i++ {
		if got := doReq(t, app, http.MethodPost, "/login", "10.0.9.9"); got != 200 {
			t.Fatalf("login request %d = %d want 200", i+1, got)
		}
	}
	if got := doReq(t, app, http.MethodPost, "/login", "10.0.9.9"); got != http.StatusTooManyRequests {
		t.Fatalf("login request 21 = %d want 429 (login allows %d/min)", got, LoginPerMinute)
	}
}

func TestRateLimit_IPFallbackWhenNoAuthContext(t *testing.T) {
	general := NewRateLimiter(2, nil, "")
	app := limitApp(general)
	// Exhaust IP A's bucket (no auth context -> ip: key).
	if got := doReq(t, app, http.MethodGet, "/g", "10.1.1.1"); got != 200 {
		t.Fatalf("first = %d want 200", got)
	}
	if got := doReq(t, app, http.MethodGet, "/g", "10.1.1.1"); got != 200 {
		t.Fatalf("second = %d want 200", got)
	}
	if got := doReq(t, app, http.MethodGet, "/g", "10.1.1.1"); got != http.StatusTooManyRequests {
		t.Fatalf("third from same IP = %d want 429", got)
	}
	// A different IP gets its own bucket.
	if got := doReq(t, app, http.MethodGet, "/g", "10.2.2.2"); got != 200 {
		t.Fatalf("different IP = %d want 200", got)
	}
}

func TestRateLimit_AuthenticatedUserKeyedByUserID(t *testing.T) {
	general := NewRateLimiter(1, nil, "")
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler(testLogger{})})
	userID := uuid.New()
	app.Use(func(c *fiber.Ctx) error {
		SetAuthContext(c, &AuthContext{UserID: userID, Login: "op", Role: "operator"})
		return c.Next()
	})
	app.Get("/g", general.RateLimit(), func(c *fiber.Ctx) error { return c.SendString("ok") })

	if got := doReq(t, app, http.MethodGet, "/g", ""); got != 200 {
		t.Fatalf("first = %d want 200", got)
	}
	// Same user, different source IP: still the same user: bucket.
	req := httptest.NewRequest(http.MethodGet, "/g", nil)
	req.Header.Set("X-Forwarded-For", "99.99.99.99")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("same user from another IP = %d want 429 (user-keyed, not IP-keyed)", resp.StatusCode)
	}
}
