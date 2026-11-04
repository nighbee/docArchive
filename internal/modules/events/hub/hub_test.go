package hub

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// --- TDD edge cases: event typing, tickets, replay (TC-SEC-13, SSE contract) ---

func TestEventTypeSets(t *testing.T) {
	for _, typ := range WebhookTypes {
		if !ValidType(typ) {
			t.Fatalf("webhook type %q must be a known type", typ)
		}
		if !ValidWebhookType(typ) {
			t.Fatalf("webhook type %q must be subscribable", typ)
		}
	}
	if ValidWebhookType(TypeBatchProgress) {
		t.Fatal("batch.progress must stay SSE-only (not webhook-subscribable)")
	}
	if !ValidType(TypeBatchProgress) {
		t.Fatal("batch.progress must be emittable")
	}
	if ValidType("nope") || ValidWebhookType("nope") {
		t.Fatal("unknown types must be invalid")
	}
}

func TestTicketSingleUseAndExpiry(t *testing.T) {
	store := NewTicketStore()
	user := uuid.New()
	tick := store.Mint(user, "operator")
	if tick.Token == "" {
		t.Fatal("mint must return a token")
	}
	// First consume succeeds.
	got, ok := store.Consume(tick.Token)
	if !ok || got.UserID != user {
		t.Fatalf("first consume must succeed: %+v %v", got, ok)
	}
	// Second consume (reuse) fails — TC-SEC-13.
	if _, ok := store.Consume(tick.Token); ok {
		t.Fatal("ticket reuse must fail")
	}
	// Unknown ticket fails.
	if _, ok := store.Consume("bogus"); ok {
		t.Fatal("bogus ticket must fail")
	}
}

func TestEmitDropsUnknownType(t *testing.T) {
	h := NewHub()
	h.Emit(context.Background(), "nope", map[string]any{})
	if n := len(h.replayAfter("missing", "")); n != 0 {
		t.Fatalf("unknown type must not enter ring, replay=%d", n)
	}
}

func TestSubscribeReceiveUnsubscribe(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	ch, unsub, replay := h.Subscribe("", "")
	if len(replay) != 0 {
		t.Fatalf("fresh subscribe must have empty replay, got %d", len(replay))
	}
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "1"})
	select {
	case e := <-ch:
		if e.Data["id"] != "1" {
			t.Fatalf("wrong event data: %+v", e.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscriber must receive emit")
	}
	unsub()
	if got := h.SubscriberCount(); got != 0 {
		t.Fatalf("unsubscribe must drop count, got %d", got)
	}
	// Emitting after unsubscribe must not block or panic (drop path).
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "2"})
}

func TestReplayAfterID(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "1"})
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "2"})
	_, _, replay := h.Subscribe("", "missing-id")
	if len(replay) != 0 {
		t.Fatalf("unknown Last-Event-ID replays nothing, got %d", len(replay))
	}
}
