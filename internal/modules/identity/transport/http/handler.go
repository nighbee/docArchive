package http

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/httpserver"
)

// Handler serves /auth, /users, /api-keys. Mounted in identity.Module.
type Handler struct {
	auth  *application.AuthService
	users *application.UserService
	keys  *application.APIKeyService
}

func NewHandler(auth *application.AuthService, users *application.UserService, keys *application.APIKeyService) *Handler {
	return &Handler{auth: auth, users: users, keys: keys}
}

// Register mounts identity routes with scope enforcement:
//
//	POST /auth/login   (rate-limited 20/min/IP at gateway; see docs)
//	POST /auth/refresh POST /auth/logout  GET /auth/me
//	GET/POST /users    PATCH /users/:id            (users:write)
//	POST /api-keys     DELETE /api-keys/:id        (apikeys:write)
func (h *Handler) Register(r fiber.Router) {
	r.Post("/auth/login", h.login)
	r.Post("/auth/refresh", h.refresh)
	r.Post("/auth/logout", h.logout)
	r.Get("/auth/me", h.me)

	users := r.Group("/users", httpserver.RequireScope(domain.ScopeUsersWrite))
	users.Get("/", h.listUsers)
	users.Post("/", h.createUser)
	users.Patch("/:user_id", h.updateUser)

	keys := r.Group("/api-keys", httpserver.RequireScope(domain.ScopeAPIKeysWrite))
	keys.Post("/", h.createAPIKey)
	keys.Delete("/:key_id", h.revokeAPIKey)
}

// LoginPublic exposes login for mounting before the auth resolver.
func (h *Handler) LoginPublic() fiber.Handler { return h.login }

// RefreshPublic exposes refresh for mounting before the auth resolver.
func (h *Handler) RefreshPublic() fiber.Handler { return h.refresh }

type loginRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
	Provider string `json:"provider"`
}

type tokenResponse struct {
	AccessToken string      `json:"access_token"`
	TokenType   string      `json:"token_type"`
	ExpiresIn   int64       `json:"expires_in"`
	User        userPayload `json:"user"`
}

type userPayload struct {
	ID        uuid.UUID  `json:"id"`
	Login     string     `json:"login"`
	FullName  string     `json:"full_name"`
	Role      string     `json:"role"`
	Scopes    []string   `json:"scopes"`
	Provider  string     `json:"provider"`
	Status    string     `json:"status"`
	LastLogin *time.Time `json:"last_login_at"`
}

func toUserPayload(u *domain.User, scopes []string) userPayload {
	status := "active"
	if u.Disabled {
		status = "blocked"
	}
	return userPayload{ID: u.ID, Login: u.Login, FullName: u.DisplayName,
		Role: string(u.Role), Scopes: scopes, Provider: u.Source,
		Status: status, LastLogin: u.LastLoginAt}
}

func (h *Handler) login(c *fiber.Ctx) error {
	var req loginRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	tokens, err := h.auth.Login(c.UserContext(), application.LoginInput{
		Login: req.Login, Password: req.Password, Provider: req.Provider,
	})
	if err != nil {
		return err
	}
	c.Cookie(&fiber.Cookie{
		Name: "refresh_token", Value: tokens.RefreshToken,
		Path: "/api/v1/auth", MaxAge: 7 * 24 * 3600,
		HTTPOnly: true, SameSite: "Strict", Secure: c.Protocol() == "https",
	})
	return c.JSON(tokenResponse{AccessToken: tokens.AccessToken,
		TokenType: "Bearer", ExpiresIn: tokens.ExpiresIn,
		User: toUserPayload(tokens.User, tokens.Scopes)})
}

func (h *Handler) refresh(c *fiber.Ctx) error {
	raw := c.Cookies("refresh_token")
	if raw == "" {
		return kernel.RefreshInvalid("missing refresh_token cookie")
	}
	tokens, err := h.auth.Refresh(c.UserContext(), raw)
	if err != nil {
		// Reused family: burn the cookie too.
		if kernel.CodeOf(err) == kernel.CodeRefreshReused {
			c.ClearCookie("refresh_token")
		}
		return err
	}
	c.Cookie(&fiber.Cookie{
		Name: "refresh_token", Value: tokens.RefreshToken,
		Path: "/api/v1/auth", MaxAge: 7 * 24 * 3600,
		HTTPOnly: true, SameSite: "Strict", Secure: c.Protocol() == "https",
	})
	return c.JSON(tokenResponse{AccessToken: tokens.AccessToken,
		TokenType: "Bearer", ExpiresIn: tokens.ExpiresIn,
		User: toUserPayload(tokens.User, tokens.Scopes)})
}

func (h *Handler) logout(c *fiber.Ctx) error {
	if raw := c.Cookies("refresh_token"); raw != "" {
		_ = h.auth.Logout(c.UserContext(), raw)
	}
	c.ClearCookie("refresh_token")
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) me(c *fiber.Ctx) error {
	ac, ok := httpserver.AuthFromContext(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	u, err := h.auth.Me(c.UserContext(), ac.UserID)
	if err != nil {
		return err
	}
	return c.JSON(toUserPayload(u, ac.Scopes))
}

type createUserRequest struct {
	Login     string `json:"login"`
	FullName  string `json:"full_name"`
	Role      string `json:"role"`
	Provider  string `json:"provider"`
}

func (h *Handler) listUsers(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	users, next, err := h.users.List(c.UserContext(), limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	items := make([]userPayload, 0, len(users))
	for i := range users {
		items = append(items, toUserPayload(&users[i], domain.ScopesForRole(users[i].Role)))
	}
	if next == "" {
		return c.JSON(items)
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (h *Handler) createUser(c *fiber.Ctx) error {
	var req createUserRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	res, err := h.users.Create(c.UserContext(), application.CreateUserInput{
		Login: req.Login, FullName: req.FullName,
		Role: domain.Role(req.Role), Provider: req.Provider,
	})
	if err != nil {
		return err
	}
	// Temporary password returned once (never logged).
	c.Set("X-Temporary-Password", res.TemporaryPasswd)
	return c.Status(fiber.StatusCreated).JSON(toUserPayload(res.User, domain.ScopesForRole(res.User.Role)))
}

func (h *Handler) updateUser(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("user_id"))
	if err != nil {
		return kernel.NotFound("user not found")
	}
	var body struct {
		Role   *string `json:"role"`
		Status *string `json:"status"`
	}
	if err := c.BodyParser(&body); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	in := application.UpdateUserInput{Status: body.Status}
	if body.Role != nil {
		r := domain.Role(*body.Role)
		in.Role = &r
	}
	u, err := h.users.Update(c.UserContext(), id, in)
	if err != nil {
		return err
	}
	c.Set("ETag", kernel.FormatVersion(1))
	return c.JSON(toUserPayload(u, domain.ScopesForRole(u.Role)))
}

type createKeyRequest struct {
	Name      string     `json:"name"`
	Scopes    []string   `json:"scopes"`
	ExpiresAt *time.Time `json:"expires_at"`
	AllowedIP []string   `json:"allowed_ips"`
}

func (h *Handler) createAPIKey(c *fiber.Ctx) error {
	var req createKeyRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	ac, _ := httpserver.AuthFromContext(c)
	owner := uuid.Nil
	if ac != nil {
		owner = ac.UserID
	}
	res, err := h.keys.Create(c.UserContext(), application.CreateKeyInput{
		Name: req.Name, Scopes: req.Scopes, ExpiresAt: req.ExpiresAt,
		AllowedIP: req.AllowedIP, OwnerID: owner,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id": res.Key.ID, "key": res.Secret, "prefix": res.Key.Prefix,
		"scopes": res.Key.Scopes, "expires_at": res.Key.ExpiresAt,
	})
}

func (h *Handler) revokeAPIKey(c *fiber.Ctx) error {
	id, err := uuid.Parse(strings.TrimSpace(c.Params("key_id")))
	if err != nil {
		return kernel.NotFound("api key not found")
	}
	if err := h.keys.Revoke(c.UserContext(), id); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
