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

var _ application.SessionStore = (*SessionRepository)(nil)

// SessionRepository persists refresh-token chains.
type SessionRepository struct {
	db postgres.Querier
}

func NewSessionRepository(db postgres.Querier) *SessionRepository {
	return &SessionRepository{db: db}
}

func (r *SessionRepository) CreateFamily(ctx context.Context, userID uuid.UUID, token domain.RefreshToken) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, family_id, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		token.ID, userID, token.FamilyID, token.TokenHash[:], token.ExpiresAt)
	return err
}

func (r *SessionRepository) GetByHash(ctx context.Context, hash [32]byte) (*domain.RefreshToken, error) {
	var t domain.RefreshToken
	var raw []byte
	err := r.db.QueryRow(ctx, `
		SELECT id, user_id, family_id, token_hash, expires_at, used_at, revoked_at, created_at
		FROM refresh_tokens WHERE token_hash = $1`, hash[:]).Scan(
		&t.ID, &t.UserID, &t.FamilyID, &raw, &t.ExpiresAt, &t.UsedAt, &t.RevokedAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	copy(t.TokenHash[:], raw)
	return &t, nil
}

func (r *SessionRepository) MarkUsed(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx, `UPDATE refresh_tokens SET used_at = $2 WHERE id = $1`, id, at)
	return err
}

func (r *SessionRepository) Rotate(ctx context.Context, oldID uuid.UUID, next domain.RefreshToken, at time.Time) error {
	_, err := r.db.Exec(ctx, `
		WITH used AS (
			UPDATE refresh_tokens SET used_at = $2 WHERE id = $1 RETURNING 1
		)
		INSERT INTO refresh_tokens (id, user_id, family_id, token_hash, expires_at)
		VALUES ($3, $4, $5, $6, $7)`,
		oldID, at, next.ID, next.UserID, next.FamilyID, next.TokenHash[:], next.ExpiresAt)
	return err
}

func (r *SessionRepository) RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = $2 WHERE family_id = $1 AND revoked_at IS NULL`,
		familyID, at)
	return err
}

func (r *SessionRepository) RevokeToken(ctx context.Context, hash [32]byte) error {
	_, err := r.db.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE token_hash = $1`, hash[:])
	return err
}
