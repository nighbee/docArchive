// Package identity wires local/LDAP login, JWT + rotating refresh sessions,
// users and API keys. Transport depends on application; only internal/app
// instantiates the infrastructure adapters.
package identity

import (
	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/infrastructure"
	identityhttp "docarchive/internal/modules/identity/transport/http"
	"docarchive/internal/platform/config"
)

type Module struct {
	Auth  *application.AuthService
	Users *application.UserService
	Keys  *application.APIKeyService

	usersRepo *infrastructure.UserRepository
	keysRepo  *infrastructure.APIKeyRepository
	issuer    *infrastructure.Ed25519Issuer
	handler   *identityhttp.Handler
	resolver  *identityhttp.Resolver
}

func New(pool *pgxpool.Pool, cfg config.Config) (*Module, error) {
	users := infrastructure.NewUserRepository(pool)
	sessions := infrastructure.NewSessionRepository(pool)
	keys := infrastructure.NewAPIKeyRepository(pool)
	hasher := infrastructure.Argon2Hasher{}
	issuer, err := infrastructure.NewEd25519Issuer(cfg.Auth.PrivateKeyPath, cfg.Auth.KID)
	if err != nil {
		return nil, err
	}
	ldap := infrastructure.NewLDAPClient(cfg.LDAP)
	auth := application.NewAuthService(users, sessions, hasher, issuer, ldap, cfg.Auth.AccessTTL, cfg.Auth.RefreshTTL)
	userSvc := application.NewUserService(users, hasher)
	keySvc := application.NewAPIKeyService(keys)
	return &Module{
		Auth: auth, Users: userSvc, Keys: keySvc,
		usersRepo: users, keysRepo: keys, issuer: issuer,
		handler:  identityhttp.NewHandler(auth, userSvc, keySvc),
		resolver: identityhttp.NewResolver(issuer, keys, users),
	}, nil
}

// Resolver returns the auth middleware (JWT bearer OR ApiKey).
func (m *Module) Resolver() fiber.Handler { return m.resolver.Middleware() }

// RegisterPublic mounts /auth/login + /auth/refresh (no auth required).
func (m *Module) RegisterPublic(r fiber.Router) {
	r.Post("/auth/login", m.handler.LoginPublic())
	r.Post("/auth/refresh", m.handler.RefreshPublic())
}

// RegisterProtected mounts everything else (call behind Resolver).
func (m *Module) RegisterProtected(r fiber.Router) { m.handler.Register(r) }

// Issuer exposes the token issuer for tests.
func (m *Module) Issuer() *infrastructure.Ed25519Issuer { return m.issuer }
