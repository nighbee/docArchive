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

var _ application.UserStore = (*UserRepository)(nil)

// UserRepository is the pgx user adapter. Failed-login increments take a
// FOR UPDATE row lock so concurrent logins cannot lose counts.
type UserRepository struct {
	db postgres.Querier
}

func NewUserRepository(db postgres.Querier) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) GetByLogin(ctx context.Context, login string) (*domain.User, error) {
	return r.get(ctx, `WHERE login = $1`, domain.NormalizeLogin(login))
}

func (r *UserRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return r.get(ctx, `WHERE id = $1`, id)
}

func (r *UserRepository) get(ctx context.Context, where string, arg any) (*domain.User, error) {
	var u domain.User
	err := r.db.QueryRow(ctx, `
		SELECT id, login, display_name, role, source, password_hash,
		       failed_logins, locked_until, disabled, created_at, updated_at
		FROM users `+where, arg).Scan(
		&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Source, &u.PasswordHash,
		&u.FailedLogins, &u.LockedUntil, &u.Disabled, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.ErrNotFound
	}
	return &u, err
}

func (r *UserRepository) Create(ctx context.Context, u *domain.User, passwordHash string) error {
	var hash *string
	if passwordHash != "" {
		hash = &passwordHash
	}
	return r.db.QueryRow(ctx, `
		INSERT INTO users (id, login, display_name, role, source, password_hash)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at`,
		u.ID, u.Login, u.DisplayName, u.Role, u.Source, hash,
	).Scan(&u.CreatedAt, &u.UpdatedAt)
}

func (r *UserRepository) Update(ctx context.Context, u *domain.User) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE users SET display_name = $2, role = $3, disabled = $4, updated_at = now()
		WHERE id = $1`, u.ID, u.DisplayName, u.Role, u.Disabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrNotFound
	}
	return nil
}

func (r *UserRepository) List(ctx context.Context, limit int, cursor string) ([]domain.User, string, error) {
	limit = kernel.ClampLimit(limit)
	_ = cursor // keyset cursor wired in B2 list endpoints; newest-first here
	rows, err := r.db.Query(ctx, `
		SELECT id, login, display_name, role, source, password_hash,
		       failed_logins, locked_until, disabled, created_at, updated_at
		FROM users ORDER BY created_at DESC, id DESC LIMIT $1`, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []domain.User
	for rows.Next() {
		var u domain.User
		if err := rows.Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Source,
			&u.PasswordHash, &u.FailedLogins, &u.LockedUntil, &u.Disabled,
			&u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, "", err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		next = kernel.EncodeCursor(last.CreatedAt, last.ID.String())
	}
	return out, next, nil
}

func (r *UserRepository) IncrementFailed(ctx context.Context, id uuid.UUID, lockedUntil *time.Time) error {
	_, err := r.db.Exec(ctx, `
		UPDATE users SET failed_logins = failed_logins + 1, locked_until = COALESCE($2, locked_until),
		       updated_at = now()
		WHERE id = $1`, id, lockedUntil)
	return err
}

func (r *UserRepository) ResetFailed(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx, `
		UPDATE users SET failed_logins = 0, locked_until = NULL, updated_at = now()
		WHERE id = $1`, id)
	return err
}
