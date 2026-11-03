package infrastructure

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.APIKeyStore = (*APIKeyRepository)(nil)

// APIKeyRepository looks up by prefix, then compares hashes in Go
// (constant-time) so timing never leaks which prefix matched.
type APIKeyRepository struct {
	db postgres.Querier
}

func NewAPIKeyRepository(db postgres.Querier) *APIKeyRepository {
	return &APIKeyRepository{db: db}
}

func (r *APIKeyRepository) Create(ctx context.Context, k *domain.APIKey) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		k.ID, k.UserID, k.Name, k.Prefix, k.KeyHash[:], k.Scopes)
	return err
}

func (r *APIKeyRepository) GetByPrefix(ctx context.Context, prefix string) ([]domain.APIKey, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, user_id, name, prefix, key_hash, scopes, last_used_at, revoked_at, created_at
		FROM api_keys WHERE prefix = $1`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.APIKey
	for rows.Next() {
		var k domain.APIKey
		var raw []byte
		var lastUsed *time.Time
		var revoked *time.Time
		var created time.Time
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.Prefix, &raw, &k.Scopes,
			&lastUsed, &revoked, &created); err != nil {
			return nil, err
		}
		copy(k.KeyHash[:], raw)
		k.LastUsed = lastUsed
		k.RevokedAt = revoked
		k.CreatedAt = created
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, kernel.ErrNotFound
	}
	return out, nil
}

// FindValid resolves a raw presented key: prefix lookup + constant-time compare.
func (r *APIKeyRepository) FindValid(ctx context.Context, raw string, now time.Time) (*domain.APIKey, error) {
	prefix := domain.KeyPrefixOf(raw)
	if prefix == "" {
		return nil, kernel.ErrNotFound
	}
	candidates, err := r.GetByPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	want := domain.HashRefreshToken(raw)
	for i := range candidates {
		if domain.ConstantTimeEqual(candidates[i].KeyHash, want) && candidates[i].IsUsable(now) {
			k := candidates[i]
			return &k, nil
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.ErrNotFound
	}
	return nil, kernel.ErrNotFound
}

func (r *APIKeyRepository) Revoke(ctx context.Context, id uuid.UUID, at time.Time) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE api_keys SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	return nil
}

func (r *APIKeyRepository) TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx, `UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, id, at)
	return err
}
