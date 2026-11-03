// Package httpserver builds the Fiber app: middleware, health probes, problem
// errors. Modules mount their routes on the /api/v1 router it exposes.
package httpserver

import (
	"context"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/fiber/v2/middleware/requestid"

	"docarchive/internal/platform/config"
)

// ReadinessCheck reports whether a dependency (PostgreSQL, MinIO, ...) is usable.
type ReadinessCheck func(ctx context.Context) error

type Server struct {
	app  *fiber.App
	api  fiber.Router
	addr string
}

func New(cfg config.HTTP, log *slog.Logger, checks map[string]ReadinessCheck) *Server {
	app := fiber.New(fiber.Config{
		AppName:               "docarchive",
		BodyLimit:             cfg.BodyLimit,
		ReadTimeout:           cfg.ReadTimeout,
		WriteTimeout:          cfg.WriteTimeout,
		ErrorHandler:          errorHandler(log),
		DisableStartupMessage: true,
	})
	app.Use(requestid.New(requestid.Config{Header: "X-Request-Id"}))
	app.Use(recover.New())
	app.Use(accessLog(log))

	app.Get("/healthz", func(c *fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/readyz", func(c *fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.UserContext(), 2*time.Second)
		defer cancel()
		failed := map[string]string{}
		for name, check := range checks {
			if err := check(ctx); err != nil {
				failed[name] = err.Error()
			}
		}
		if len(failed) > 0 {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "unavailable", "failed": failed})
		}
		return c.JSON(fiber.Map{"status": "ready"})
	})

	return &Server{app: app, api: app.Group("/api/v1"), addr: cfg.Addr}
}

// API is the /api/v1 router modules register their handlers on.
func (s *Server) API() fiber.Router { return s.api }

// Run serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) Run(ctx context.Context) error {
	errc := make(chan error, 1)
	go func() { errc <- s.app.Listen(s.addr) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		return s.app.ShutdownWithTimeout(10 * time.Second)
	}
}

func requestID(c *fiber.Ctx) string {
	id, _ := c.Locals(requestid.ConfigDefault.ContextKey).(string)
	return id
}

func accessLog(log *slog.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		if err != nil {
			// Render the problem now so the logged status is the real one.
			err = c.App().ErrorHandler(c, err)
		}
		log.Debug("http", "method", c.Method(), "path", c.Path(), "status", c.Response().StatusCode(),
			"duration", time.Since(start), "request_id", requestID(c))
		return err
	}
}
