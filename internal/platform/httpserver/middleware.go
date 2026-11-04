package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/kernel"
)

// SecurityHeaders sets baseline hardening headers on every API response.
func SecurityHeaders() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "DENY")
		c.Set("Referrer-Policy", "no-referrer")
		c.Set("Cache-Control", "no-store")
		return c.Next()
	}
}

// AuthContext carries the resolved caller for RBAC checks. It is populated by
// the identity auth resolver middleware; RequireScope consumes it.
type AuthContext struct {
	UserID uuid.UUID
	Login  string
	Role   string
	Scopes []string
}

// authContextKey is the c.Locals key for *AuthContext.
const authContextKey = "docarchive.auth"

// AuthFromContext returns the resolved caller, if the auth middleware ran.
func AuthFromContext(c *fiber.Ctx) (*AuthContext, bool) {
	ac, ok := c.Locals(authContextKey).(*AuthContext)
	return ac, ok && ac != nil
}

// SetAuthContext stores the resolved caller for downstream handlers.
func SetAuthContext(c *fiber.Ctx, ac *AuthContext) {
	c.Locals(authContextKey, ac)
	if ac != nil {
		// Services below the transport read the caller for audit rows.
		c.SetUserContext(kernel.WithActor(c.UserContext(), ac.UserID))
	}
}

// HasScope reports whether the caller holds a scope (admin wildcard aside:
// admin must still be denied document content at the service layer per spec).
func (a *AuthContext) HasScope(scope string) bool {
	for _, s := range a.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// RequireScope enforces RBAC per route. Missing auth context -> 401;
// missing scope -> 404 (not 403) so object existence never leaks (BOLA,
// spec TC-SEC-02): service layers return kernel.ErrNotFound when the caller
// lacks documents:read on object reads.
func RequireScope(scopes ...string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		ac, ok := AuthFromContext(c)
		if !ok {
			return kernel.Unauthorized("authentication required")
		}
		for _, want := range scopes {
			if ac.HasScope(want) {
				return c.Next()
			}
		}
		// Hide existence: callers without the scope see "not found".
		return kernel.NotFound("resource not found")
	}
}

// IdempotencyStore persists replayable POST responses.
type IdempotencyStore interface {
	Load(ctx context.Context, userID uuid.UUID, key uuid.UUID) (status int, body []byte, found bool, err error)
	Save(ctx context.Context, userID uuid.UUID, key uuid.UUID, method, path string, status int, body []byte) error
}

// PgxIdempotencyStore is the idempotency_keys-backed store.
type PgxIdempotencyStore struct {
	pool *pgxpool.Pool
}

func NewPgxIdempotencyStore(pool *pgxpool.Pool) *PgxIdempotencyStore {
	return &PgxIdempotencyStore{pool: pool}
}

func (s *PgxIdempotencyStore) Load(ctx context.Context, userID uuid.UUID, key uuid.UUID) (int, []byte, bool, error) {
	var status int
	var body []byte
	err := s.pool.QueryRow(ctx,
		`SELECT status_code, response FROM idempotency_keys WHERE user_id = $1 AND key = $2`,
		userID, key).Scan(&status, &body)
	if err != nil {
		//nolint:nilerr // handled: cache miss is not an error, caller proceeds uncached
		return 0, nil, false, nil
	}
	return status, body, true, nil
}

func (s *PgxIdempotencyStore) Save(ctx context.Context, userID uuid.UUID, key uuid.UUID, method, path string, status int, body []byte) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO idempotency_keys (key, user_id, method, path, status_code, response)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id, key) DO NOTHING`,
		key, userID, method, path, status, body)
	return err
}

// Idempotency replays stored POST responses when Idempotency-Key is present.
// Only applies to POST; other methods pass through. Malformed keys -> 400.
func Idempotency(store IdempotencyStore) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if c.Method() != fiber.MethodPost {
			return c.Next()
		}
		raw := c.Get("Idempotency-Key")
		if raw == "" {
			return c.Next()
		}
		key, err := uuid.Parse(raw)
		if err != nil {
			return kernel.BadRequest("Idempotency-Key must be a UUID")
		}
		ac, ok := AuthFromContext(c)
		if !ok {
			// Auth resolver runs before this middleware in api.go; without a
			// caller there is nothing to scope the key to.
			return kernel.Unauthorized("authentication required")
		}
		ctx := c.UserContext()
		if status, body, found, err := store.Load(ctx, ac.UserID, key); err == nil && found {
			c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
			c.Set("Idempotent-Replayed", "true")
			return c.Status(status).Send(body)
		}
		if err := c.Next(); err != nil {
			return err
		}
		status := c.Response().StatusCode()
		body := bytes.Clone(c.Response().Body())
		// Persist best-effort: a save failure must not fail the request.
		_ = store.Save(context.WithoutCancel(ctx), ac.UserID, key, c.Method(), c.Path(), status, cloneJSON(body))
		return nil
	}
}

func cloneJSON(body []byte) []byte {
	if len(bytes.TrimSpace(body)) == 0 {
		return []byte("{}")
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return append([]byte(nil), body...)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return append([]byte(nil), body...)
	}
	return out
}

// PurgeIdempotencyKeys deletes rows older than ttl (scheduler calls this).
func PurgeIdempotencyKeys(ctx context.Context, pool *pgxpool.Pool, ttl time.Duration) (int64, error) {
	tag, err := pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE created_at < now() - make_interval('secs' => $1)`, ttl.Seconds())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
