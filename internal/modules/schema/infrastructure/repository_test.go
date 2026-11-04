// Package infrastructure exercises schema repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): create exec args, get/list
// scans, activate flip, nullIfEmpty.
package infrastructure

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/schema/domain"
)

// schemaRow builds the 12-column scan shape used by scanSchema:
// id, name, version, description, doc_types, confidence_threshold,
// required_fields, json_schema, field_hints, is_active, created_by, created_at.
func schemaRow(id uuid.UUID, name string, version int, desc string, docTypes []string, conf float64, required []string, js, hints []byte, active bool, createdBy any, createdAt time.Time) []any {
	return []any{id, name, version, desc, docTypes, conf, required, js, hints, active, createdBy, createdAt}
}

func schemaTestRow(id uuid.UUID, version int, active bool) []any {
	js, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{"f": map[string]any{"type": "string"}}})
	hints, _ := json.Marshal(map[string]string{"f": "top"})
	now := time.Now().Truncate(time.Millisecond).UTC()
	creator := uuid.New()
	return schemaRow(id, "appeal", version, "d", []string{"contract"}, 0.9, []string{"f"}, js, hints, active, creator, now)
}

func TestSchemaRepository_Create(t *testing.T) {
	var sawSQL string
	var sawArgs []any
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			sawSQL, sawArgs = sql, args
			return okTag(1), nil
		},
	}
	r := NewSchemaRepository(q)
	s := &domain.Schema{
		ID: uuid.New(), Name: "appeal", Version: 3,
		Description: "desc", DocTypes: []string{"contract"},
		ConfidenceThreshold: 0.9, RequiredFields: []string{"f"},
		JSONSchema: map[string]any{"type": "object"}, FieldHints: map[string]string{"f": "top"},
	}
	if err := r.Create(context.Background(), s); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.Contains(sawSQL, "INSERT INTO extraction_schemas") {
		t.Fatalf("Create SQL must insert into extraction_schemas, got: %s", sawSQL)
	}
	if len(sawArgs) != 10 {
		t.Fatalf("want 10 args, got %d", len(sawArgs))
	}
	if sawArgs[1] != "appeal" {
		t.Fatalf("name arg = %v, want appeal", sawArgs[1])
	}
	if sawArgs[2] != 3 {
		t.Fatalf("version echo = %v, want 3", sawArgs[2])
	}
	if sawArgs[7] == nil {
		t.Fatal("confidence threshold must be passed through")
	}
	// Empty description maps to NULL via nullIfEmpty.
	q2 := &fakeQuerier{
		exec: func(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
			sawArgs = args
			return okTag(1), nil
		},
	}
	r2 := NewSchemaRepository(q2)
	s2 := &domain.Schema{
		ID: uuid.New(), Name: "appeal", Version: 1,
		JSONSchema:          map[string]any{"type": "object"},
		ConfidenceThreshold: 0.85,
	}
	if err := r2.Create(context.Background(), s2); err != nil {
		t.Fatalf("Create empty desc: %v", err)
	}
	if sawArgs[5] != nil {
		t.Fatalf("empty description must be NULL, got %v", sawArgs[5])
	}
}

func TestSchemaRepository_GetByID(t *testing.T) {
	id := uuid.New()
	t.Run("found", func(t *testing.T) {
		row := schemaTestRow(id, 2, true)
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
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
		r := NewSchemaRepository(q)
		got, err := r.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.ID != id || got.Name != "appeal" || got.Version != 2 {
			t.Fatalf("identity mis-mapped: %+v", got)
		}
		if !got.IsActive {
			t.Fatal("is_active must be true")
		}
		if got.JSONSchema["type"] != "object" {
			t.Fatalf("json_schema not decoded: %v", got.JSONSchema)
		}
		if got.FieldHints["f"] != "top" {
			t.Fatalf("field hints not mapped: %v", got.FieldHints)
		}
		if got.CreatedBy == nil {
			t.Fatal("created_by must be mapped")
		}
	})
	t.Run("missing maps to 404", func(t *testing.T) {
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return fakeRow{scan: func(...any) error { return pgx.ErrNoRows }}
			},
		}
		r := NewSchemaRepository(q)
		if _, err := r.Get(context.Background(), uuid.New()); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want 404, got %v", err)
		}
	})
}

func TestSchemaRepository_List(t *testing.T) {
	t.Run("with rows", func(t *testing.T) {
		id1, id2 := uuid.New(), uuid.New()
		rows := [][]any{schemaTestRow(id1, 2, true), schemaTestRow(id2, 1, false)}
		q := &fakeQuerier{
			query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
				return &fakeRows{rows: rows}, nil
			},
		}
		r := NewSchemaRepository(q)
		out, err := r.List(context.Background(), 50)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(out) != 2 {
			t.Fatalf("want 2 schemas, got %d", len(out))
		}
		if out[0].Version != 2 || out[1].Version != 1 {
			t.Fatalf("newest-first order broken: %v %v", out[0].Version, out[1].Version)
		}
	})
	t.Run("empty returns empty slice", func(t *testing.T) {
		q := &fakeQuerier{
			query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
				return &fakeRows{rows: nil}, nil
			},
		}
		r := NewSchemaRepository(q)
		out, err := r.List(context.Background(), 50)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if out == nil || len(out) != 0 {
			t.Fatalf("empty list must be non-nil empty, got %#v", out)
		}
	})
}

func TestSchemaRepository_ListVersions(t *testing.T) {
	// Same name, three versions: List must return all newest-first.
	name := "appeal"
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	rows := [][]any{
		schemaTestRow(ids[0], 3, true),
		schemaTestRow(ids[1], 2, false),
		schemaTestRow(ids[2], 1, false),
	}
	// Fix names to all "appeal" (helper already uses it).
	q := &fakeQuerier{
		query: func(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
			if !strings.Contains(sql, "FROM extraction_schemas") {
				t.Fatalf("List SQL must read extraction_schemas, got: %s", sql)
			}
			_ = name
			return &fakeRows{rows: rows}, nil
		},
	}
	r := NewSchemaRepository(q)
	out, err := r.List(context.Background(), 50)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("want 3 versions, got %d", len(out))
	}
	for i, want := range []int{3, 2, 1} {
		if out[i].Version != want {
			t.Fatalf("row %d version = %d, want %d", i, out[i].Version, want)
		}
	}
	active := 0
	for _, s := range out {
		if s.IsActive {
			active++
		}
	}
	if active != 1 {
		t.Fatalf("exactly one version must be active, got %d", active)
	}
}

func TestSchemaRepository_Activate(t *testing.T) {
	id := uuid.New()
	t.Run("flips is_active", func(t *testing.T) {
		calls := 0
		before := schemaTestRow(id, 2, false)
		after := schemaTestRow(id, 2, true)
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
				calls++
				r := before
				if calls == 2 {
					r = after
				}
				return fakeRow{scan: func(dest ...any) error {
					if len(dest) != len(r) {
						return errScanMismatch
					}
					for i := range dest {
						if err := assign(dest[i], r[i]); err != nil {
							return err
						}
					}
					return nil
				}}
			},
			exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
				if !strings.Contains(sql, "SET is_active") {
					t.Fatalf("Activate SQL must flip is_active, got: %s", sql)
				}
				return okTag(2), nil
			},
		}
		r := NewSchemaRepository(q)
		got, err := r.Activate(context.Background(), id)
		if err != nil {
			t.Fatalf("Activate: %v", err)
		}
		if !got.IsActive {
			t.Fatal("activated schema must have is_active=true")
		}
		if got.Version != 2 {
			t.Fatalf("version echo = %d, want 2", got.Version)
		}
	})
	t.Run("missing maps to 404", func(t *testing.T) {
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return fakeRow{scan: func(...any) error { return pgx.ErrNoRows }}
			},
		}
		r := NewSchemaRepository(q)
		if _, err := r.Activate(context.Background(), uuid.New()); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want 404, got %v", err)
		}
	})
	t.Run("zero rows flipped maps to 404", func(t *testing.T) {
		row := schemaTestRow(id, 2, false)
		q := &fakeQuerier{
			row: func(_ context.Context, _ string, _ ...any) pgx.Row {
				r := row
				return fakeRow{scan: func(dest ...any) error {
					if len(dest) != len(r) {
						return errScanMismatch
					}
					for i := range dest {
						if err := assign(dest[i], r[i]); err != nil {
							return err
						}
					}
					return nil
				}}
			},
			exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return okTag(0), nil
			},
		}
		r := NewSchemaRepository(q)
		if _, err := r.Activate(context.Background(), id); err == nil || kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want 404 on zero rows, got %v", err)
		}
	})
}

func TestNullIfEmptySchema(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Fatalf("empty must be NULL, got %v", got)
	}
	if got := nullIfEmpty("  "); got != nil {
		t.Fatalf("blank must be NULL, got %v", got)
	}
	if got := nullIfEmpty("appeal"); got != "appeal" {
		t.Fatalf("passthrough, got %v", got)
	}
}
