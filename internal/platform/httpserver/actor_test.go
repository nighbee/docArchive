package httpserver

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// SetAuthContext must carry the caller into the request context so services
// below the transport can attribute audit rows without an explicit argument.
func TestSetAuthContextPropagatesActor(t *testing.T) {
	id := uuid.New()
	app := fiber.New()
	var got *uuid.UUID
	app.Get("/", func(c *fiber.Ctx) error {
		SetAuthContext(c, &AuthContext{UserID: id})
		got = kernel.ActorFrom(c.UserContext())
		return c.SendStatus(fiber.StatusNoContent)
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	if got == nil || *got != id {
		t.Fatalf("actor in request ctx = %v, want %s", got, id)
	}
}
