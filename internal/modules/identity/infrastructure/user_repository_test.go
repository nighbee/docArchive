// Package infrastructure exercises identity repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): role mapping, NULL locks,
// create echo, failed-login/lock execs.
package infrastructure

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
)

// userRow builds the 11-column users SELECT scan shape:
// id, login, display_name, role, source, password_hash, failed_logins,
// locked_until, disabled, created_at, updated_at.
func userRow(id uuid.UUID, login, displayName string, role domain.Role, source, hash string, failed int, lockedUntil *time.Time, disabled bool, createdAt, updatedAt time.Time) []any {
	return []any{id, login, displayName, role, source, hash, failed, lockedUntil, disabled, createdAt, updatedAt}
}

func TestUserRepository_GetByLoginNotFound(t *testing.T) {
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(_ ...any) error { return pgx.ErrNoRows }}
		},
	}
	r := NewUserRepository(q)
	if _, err := r.GetByLogin(context.Background(), "Ghost@Example.COM"); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("want 404 for missing login, got %v", err)
	}
}

func TestUserRepository_CreateReturnsTimestamps(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(dest ...any) error {
				if len(dest) != 2 {
					return errScanMismatch
				}
				if err := assign(dest[0], now); err != nil {
					return err
				}
				return assign(dest[1], now)
			}}
		},
	}
	r := NewUserRepository(q)
	u := &domain.User{ID: uuid.New(), Login: "op1", DisplayName: "Op", Role: domain.RoleOperator, Source: "local"}
	if err := r.Create(context.Background(), u, "phc-hash"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !u.CreatedAt.Equal(now) || !u.UpdatedAt.Equal(now) {
		t.Fatalf("Create must echo created_at/updated_at, got %+v", u)
	}
}

func TestUserRepository_RoleMappingAndLock(t *testing.T) {
	id := uuid.New()
	now := time.Now().Truncate(time.Millisecond)
	lock := now.Add(time.Hour)
	rows := [][]any{
		userRow(id, "op1", "Op One", domain.RoleOperator, "local", "hash", 2, &lock, false, now, now),
		userRow(id, "svc", "Svc", domain.RoleService, "local", "", 0, nil, false, now, now),
	}
	tests := []struct {
		name       string
		row        []any
		wantRole   domain.Role
		wantLocked bool
	}{
		{name: "operator locked", row: rows[0], wantRole: domain.RoleOperator, wantLocked: true},
		{name: "service unlocked", row: rows[1], wantRole: domain.RoleService, wantLocked: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				row: func(_ context.Context, _ string, _ ...any) pgx.Row {
					row := tt.row
					return fakeRow{scan: func(dest ...any) error {
						if len(dest) != len(row) {
							return errScanMismatch
						}
						for i := range dest {
							if err := assign(dest[i], row[i]); err != nil {
								t.Fatalf("col %d: %v", i, err)
							}
						}
						return nil
					}}
				},
			}
			r := NewUserRepository(q)
			got, err := r.GetByLogin(context.Background(), "x")
			if err != nil {
				t.Fatalf("GetByLogin: %v", err)
			}
			if got.Role != tt.wantRole {
				t.Fatalf("role = %q, want %q", got.Role, tt.wantRole)
			}
			if locked := got.IsLocked(now); locked != tt.wantLocked {
				t.Fatalf("locked = %v, want %v (until=%v)", locked, tt.wantLocked, got.LockedUntil)
			}
			if !domain.ValidRole(got.Role) {
				t.Fatalf("role %q must be a known role", got.Role)
			}
		})
	}
}

func TestUserRepository_IncrementFailedAndLockUntil(t *testing.T) {
	until := time.Now().Add(15 * time.Minute)
	var sawArgs []any
	var sawSQL string
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewUserRepository(q)
	if err := r.IncrementFailed(context.Background(), uuid.New(), &until); err != nil {
		t.Fatalf("IncrementFailed: %v", err)
	}
	if got := len(sawArgs); got != 2 {
		t.Fatalf("want (id, lockedUntil) args, got %d", got)
	}
	if sawArgs[1] == nil {
		t.Fatal("lockedUntil must be passed through (COALESCE keeps existing when nil; here set)")
	}
	_ = sawSQL
}

func TestUserRepository_ResetFailed(t *testing.T) {
	called := false
	q := &fakeQuerier{
		exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
			called = true
			return okTag(1), nil
		},
	}
	r := NewUserRepository(q)
	if err := r.ResetFailed(context.Background(), uuid.New(), time.Now()); err != nil {
		t.Fatalf("ResetFailed: %v", err)
	}
	if !called {
		t.Fatal("ResetFailed must exec the zero/clear UPDATE")
	}
}
