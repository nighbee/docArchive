// Package infrastructure exercises audit repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): append exec args,
// list scans, keyset cursor round-trip, nullIfEmpty.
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
	"docarchive/internal/modules/audit/domain"
)

func TestAuditRepository_AppendExecArgs(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewAuditRepository(q)
	actor := uuid.New()
	e := domain.Entry{
		ActorID:  &actor,
		Action:   "doc.update",
		Entity:   "document",
		EntityID: "doc-1",
		Diff:     map[string]any{"title": map[string]any{"old": "a", "new": "b"}},
		IP:       "req-123",
	}
	if err := r.Append(context.Background(), q, e); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if !strings.Contains(sawSQL, "INSERT INTO audit_log") {
		t.Fatalf("Append SQL must insert into audit_log, got: %s", sawSQL)
	}
	if len(sawArgs) != 6 {
		t.Fatalf("want 6 args (actor, action, entity, entity_id, diff, request), got %d", len(sawArgs))
	}
	if sawArgs[1] != "doc.update" {
		t.Fatalf("action arg = %v, want doc.update", sawArgs[1])
	}
	if sawArgs[2] != "document" {
		t.Fatalf("entity arg = %v, want document", sawArgs[2])
	}
	if sawArgs[3] != "doc-1" {
		t.Fatalf("entity_id arg = %v, want doc-1", sawArgs[3])
	}
	// Empty entity_id / IP map to NULL so COALESCE reads stay ''.
	q2 := &fakeQuerier{
		exec: func(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
			sawArgs = args
			return okTag(1), nil
		},
	}
	r2 := NewAuditRepository(q2)
	if err := r2.Append(context.Background(), q2, domain.Entry{Action: "x", Entity: "y"}); err != nil {
		t.Fatalf("Append empty: %v", err)
	}
	if sawArgs[3] != nil {
		t.Fatalf("empty entity_id must be NULL, got %v", sawArgs[3])
	}
	if sawArgs[5] != nil {
		t.Fatalf("empty request_id must be NULL, got %v", sawArgs[5])
	}
}

func TestAuditRepository_ListEmpty(t *testing.T) {
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: nil}, nil
		},
	}
	r := NewAuditRepository(q)
	out, next, err := r.List(context.Background(), domain.Filter{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("want empty, got %d", len(out))
	}
	if next != "" {
		t.Fatalf("empty list must have no cursor, got %q", next)
	}
}

func auditRow(id int64, at time.Time, actor *uuid.UUID, login, action, entity, entityID string, diff []byte, ip string) []any {
	var a any
	if actor != nil {
		a = *actor
	}
	return []any{id, at, a, login, action, entity, entityID, diff, ip}
}

func TestAuditRepository_ListWithRows(t *testing.T) {
	actor := uuid.New()
	at1 := time.Now().Truncate(time.Millisecond).UTC()
	at2 := at1.Add(-time.Minute)
	rows := [][]any{
		auditRow(3, at1, &actor, "op1", "doc.update", "document", "doc-1", []byte(`{"title":{"old":"a"}}`), "req-1"),
		auditRow(2, at2, nil, "", "doc.create", "document", "doc-2", []byte(`{}`), ""),
	}
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: rows}, nil
		},
	}
	r := NewAuditRepository(q)
	out, next, err := r.List(context.Background(), domain.Filter{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("want 2 entries, got %d", len(out))
	}
	if out[0].ID != 3 || out[0].Action != "doc.update" || out[0].Entity != "document" {
		t.Fatalf("row 0 mis-mapped: %+v", out[0])
	}
	if out[0].ActorID == nil || *out[0].ActorID != actor {
		t.Fatalf("actor not mapped: %+v", out[0].ActorID)
	}
	if out[0].ActorLogin != "op1" || out[0].IP != "req-1" {
		t.Fatalf("login/ip mis-mapped: %+v", out[0])
	}
	if out[0].Diff["title"] == nil {
		t.Fatalf("diff JSON not decoded: %v", out[0].Diff)
	}
	if out[1].ActorID != nil {
		t.Fatalf("NULL actor must stay nil, got %v", out[1].ActorID)
	}
	if next != "" {
		t.Fatalf("under-limit list must have no cursor, got %q", next)
	}
}

func TestAuditRepository_ListCursorRoundTrip(t *testing.T) {
	at1 := time.Now().Truncate(time.Millisecond).UTC()
	at2 := at1.Add(-time.Minute)
	rows := [][]any{
		auditRow(9, at1, nil, "op1", "a1", "document", "d1", []byte(`{}`), "r1"),
		auditRow(7, at2, nil, "op1", "a2", "document", "d2", []byte(`{}`), "r2"),
	}
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: rows}, nil
		},
	}
	r := NewAuditRepository(q)
	out, next, err := r.List(context.Background(), domain.Filter{Limit: 1})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("limit 1 with 2 rows must trim to 1, got %d", len(out))
	}
	if next == "" {
		t.Fatal("over-limit list must return a cursor")
	}
	// The cursor must round-trip through DecodeCursor.
	dec, err := DecodeCursor(next)
	if err != nil {
		t.Fatalf("DecodeCursor(next): %v", err)
	}
	if dec.ID != out[0].ID {
		t.Fatalf("cursor id = %d, want %d", dec.ID, out[0].ID)
	}
	if !dec.At.Equal(out[0].At) {
		t.Fatalf("cursor at = %v, want %v", dec.At, out[0].At)
	}
	// encodeCursor directly round-trips too.
	rt, err := DecodeCursor(encodeCursor(at1, 42))
	if err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	if rt.ID != 42 || !rt.At.Equal(at1) {
		t.Fatalf("round-trip mismatch: %+v", rt)
	}
}

func TestAuditRepository_DecodeCursorErrors(t *testing.T) {
	tests := []struct {
		name    string
		cursor  string
		wantErr bool
	}{
		{name: "empty ok", cursor: "", wantErr: false},
		{name: "garbage", cursor: "!!!", wantErr: true},
		{name: "bad json", cursor: "e30", wantErr: true}, // "{}" decodes but id==0
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeCursor(tt.cursor)
			if tt.wantErr && err == nil {
				t.Fatal("want error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr && err != nil && kernel.CodeOf(err) != kernel.CodeBadRequest {
				t.Fatalf("cursor errors must be bad_request, got %v", err)
			}
		})
	}
}

func TestNullIfEmptyAudit(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Fatalf("empty must be NULL, got %v", got)
	}
	if got := nullIfEmpty("doc-1"); got != "doc-1" {
		t.Fatalf("non-empty passthrough, got %v", got)
	}
}
