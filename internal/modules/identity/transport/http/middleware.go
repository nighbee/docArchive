package http

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/infrastructure"
	"docarchive/internal/platform/httpserver"
)

// Resolver authenticates every request via JWT bearer OR ApiKey header and
// loads scopes into the httpserver auth context for RequireScope.
type Resolver struct {
	issuer application.TokenIssuer
	keys   *infrastructure.APIKeyRepository
	users  *infrastructure.UserRepository
}

func NewResolver(issuer application.TokenIssuer, keys *infrastructure.APIKeyRepository, users *infrastructure.UserRepository) *Resolver {
	return &Resolver{issuer: issuer, keys: keys, users: users}
}

// Middleware resolves the caller or returns 401. Public routes (login) must
// be mounted before this middleware runs.
func (r *Resolver) Middleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		ctx := c.UserContext()
		if token := bearerToken(c); token != "" {
			id, role, scopes, err := r.issuer.VerifyAccess(token)
			if err != nil {
				return kernel.Unauthorized("invalid or expired token")
			}
			u, err := r.users.GetByID(ctx, id)
			if err != nil {
				return kernel.Unauthorized("account not found")
			}
			if u.Disabled || u.IsLocked(time.Now()) {
				return kernel.Unauthorized("account unavailable")
			}
			httpserver.SetAuthContext(c, &httpserver.AuthContext{
				UserID: id, Login: u.Login, Role: string(role), Scopes: scopes,
			})
			return c.Next()
		}
		if raw := apiKey(c); raw != "" {
			k, err := r.keys.FindValid(ctx, raw, time.Now())
			if err != nil {
				return kernel.Unauthorized("invalid api key")
			}
			if !k.AllowsIP(c.IP()) {
				return kernel.Unauthorized("api key not allowed from this IP")
			}
			u, err := r.users.GetByID(ctx, k.UserID)
			if err != nil {
				return kernel.Unauthorized("account not found")
			}
			if u.Disabled {
				return kernel.Unauthorized("account unavailable")
			}
			_ = r.keys.TouchLastUsed(ctx, k.ID, time.Now())
			httpserver.SetAuthContext(c, &httpserver.AuthContext{
				UserID: u.ID, Login: u.Login, Role: string(u.Role), Scopes: k.Scopes,
			})
			return c.Next()
		}
		return kernel.Unauthorized("authentication required")
	}
}

func bearerToken(c *fiber.Ctx) string {
	h := c.Get(fiber.HeaderAuthorization)
	if h == "" {
		return ""
	}
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func apiKey(c *fiber.Ctx) string {
	h := c.Get(fiber.HeaderAuthorization)
	if len(h) > 7 && strings.EqualFold(h[:7], "apikey ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}
