// Package infrastructure holds outbound adapters for webhooks (PostgreSQL
// persistence) that implement the application ports.
package infrastructure

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/webhooks/application"
	"docarchive/internal/modules/webhooks/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.WebhookRepository = (*WebhookRepository)(nil)

// WebhookRepository is the pgx adapter. Secrets are stored server-side and
// returned only through Matching (for signing); list/get paths never expose
// them, and the create HTTP response omits the secret per spec.
type WebhookRepository struct {
	db postgres.Querier
}

// NewWebhookRepository binds the adapter to a pool (or tx in tests).
func NewWebhookRepository(db postgres.Querier) *WebhookRepository {
	return &WebhookRepository{db: db}
}

// Create stores a subscription with its secret.
func (r *WebhookRepository) Create(ctx context.Context, w *domain.Webhook, secret string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO webhooks (id, url, events, secret, created_by)
		VALUES ($1, $2, $3, $4, $5)`,
		w.ID, w.URL, w.Events, secret, nullUUID(w.CreatedBy))
	return err
}

// List returns all subscriptions in creation order.
func (r *WebhookRepository) List(ctx context.Context) ([]domain.Webhook, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, url, events, created_by, created_at, last_delivery_status
		FROM webhooks ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.Webhook{}
	}
	return out, nil
}

// Delete removes a subscription (kernel.ErrNotFound when absent).
func (r *WebhookRepository) Delete(ctx context.Context, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM webhooks WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	return nil
}

// Matching returns webhooks subscribed to typ with their secrets for signing.
func (r *WebhookRepository) Matching(ctx context.Context, typ string) ([]application.WebhookTarget, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, url, events, secret, created_by, created_at, last_delivery_status
		FROM webhooks WHERE $1 = ANY (events)`, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []application.WebhookTarget
	for rows.Next() {
		var w domain.Webhook
		var createdBy *uuid.UUID
		var secret string
		if err := rows.Scan(&w.ID, &w.URL, &w.Events, &secret,
			&createdBy, &w.CreatedAt, &w.LastDeliveryStatus); err != nil {
			return nil, err
		}
		if createdBy != nil {
			w.CreatedBy = *createdBy
		}
		if w.Events == nil {
			w.Events = []string{}
		}
		out = append(out, application.WebhookTarget{Webhook: &w, Secret: secret})
	}
	return out, rows.Err()
}

// RecordDelivery stores the last HTTP status (nil when no response arrived).
func (r *WebhookRepository) RecordDelivery(ctx context.Context, id uuid.UUID, status *int) error {
	var v any
	if status != nil {
		v = *status
	}
	tag, err := r.db.Exec(ctx, `UPDATE webhooks SET last_delivery_status = $2 WHERE id = $1`, id, v)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	return nil
}

func scanWebhook(row pgx.Row) (*domain.Webhook, error) {
	var w domain.Webhook
	var createdBy *uuid.UUID
	if err := row.Scan(&w.ID, &w.URL, &w.Events, &createdBy, &w.CreatedAt, &w.LastDeliveryStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	if createdBy != nil {
		w.CreatedBy = *createdBy
	}
	if w.Events == nil {
		w.Events = []string{}
	}
	return &w, nil
}

func nullUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}
