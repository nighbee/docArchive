// Package infrastructure exercises API-key repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): create args, prefix lookup,
// revoke not-found mapping. Reuses fake_pg_test.go helpers in this package.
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

func TestAPIKeyRepository_Create(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewAPIKeyRepository(q)
	k := &domain.APIKey{
		ID:     uuid.New(),
		UserID: uuid.New(),
		Name:   "ci",
		Prefix: "dsk_live_abc123",
		Scopes: []string{domain.ScopeDocumentsRead},
	}
	k.KeyHash = domain.HashRefreshToken("raw-key")
	if err := r.Create(context.Background(), k); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.Contains(sawSQL, "INSERT INTO api_keys") {
		t.Fatalf("Create SQL must insert into api_keys, got: %s", sawSQL)
	}
	if len(sawArgs) != 6 {
		t.Fatalf("want 6 args (id, user, name, prefix, hash, scopes), got %d", len(sawArgs))
	}
	if sawArgs[3] != "dsk_live_abc123" {
		t.Fatalf("prefix not passed through: %v", sawArgs[3])
	}
}

func apiKeyRow(id, userID uuid.UUID, name, prefix string, raw []byte, scopes []string, lastUsed, revoked *time.Time, created time.Time) []any {
	var lu any
	var rv any
	if lastUsed != nil {
		lu = *lastUsed
	}
	if revoked != nil {
		rv = *revoked
	}
	return []any{id, userID, name, prefix, raw, scopes, lu, rv, created}
}

func TestAPIKeyRepository_GetByPrefix(t *testing.T) {
	id, userID := uuid.New(), uuid.New()
	hash := domain.HashRefreshToken("raw-key")
	raw := append([]byte(nil), hash[:]...)
	created := time.Now().Truncate(time.Millisecond).UTC()
	t.Run("found maps hash + NULLs", func(t *testing.T) {
		rows := [][]any{
			apiKeyRow(id, userID, "ci", "dsk_live_abc", raw, []string{domain.ScopeDocumentsRead}, nil, nil, created),
		}
		q := &fakeQuerier{
			query: func(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
				if !strings.Contains(sql, "FROM api_keys WHERE prefix") {
					t.Fatalf("GetByPrefix SQL must filter on prefix, got: %s", sql)
				}
				if len(args) != 1 || args[0] != "dsk_live_abc" {
					t.Fatalf("prefix arg not passed: %v", args)
				}
				return &fakeRows{rows: rows}, nil
			},
		}
		r := NewAPIKeyRepository(q)
		out, err := r.GetByPrefix(context.Background(), "dsk_live_abc")
		if err != nil {
			t.Fatalf("GetByPrefix: %v", err)
		}
		if len(out) != 1 {
			t.Fatalf("want 1 key, got %d", len(out))
		}
		if out[0].ID != id || out[0].Name != "ci" || out[0].Prefix != "dsk_live_abc" {
			t.Fatalf("identity mis-mapped: %+v", out[0])
		}
		if out[0].KeyHash != hash {
			t.Fatal("key hash bytes not copied back")
		}
		if out[0].LastUsed != nil || out[0].RevokedAt != nil {
			t.Fatalf("NULL last_used/revoked must stay nil: %+v", out[0])
		}
		if !out[0].CreatedAt.Equal(created) {
			t.Fatalf("created_at mis-mapped: %v", out[0].CreatedAt)
		}
	})
	t.Run("empty maps to 404", func(t *testing.T) {
		q := &fakeQuerier{
			query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
				return &fakeRows{rows: nil}, nil
			},
		}
		r := NewAPIKeyRepository(q)
		if _, err := r.GetByPrefix(context.Background(), "dsk_live_nope"); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want 404, got %v", err)
		}
	})
}

func TestAPIKeyRepository_Revoke(t *testing.T) {
	tests := []struct {
		name    string
		rows    int64
		wantErr bool
	}{
		{name: "revoked", rows: 1, wantErr: false},
		{name: "missing or already revoked maps to 404", rows: 0, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sawSQL string
			q := &fakeQuerier{
				exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
					sawSQL = sql
					return okTag(tt.rows), nil
				},
			}
			r := NewAPIKeyRepository(q)
			err := r.Revoke(context.Background(), uuid.New(), time.Now())
			if tt.wantErr {
				if err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
					t.Fatalf("want 404, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Revoke: %v", err)
			}
			if !strings.Contains(sawSQL, "revoked_at") || !strings.Contains(sawSQL, "AND revoked_at IS NULL") {
				t.Fatalf("Revoke SQL must be idempotent (AND revoked_at IS NULL), got: %s", sawSQL)
			}
		})
	}
}

func TestAPIKeyRepository_TouchLastUsed(t *testing.T) {
	called := false
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			called = true
			if !strings.Contains(sql, "last_used_at") {
				t.Fatalf("TouchLastUsed SQL must set last_used_at, got: %s", sql)
			}
			return okTag(1), nil
		},
	}
	r := NewAPIKeyRepository(q)
	if err := r.TouchLastUsed(context.Background(), uuid.New(), time.Now()); err != nil {
		t.Fatalf("TouchLastUsed: %v", err)
	}
	if !called {
		t.Fatal("TouchLastUsed must exec the UPDATE")
	}
}
