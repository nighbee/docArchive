package kernel

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestActorRoundTrip(t *testing.T) {
	id := uuid.New()
	ctx := WithActor(context.Background(), id)
	got := ActorFrom(ctx)
	if got == nil || *got != id {
		t.Fatalf("ActorFrom = %v, want %s", got, id)
	}
}

func TestActorAbsent(t *testing.T) {
	if got := ActorFrom(context.Background()); got != nil {
		t.Fatalf("ActorFrom on bare ctx = %v, want nil", got)
	}
}

func TestActorNilIDIgnored(t *testing.T) {
	ctx := WithActor(context.Background(), uuid.Nil)
	if got := ActorFrom(ctx); got != nil {
		t.Fatalf("nil uuid must not attribute an actor, got %v", got)
	}
}
