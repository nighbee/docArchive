// Package infrastructure exercises session repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): family create, hash lookup,
// rotation exec, family revoke. Reuses fake_pg_test.go helpers in this package.
package infrastructure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
)

func TestSessionRepository_CreateFamily(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewSessionRepository(q)
	userID := uuid.New()
	tok := domain.RefreshToken{
		ID:        uuid.New(),
		FamilyID:  uuid.New(),
		ExpiresAt: time.Now().Add(time.Hour).Truncate(time.Millisecond).UTC(),
	}
	tok.TokenHash = domain.HashRefreshToken("raw-token-1")
	if err := r.CreateFamily(context.Background(), userID, tok); err != nil {
		t.Fatalf("CreateFamily: %v", err)
	}
	if !strings.Contains(sawSQL, "INSERT INTO refresh_tokens") {
		t.Fatalf("CreateFamily SQL must insert into refresh_tokens, got: %s", sawSQL)
	}
	if len(sawArgs) != 5 {
		t.Fatalf("want 5 args (id, user, family, hash, expires), got %d", len(sawArgs))
	}
	if sawArgs[1] != userID {
		t.Fatalf("user_id not passed through: %v", sawArgs[1])
	}
}

func sessionRow(id, userID, familyID uuid.UUID, hash []byte, expires time.Time, used, revoked *time.Time, created time.Time) []any {
	var u any
	var rv any
	if used != nil {
		u = *used
	}
	if revoked != nil {
		rv = *revoked
	}
	return []any{id, userID, familyID, hash, expires, u, rv, created}
}

func TestSessionRepository_GetByHash(t *testing.T) {
	id, userID, familyID := uuid.New(), uuid.New(), uuid.New()
	hash := domain.HashRefreshToken("raw-token-1")
	raw := append([]byte(nil), hash[:]...)
	expires := time.Now().Add(time.Hour).Truncate(time.Millisecond).UTC()
	created := time.Now().Truncate(time.Millisecond).UTC()
	t.Run("found", func(t *testing.T) {
		row := sessionRow(id, userID, familyID, raw, expires, nil, nil, created)
		q := &fakeQuerier{
			row: func(_ context.Context, sql string, args ...any) pgx.Row {
				if !strings.Contains(sql, "FROM refresh_tokens WHERE token_hash") {
					t.Fatalf("GetByHash SQL must filter on token_hash, got: %s", sql)
				}
				if len(args) != 1 {
					t.Fatalf("want 1 hash arg, got %d", len(args))
				}
				r := row
				return fakeRow{scan: func(dest ...any) error {
					if len(dest) != len(r) {
						return errScanMismatch
					}
					for i := range dest {
						if err := assign(dest[i], r[i]); err != nil {
							t.Fatalf("col %d: %v", i, err)
						}
					}
					return nil
				}}
			},
		}
		r := NewSessionRepository(q)
		got, err := r.GetByHash(context.Background(), hash)
		if err != nil {
			t.Fatalf("GetByHash: %v", err)
		}
		if got.ID != id || got.UserID != userID || got.FamilyID != familyID {
			t.Fatalf("identity mis-mapped: %+v", got)
		}
		if got.TokenHash != hash {
			t.Fatal("token hash bytes not copied back")
		}
		if !got.ExpiresAt.Equal(expires) {
			t.Fatalf("expires mis-mapped: %v", got.ExpiresAt)
		}
		if got.UsedAt != nil || got.RevokedAt != nil {
			t.Fatalf("NULL used/revoked must stay nil: %+v", got)
		}
	})
	t.Run("missing maps to 404", func(t *testing.T) {
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return fakeRow{scan: func(...any) error { return pgx.ErrNoRows }}
			},
		}
		r := NewSessionRepository(q)
		if _, err := r.GetByHash(context.Background(), hash); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want 404, got %v", err)
		}
	})
}

func TestSessionRepository_Rotate(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewSessionRepository(q)
	oldID := uuid.New()
	next := domain.RefreshToken{
		ID:        uuid.New(),
		UserID:    uuid.New(),
		FamilyID:  uuid.New(),
		ExpiresAt: time.Now().Add(time.Hour).UTC(),
	}
	next.TokenHash = domain.HashRefreshToken("raw-next")
	at := time.Now().UTC()
	if err := r.Rotate(context.Background(), oldID, next, at); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if !strings.Contains(sawSQL, "UPDATE refresh_tokens SET used_at") {
		t.Fatalf("Rotate SQL must mark old used, got: %s", sawSQL)
	}
	if !strings.Contains(sawSQL, "INSERT INTO refresh_tokens") {
		t.Fatalf("Rotate SQL must insert next token, got: %s", sawSQL)
	}
	if len(sawArgs) != 7 {
		t.Fatalf("want 7 args (old, at, next id/user/family/hash/expires), got %d", len(sawArgs))
	}
	if sawArgs[0] != oldID {
		t.Fatalf("old id not passed: %v", sawArgs[0])
	}
}

func TestSessionRepository_RevokeFamily(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(2), nil
		},
	}
	r := NewSessionRepository(q)
	family := uuid.New()
	at := time.Now().UTC()
	if err := r.RevokeFamily(context.Background(), family, at); err != nil {
		t.Fatalf("RevokeFamily: %v", err)
	}
	if !strings.Contains(sawSQL, "revoked_at") || !strings.Contains(sawSQL, "family_id") {
		t.Fatalf("RevokeFamily SQL must set revoked_at by family_id, got: %s", sawSQL)
	}
	if len(sawArgs) != 2 {
		t.Fatalf("want (family, at) args, got %d", len(sawArgs))
	}
	if sawArgs[0] != family {
		t.Fatalf("family id not passed: %v", sawArgs[0])
	}
}

func TestSessionRepository_MarkUsedAndRevokeToken(t *testing.T) {
	var stmts []string
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			stmts = append(stmts, sql)
			return okTag(1), nil
		},
	}
	r := NewSessionRepository(q)
	if err := r.MarkUsed(context.Background(), uuid.New(), time.Now()); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	hash := domain.HashRefreshToken("x")
	if err := r.RevokeToken(context.Background(), hash); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if len(stmts) != 2 {
		t.Fatalf("want 2 execs, got %d", len(stmts))
	}
	if !strings.Contains(stmts[0], "used_at") {
		t.Fatalf("MarkUsed must set used_at, got: %s", stmts[0])
	}
	if !strings.Contains(stmts[1], "revoked_at") {
		t.Fatalf("RevokeToken must set revoked_at, got: %s", stmts[1])
	}
}
