package app

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/audit"
	"docarchive/internal/modules/events"
	extractioninfra "docarchive/internal/modules/extraction/infrastructure"
	"docarchive/internal/modules/identity"
	"docarchive/internal/modules/ingest"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/registry"
	"docarchive/internal/modules/review"
	"docarchive/internal/modules/schema"
	"docarchive/internal/modules/webhooks"
	"docarchive/internal/platform/httpserver"
	"docarchive/internal/platform/postgres"
)

func runAPI(ctx context.Context, d Deps) error {
	srv := httpserver.New(d.Cfg.HTTP, d.Log, map[string]httpserver.ReadinessCheck{
		"postgres": d.Pool.Ping,
		"storage":  d.Storage.Ping,
	})

	// Spec §15: GET /metrics on the root app, NOT under /api/v1.
	httpserver.RegisterMetrics(srv)

	identityMod, err := identity.New(d.Pool, d.Cfg)
	if err != nil {
		return err
	}
	auditMod := audit.New(d.Pool)
	idempotency := httpserver.NewPgxIdempotencyStore(d.Pool)
	limiter := httpserver.NewRateLimiter(httpserver.DefaultPerMinute, d.Log, d.Cfg.Redis.URL)

	// B5 modules. Events uses the process hub singleton (services Emit to it;
	// tests swap it via hub.SetDefaultHub).
	eventsMod := events.New()
	schemaMod := schema.New(d.Pool)
	webhooksMod := webhooks.New(d.Pool, eventsMod.Hub, d.Cfg.Env == "prod", httpserver.ObserveWebhook)

	// Audit journal wiring for mutating services outside the registry/review
	// modules (those take their Auditor through their Deps). The pool-backed
	// write func lets each service record rows in its own transaction.
	auditWrite := auditMod.Service.Write
	auditPool := postgres.BeginPool(d.Pool)
	identityMod.Users.WithAudit(auditPool, auditWrite)
	identityMod.Keys.WithAudit(auditPool, auditWrite)
	schemaMod.Service.WithAudit(auditPool, auditWrite)
	webhooksMod.Service.WithAudit(auditPool, auditWrite)

	// Webhook fan-out runs as a background goroutine in the api process with
	// graceful ctx. Run blocks until ctx ends; no restart needed (it only
	// returns on shutdown).
	go func() {
		_ = webhooksMod.Dispatcher.Run(ctx)
	}()

	api := srv.API()
	// Hardening on every API response.
	api.Use(httpserver.SecurityHeaders())
	api.Use(httpserver.MetricsMiddleware())

	// Ticket-authenticated SSE stream: JWT must never appear in the stream
	// URL, so this route sits BEFORE the auth resolver (the ticket is the
	// credential). Same for login/refresh.
	eventsMod.RegisterStream(api)

	// Login brute-force budget: 20/min per IP, before everything else.
	api.Use("/auth/login", limiter.LoginRateLimit())

	// Public auth routes (no caller yet).
	identityMod.RegisterPublic(api)

	// Everything below requires a resolved caller (JWT bearer OR ApiKey).
	api.Use(identityMod.Resolver())

	// Per-user buckets (600/min; IP fallback for key-auth service callers
	// without a user id — in practice every caller resolves here). Mounted
	// after the resolver so user keys apply; the login path above already
	// carries its stricter IP limiter.
	api.Use(limiter.RateLimit())

	// Idempotency replays (POST with Idempotency-Key) run after auth so the
	// stored key is scoped to (user_id, key).
	api.Use(httpserver.Idempotency(idempotency))

	// Protected module routes with per-route scope enforcement.
	identityMod.RegisterProtected(api)
	auditMod.RegisterProtected(api)
	eventsMod.RegisterProtected(api)
	schemaMod.RegisterProtected(api)
	webhooksMod.RegisterProtected(api)

	extRepo := extractioninfra.NewRepository(d.Pool)
	ingestMod := ingest.NewFull(ingest.Deps{
		Pool:    d.Pool,
		Storage: d.Storage,
		HMACKey: []byte(d.Cfg.Auth.KID + "-upload-tickets"),
		Extraction: application.ExtractionReader(func(ctx context.Context, docID uuid.UUID) (map[string]any, string, error) {
			e, err := extRepo.GetLatestExtraction(ctx, docID)
			if err != nil {
				return nil, "", err
			}
			var fields map[string]any
			if len(e.Fields) > 0 {
				if err := json.Unmarshal(e.Fields, &fields); err != nil {
					return nil, "", kernel.Internal("extraction fields corrupt")
				}
			}
			if fields == nil {
				fields = map[string]any{}
			}
			payload := map[string]any{
				"id": e.ID.String(), "document_id": e.DocumentID.String(),
				"schema": map[string]any{"id": e.SchemaID.String(), "name": e.SchemaName, "version": e.SchemaVersion},
				"model":  e.Model, "overall_confidence": e.OverallConfidence,
				"status": e.Status, "fields": fields,
				"created_at": e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			}
			return payload, kernel.FormatVersion(e.Version), nil
		}),
	})
	ingestMod.Service.WithAudit(auditWrite)
	ingestMod.Uploads.WithAudit(auditPool, auditWrite)
	ingestMod.RegisterRoutes(api)
	regMod := registry.New(registry.Deps{
		Pool:  d.Pool,
		Audit: registryAudit{write: auditMod.Service.Write},
		Queue: exportEnqueuer{pool: d.Pool, queue: d.Queue},
		Store: objectStore{client: d.Storage},
	})
	regMod.RegisterProtected(api)
	reviewMod := review.New(review.Deps{Pool: d.Pool, Audit: reviewAudit{write: auditMod.Service.Write}}, regMod)
	reviewMod.RegisterProtected(api)

	d.Log.Info("api listening", "addr", d.Cfg.HTTP.Addr)
	return srv.Run(ctx)
}
