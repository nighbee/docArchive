// Package infrastructure exercises webhook repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): create args, list scans,
// delete not-found mapping, delivery status NULL handling.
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
	"docarchive/internal/modules/webhooks/domain"
)

func TestWebhookRepository_Create(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewWebhookRepository(q)
	id := uuid.New()
	creator := uuid.New()
	w := &domain.Webhook{ID: id, URL: "https://example.test/hook", Events: []string{"document.ready"}, CreatedBy: creator}
	if err := r.Create(context.Background(), w, "supersecret-12345678"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.Contains(sawSQL, "INSERT INTO webhooks") {
		t.Fatalf("Create SQL must insert into webhooks, got: %s", sawSQL)
	}
	if len(sawArgs) != 5 {
		t.Fatalf("want 5 args (id, url, events, secret, created_by), got %d", len(sawArgs))
	}
	if sawArgs[0] != id {
		t.Fatalf("id arg not passed through: %v", sawArgs[0])
	}
	if sawArgs[3] != "supersecret-12345678" {
		t.Fatalf("secret arg not passed through: %v", sawArgs[3])
	}
	// Nil creator maps to NULL via nullUUID.
	q2 := &fakeQuerier{
		exec: func(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
			sawArgs = args
			return okTag(1), nil
		},
	}
	r2 := NewWebhookRepository(q2)
	w2 := &domain.Webhook{ID: uuid.New(), URL: "https://example.test/h", Events: []string{"document.ready"}}
	if err := r2.Create(context.Background(), w2, "s"); err != nil {
		t.Fatalf("Create nil creator: %v", err)
	}
	if sawArgs[4] != nil {
		t.Fatalf("nil creator must be NULL, got %v", sawArgs[4])
	}
}

func webhookListRow(id uuid.UUID, url string, events []string, createdBy any, createdAt time.Time, status *int) []any {
	return []any{id, url, events, createdBy, createdAt, status}
}

func TestWebhookRepository_List(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond).UTC()
	creator := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	t.Run("with rows", func(t *testing.T) {
		status := 200
		rows := [][]any{
			webhookListRow(id1, "https://a.test/h", []string{"document.ready"}, creator, now, &status),
			webhookListRow(id2, "https://b.test/h", []string{"document.ready"}, nil, now, nil),
		}
		q := &fakeQuerier{
			query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
				return &fakeRows{rows: rows}, nil
			},
		}
		r := NewWebhookRepository(q)
		out, err := r.List(context.Background())
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(out) != 2 {
			t.Fatalf("want 2 webhooks, got %d", len(out))
		}
		if out[0].ID != id1 || out[0].URL != "https://a.test/h" {
			t.Fatalf("row 0 mis-mapped: %+v", out[0])
		}
		if out[0].CreatedBy != creator {
			t.Fatalf("created_by not mapped: %v", out[0].CreatedBy)
		}
		if out[0].LastDeliveryStatus == nil || *out[0].LastDeliveryStatus != 200 {
			t.Fatalf("delivery status not mapped: %v", out[0].LastDeliveryStatus)
		}
		if out[1].CreatedBy != (uuid.UUID{}) {
			t.Fatalf("NULL created_by must stay zero UUID, got %v", out[1].CreatedBy)
		}
		if out[1].LastDeliveryStatus != nil {
			t.Fatalf("NULL status must stay nil, got %v", *out[1].LastDeliveryStatus)
		}
		if out[1].Events == nil {
			t.Fatal("nil events must normalize to empty slice")
		}
	})
	t.Run("empty returns empty slice", func(t *testing.T) {
		q := &fakeQuerier{
			query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
				return &fakeRows{rows: nil}, nil
			},
		}
		r := NewWebhookRepository(q)
		out, err := r.List(context.Background())
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if out == nil || len(out) != 0 {
			t.Fatalf("empty list must be non-nil empty, got %#v", out)
		}
	})
}

func TestWebhookRepository_Delete(t *testing.T) {
	tests := []struct {
		name    string
		rows    int64
		wantErr bool
	}{
		{name: "deleted", rows: 1, wantErr: false},
		{name: "missing maps to 404", rows: 0, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
					if !strings.Contains(sql, "DELETE FROM webhooks") {
						t.Fatalf("Delete SQL must target webhooks, got: %s", sql)
					}
					return okTag(tt.rows), nil
				},
			}
			r := NewWebhookRepository(q)
			err := r.Delete(context.Background(), uuid.New())
			if tt.wantErr {
				if err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
					t.Fatalf("want 404, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Delete: %v", err)
			}
		})
	}
}

func TestWebhookRepository_Matching(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond).UTC()
	id := uuid.New()
	creator := uuid.New()
	status := 500
	// Matching scan shape: id, url, events, secret, created_by, created_at, last_delivery_status.
	rows := [][]any{
		{id, "https://a.test/h", []string{"document.ready"}, "s3cr3t", creator, now, &status},
	}
	var sawArgs []any
	q := &fakeQuerier{
		query: func(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
			sawArgs = args
			if !strings.Contains(sql, "$1 = ANY (events)") {
				t.Fatalf("Matching SQL must filter on events array, got: %s", sql)
			}
			return &fakeRows{rows: rows}, nil
		},
	}
	r := NewWebhookRepository(q)
	out, err := r.Matching(context.Background(), "document.ready")
	if err != nil {
		t.Fatalf("Matching: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("want 1 target, got %d", len(out))
	}
	if out[0].Webhook.ID != id {
		t.Fatalf("id mis-mapped: %v", out[0].Webhook.ID)
	}
	if out[0].Secret != "s3cr3t" {
		t.Fatalf("secret not returned via Matching (needed for signing): %q", out[0].Secret)
	}
	if len(sawArgs) != 1 || sawArgs[0] != "document.ready" {
		t.Fatalf("event type arg not passed: %v", sawArgs)
	}
	// Secret must NOT leak through List: list rows carry no secret column.
	if out[0].Webhook.URL != "https://a.test/h" {
		t.Fatalf("url mis-mapped: %q", out[0].Webhook.URL)
	}
}

func TestWebhookRepository_RecordDelivery(t *testing.T) {
	tests := []struct {
		name    string
		status  *int
		rows    int64
		wantErr bool
	}{
		{name: "with status", status: intPtr(200), rows: 1},
		{name: "no response (nil)", status: nil, rows: 1},
		{name: "missing maps to 404", status: intPtr(500), rows: 0, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sawArgs []any
			q := &fakeQuerier{
				exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
					sawArgs = args
					if !strings.Contains(sql, "last_delivery_status") {
						t.Fatalf("RecordDelivery SQL must set last_delivery_status, got: %s", sql)
					}
					return okTag(tt.rows), nil
				},
			}
			r := NewWebhookRepository(q)
			id := uuid.New()
			err := r.RecordDelivery(context.Background(), id, tt.status)
			if tt.wantErr {
				if err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
					t.Fatalf("want 404, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("RecordDelivery: %v", err)
			}
			if len(sawArgs) != 2 {
				t.Fatalf("want (id, status) args, got %d", len(sawArgs))
			}
			if tt.status == nil {
				if sawArgs[1] != nil {
					t.Fatalf("nil status must be NULL, got %v", sawArgs[1])
				}
			} else if sawArgs[1] != *tt.status {
				t.Fatalf("status arg = %v, want %d", sawArgs[1], *tt.status)
			}
		})
	}
}

func TestNullUUIDWebhook(t *testing.T) {
	if got := nullUUID(uuid.Nil); got != nil {
		t.Fatalf("nil UUID must be NULL, got %v", got)
	}
	id := uuid.New()
	if got := nullUUID(id); got != id {
		t.Fatalf("non-nil passthrough, got %v", got)
	}
}

func intPtr(v int) *int { return &v }
