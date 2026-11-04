// Package application implements the webhook use cases and the delivery
// dispatcher. It declares ports; infrastructure implements persistence.
package application

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/events/hub"
	"docarchive/internal/modules/webhooks/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
)

// WebhookRepository persists webhook subscriptions. Implemented in infrastructure.
type WebhookRepository interface {
	Create(ctx context.Context, w *domain.Webhook, secret string) error
	List(ctx context.Context) ([]domain.Webhook, error)
	Delete(ctx context.Context, id uuid.UUID) error // kernel.ErrNotFound if absent
	Matching(ctx context.Context, typ string) ([]WebhookTarget, error)
	RecordDelivery(ctx context.Context, id uuid.UUID, status *int) error
}

// WebhookTarget pairs a webhook with its stored secret for signing.
type WebhookTarget struct {
	Webhook *domain.Webhook
	Secret  string
}

// HTTPDoer posts deliveries. *http.Client satisfies it directly; tests stub it.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Service manages webhook subscriptions.
type Service struct {
	repo   WebhookRepository
	isProd bool

	auditPool postgres.Beginner
	audit     auditlog.WriteFunc
}

// NewService wires webhook CRUD. isProd = (Env == prod) for the http rule.
func NewService(repo WebhookRepository, isProd bool) *Service {
	return &Service{repo: repo, isProd: isProd}
}

// WithAudit enables the webhook journal (webhook.create / webhook.delete).
// The signing secret is never written to audit rows.
func (s *Service) WithAudit(pool postgres.Beginner, w auditlog.WriteFunc) *Service {
	s.auditPool = pool
	s.audit = w
	return s
}

// Create validates and stores a subscription (secret stored server-side only,
// never returned — spec shows the create response without a secret field).
func (s *Service) Create(ctx context.Context, in domain.NewWebhookInput) (*domain.Webhook, error) {
	w, secrets, err := domain.NewWebhook(in, s.isProd)
	if err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, w, secrets[0]); err != nil {
		return nil, fmt.Errorf("webhooks: create: %w", err)
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "webhook.create", "webhook", w.ID.String(),
		map[string]any{"url": w.URL, "events": w.Events}); err != nil {
		return nil, err
	}
	return w, nil
}

// List returns all subscriptions (newest last; creation order).
func (s *Service) List(ctx context.Context) ([]domain.Webhook, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("webhooks: list: %w", err)
	}
	if out == nil {
		out = []domain.Webhook{}
	}
	return out, nil
}

// Delete removes a subscription (404 when absent).
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	return auditlog.Record(ctx, s.auditPool, s.audit, "webhook.delete", "webhook", id.String(), map[string]any{})
}

// Dispatcher fans hub events out to matching webhooks: POST JSON with
// X-Signature, 10s timeout, 8 exponential retries. It runs as a background
// goroutine in the api process (started from internal/app with graceful ctx).
// After 8 failures the subscription stays (spec) but last_delivery_status
// records the failure. OnDelivery is an optional hook (metrics wiring in
// internal/app); nil means no reporting.
type Dispatcher struct {
	repo       WebhookRepository
	client     HTTPDoer
	hub        *hub.Hub
	maxTries   int
	timeout    time.Duration
	onDelivery func(eventType string, delivered bool)
}

// DispatcherConfig tunes delivery; zero values take spec defaults.
type DispatcherConfig struct {
	MaxTries int           // default 8
	Timeout  time.Duration // default 10s
	// OnDelivery reports each terminal outcome (metrics hook).
	OnDelivery func(eventType string, delivered bool)
}

// NewDispatcher wires fan-out. client is *http.Client in prod, a stub in
// tests (see the "Test double" note in the module doc).
func NewDispatcher(repo WebhookRepository, h *hub.Hub, client HTTPDoer, cfg DispatcherConfig) *Dispatcher {
	maxTries := cfg.MaxTries
	if maxTries <= 0 {
		maxTries = 8
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Dispatcher{repo: repo, client: client, hub: h, maxTries: maxTries, timeout: timeout, onDelivery: cfg.OnDelivery}
}

// ExponentialBackoff is 2^attempt * 100ms capped at 10s (compressed timers:
// tests stub the sleeper, prod sleeps real time).
func ExponentialBackoff(attempt int) time.Duration {
	d := time.Duration(1<<min(attempt, 10)) * 100 * time.Millisecond
	if d > 10*time.Second {
		d = 10 * time.Second
	}
	return d
}

// Run subscribes to the hub and delivers until ctx ends. Delivery itself is
// synchronous per event (webhook volume is low); bursts queue in the
// subscription buffer and drop only on a dead peer (hub contract).
func (d *Dispatcher) Run(ctx context.Context) error {
	ch, unsubscribe, _ := d.hub.Subscribe("service", "")
	defer unsubscribe()
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			d.deliverAll(ctx, e)
		}
	}
}

// deliverAll fans one event out to every matching webhook.
func (d *Dispatcher) deliverAll(ctx context.Context, e hub.Event) {
	targets, err := d.repo.Matching(ctx, e.Type)
	if err != nil || len(targets) == 0 {
		return
	}
	body, err := json.Marshal(map[string]any{
		"id": e.ID, "type": e.Type,
		"created_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
		"data":       e.Data,
	})
	if err != nil {
		return
	}
	for _, t := range targets {
		d.deliverOne(ctx, t, e.Type, body)
	}
}

// deliverOne POSTs with retries and records last_delivery_status.
// status is the last HTTP status, or nil when no response arrived at all.
func (d *Dispatcher) deliverOne(ctx context.Context, t WebhookTarget, typ string, body []byte) {
	var last *int
	for attempt := 0; attempt < d.maxTries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(ExponentialBackoff(attempt)):
			}
		}
		status, ok := d.tryPost(ctx, t, body)
		if ok {
			st := status
			last = &st
			_ = d.repo.RecordDelivery(context.WithoutCancel(ctx), t.Webhook.ID, last)
			if d.onDelivery != nil {
				d.onDelivery(typ, true)
			}
			return
		}
		if status >= 0 {
			st := status
			last = &st
		}
	}
	_ = d.repo.RecordDelivery(context.WithoutCancel(ctx), t.Webhook.ID, last)
	if d.onDelivery != nil {
		d.onDelivery(typ, false)
	}
}

func (d *Dispatcher) tryPost(ctx context.Context, t WebhookTarget, body []byte) (status int, ok bool) {
	pctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, t.Webhook.URL, bytes.NewReader(body))
	if err != nil {
		return -1, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", "sha256="+domain.Sign(t.Secret, body))
	resp, err := d.client.Do(req)
	if err != nil {
		return -1, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, true
	}
	return resp.StatusCode, false
}
