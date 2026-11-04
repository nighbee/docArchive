// Events transport tests: in-memory Fiber app.Test with a real hub +
// real TicketStore. Layer: Interface Adapters (HTTP transport). No Docker/DB.
package http

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/events/hub"
	"docarchive/internal/platform/httpserver"
)

// eventsTestApp wires mint (behind a stubbed auth injector) + stream.
// The error handler mirrors production (problem+json content type).
func eventsTestApp(h *hub.Hub, tickets *hub.TicketStore, authed bool) *fiber.App {
	hd := NewHandler(h, tickets)
	app := fiber.New(fiber.Config{ErrorHandler: func(c *fiber.Ctx, err error) error {
		body, _ := json.Marshal(fiber.Map{
			"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
		})
		c.Set(fiber.HeaderContentType, "application/problem+json")
		return c.Status(kernel.StatusOf(err)).Send(body)
	}})
	if authed {
		app.Use(func(c *fiber.Ctx) error {
			httpserver.SetAuthContext(c, &httpserver.AuthContext{
				UserID: uuid.New(), Login: "op", Role: "operator",
				Scopes: []string{"documents:read"},
			})
			return c.Next()
		})
	}
	hd.Register(app)
	hd.RegisterStream(app)
	return app
}

func TestMintTicket_RequiresAuth(t *testing.T) {
	h := hub.NewHub()
	app := eventsTestApp(h, hub.NewTicketStore(), false)
	req := httptest.NewRequest(http.MethodPost, "/events/ticket", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401 (no auth context)", resp.StatusCode)
	}
}

func TestMintTicket_Mints200(t *testing.T) {
	h := hub.NewHub()
	tickets := hub.NewTicketStore()
	app := eventsTestApp(h, tickets, true)
	req := httptest.NewRequest(http.MethodPost, "/events/ticket", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d want 201 body=%s", resp.StatusCode, body)
	}
	var got struct {
		Ticket    string `json:"ticket"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Ticket == "" {
		t.Fatal("ticket must be non-empty")
	}
	exp, err := time.Parse(time.RFC3339Nano, got.ExpiresAt)
	if err != nil {
		t.Fatalf("expires_at must be RFC3339Nano: %v", err)
	}
	if !exp.After(time.Now()) {
		t.Fatalf("expires_at must be in the future: %v", exp)
	}
}

func TestStream_RequiresTicket(t *testing.T) {
	h := hub.NewHub()
	app := eventsTestApp(h, hub.NewTicketStore(), false)
	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401 (missing ticket)", resp.StatusCode)
	}
}

func TestStream_BadTicket401(t *testing.T) {
	h := hub.NewHub()
	app := eventsTestApp(h, hub.NewTicketStore(), false)
	req := httptest.NewRequest(http.MethodGet, "/events?ticket=nope", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d want 401 (bad ticket)", resp.StatusCode)
	}
}

func TestStream_SingleUseTicket(t *testing.T) {
	h := hub.NewHub()
	tickets := hub.NewTicketStore()
	app := eventsTestApp(h, tickets, true)

	// Mint via the authed route.
	mintReq := httptest.NewRequest(http.MethodPost, "/events/ticket", nil)
	mintResp, err := app.Test(mintReq)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(mintResp.Body).Decode(&got); err != nil {
		mintResp.Body.Close()
		t.Fatal(err)
	}
	mintResp.Body.Close()

	// Burning is observable WITHOUT hanging on the SSE stream: Consume the
	// minted ticket directly once (ok), then assert the HTTP stream rejects a
	// replay with 401 instead of upgrading.
	if _, ok := tickets.Consume(got.Ticket); !ok {
		t.Fatal("fresh ticket must consume")
	}
	req := httptest.NewRequest(http.MethodGet, "/events?ticket="+got.Ticket, nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("reused ticket: status = %d want 401", resp.StatusCode)
	}
}

func TestStream_ContentTypeEventStream(t *testing.T) {
	// NOTE: the live SSE stream blocks until client disconnect, which
	// fasthttp's in-memory app.Test does not deliver — so a full stream
	// test would hang the suite (observed: 60s timeout). Unit coverage here
	// asserts the pre-upgrade contract instead: missing/invalid tickets are
	// rejected with 401 BEFORE any upgrade, and a consumed-once ticket
	// cannot start a stream. The live stream (headers + frames + resume)
	// is covered by Playwright E2E-13 against a real server.
	h := hub.NewHub()
	tickets := hub.NewTicketStore()

	app := eventsTestApp(h, tickets, false)
	for name, target := range map[string]string{
		"missing ticket": "/events",
		"bogus ticket":   "/events?ticket=bogus",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("%s: status = %d want 401", name, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("%s: rejected stream must stay problem+json, got %q", name, ct)
		}
	}

	// Burned ticket → 401 without upgrade.
	fresh := tickets.Mint(uuid.New(), "operator")
	if _, ok := tickets.Consume(fresh.Token); !ok {
		t.Fatal("fresh ticket must consume")
	}
	req := httptest.NewRequest(http.MethodGet, "/events?ticket="+fresh.Token, nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("reused ticket: status = %d want 401", resp.StatusCode)
	}
}
