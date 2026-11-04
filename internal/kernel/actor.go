package kernel

import (
	"context"

	"github.com/google/uuid"
)

type actorCtxKey struct{}

// WithActor returns ctx carrying the authenticated caller's user id. The
// HTTP auth middleware sets it for every resolved request so services that
// do not take an explicit actor argument can still attribute audit rows.
func WithActor(ctx context.Context, id uuid.UUID) context.Context {
	if id == uuid.Nil {
		return ctx
	}
	return context.WithValue(ctx, actorCtxKey{}, id)
}

// ActorFrom returns the caller set by WithActor, or nil for unauthenticated
// work (background jobs, anonymous paths).
func ActorFrom(ctx context.Context) *uuid.UUID {
	id, ok := ctx.Value(actorCtxKey{}).(uuid.UUID)
	if !ok {
		return nil
	}
	return &id
}
