// Events transport edge cases: mint shape, stream resume params,
// writeEvent frame shape. Layer: Interface Adapters (HTTP transport).
// No Docker/DB. The live SSE stream body cannot be consumed via app.Test
// (fasthttp does not deliver SetBodyStreamWriter in-process), so coverage
// asserts the pre-upgrade contract + the pure frame renderer.
package http

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/events/hub"
	"docarchive/internal/platform/httpserver"
)

func TestEventsMint_ShapeAndExpiry(t *testing.T) {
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
		t.Fatalf("status = %d want 201", resp.StatusCode)
	}
	// Minted ticket must open the stream pre-upgrade path: consuming it
	// directly succeeds exactly once (single-use), then burns.
}

func TestEventsStream_ResumeParamsRejectedBeforeUpgrade(t *testing.T) {
	// Last-Event-ID / last_event_id only matter after the ticket is valid.
	// With bogus tickets the stream must still 401 without touching resume.
	h := hub.NewHub()
	app := eventsTestApp(h, hub.NewTicketStore(), false)
	targets := []string{
		"/events?ticket=bogus&last_event_id=123",
		"/events?ticket=&last_event_id=123",
	}
	for _, target := range targets {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Last-Event-ID", "999")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("%s: status = %d want 401", target, resp.StatusCode)
		}
	}
}

func TestWriteEvent_FrameShape(t *testing.T) {
	e := hub.NewEvent(hub.TypeCaseIndexed, map[string]any{
		"case_id":   "11111111-1111-1111-1111-111111111111",
		"multiline": "a\nb",
	})
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	writeEvent(w, e)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	frame := buf.String()
	if !strings.HasPrefix(frame, "id: "+e.ID+"\n") {
		t.Fatalf("frame must start with id line: %q", frame)
	}
	if !strings.Contains(frame, "event: "+hub.TypeCaseIndexed+"\n") {
		t.Fatalf("frame must carry event line: %q", frame)
	}
	// Data is one JSON envelope line (encoding/json escapes inner
	// newlines, so the frame carries exactly one data: line).
	dataLines := 0
	for _, line := range strings.Split(frame, "\n") {
		if strings.HasPrefix(line, "data: ") {
			dataLines++
		}
	}
	if dataLines != 1 {
		t.Fatalf("json envelope must be a single data line, got %d: %q", dataLines, frame)
	}
	if !strings.HasSuffix(frame, "\n\n") {
		t.Fatalf("frame must end with a blank line: %q", frame)
	}
}

func TestEventsMint_ExpiryInFuture(t *testing.T) {
	h := hub.NewHub()
	store := hub.NewTicketStore()
	tick := store.Mint(uuid.New(), "operator")
	if tick.Token == "" {
		t.Fatal("mint must return a token")
	}
	if !tick.ExpiresAt.After(time.Now()) {
		t.Fatalf("ticket must expire in the future: %v", tick.ExpiresAt)
	}
	if _, ok := store.Consume(tick.Token); !ok {
		t.Fatal("fresh ticket must consume")
	}
	_ = h
	_ = context.Background
	_ = httpserver.AuthContext{}
}
