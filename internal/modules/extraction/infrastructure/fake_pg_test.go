// Package infrastructure_test exercises pgx repository SQL mapping with an
// in-memory fake postgres.Querier (no Docker). It catches exactly the bug
// class live Postgres found: NULL scans, version handling, row skipping.
package infrastructure

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/platform/postgres"
)

var _ postgres.Querier = (*fakeQuerier)(nil)

// fakeRow is a scripted pgx.Row.
type fakeRow struct {
	scan func(dest ...any) error
}

func (r fakeRow) Scan(dest ...any) error { return r.scan(dest...) }

// fakeRows is a scripted pgx.Rows: embeds the interface for the 20+ methods
// we don't touch, overrides iteration + Scan + Err + Close.
type fakeRows struct {
	pgx.Rows
	rows [][]any
	i    int
	err  error
}

func (r *fakeRows) Next() bool {
	r.i++
	return r.i <= len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.i-1]
	if len(dest) != len(row) {
		// Simulate pgx strictness lightly: too few dests is a caller bug.
		for i := range dest {
			if i >= len(row) {
				return errScanMismatch
			}
			if err := assign(dest[i], row[i]); err != nil {
				return err
			}
		}
		return nil
	}
	for i := range dest {
		if err := assign(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *fakeRows) Err() error { return r.err }

func (r *fakeRows) Close() {}

type scanError struct{ msg string }

func (e *scanError) Error() string { return e.msg }

var errScanMismatch = &scanError{"scan arity mismatch"}

// assign mimics pgx NULL + type coercion rules relevant to our scans:
// nil source into **string → nil pointer (NULL), into *string → error
// (cannot scan NULL), matching concrete types assign directly.
// A typed-nil *string source counts as NULL (what pgx delivers for NULL).
func assign(dest, src any) error {
	switch d := dest.(type) {
	case **string:
		if src == nil {
			*d = nil
			return nil
		}
		if sp, ok := src.(*string); ok {
			*d = sp
			return nil
		}
		s, ok := src.(string)
		if !ok {
			return &scanError{"cannot scan non-string into **string"}
		}
		*d = &s
		return nil
	case *string:
		if src == nil {
			return &scanError{"cannot scan NULL into *string"}
		}
		s, ok := src.(string)
		if !ok {
			return &scanError{"cannot scan non-string into *string"}
		}
		*d = s
		return nil
	default:
		return setAny(dest, src)
	}
}

func setAny(dest, src any) error {
	// assign() handles **string directly; everything else flows through the
	// generic reflective rules below.
	if _, ok := dest.(**string); ok {
		if src == nil {
			return nil // **string accepts NULL (nullable columns)
		}
		if err := setAnyReflect(dest, src); err != nil {
			return err
		}
		return nil
	}
	return setAnyReflect(dest, src)
}

func setAnyReflect(dest, src any) error {
	dv := reflect.ValueOf(dest)
	if dv.Kind() != reflect.Ptr || dv.IsNil() {
		return &scanError{"dest must be non-nil pointer"}
	}
	de := dv.Elem()
	if src == nil {
		// NULL scans into pointer/slice/map kinds (pgx semantics); concrete
		// scalars reject NULL.
		switch de.Kind() {
		case reflect.Ptr, reflect.Slice, reflect.Map:
			de.Set(reflect.Zero(de.Type()))
			return nil
		default:
			return &scanError{"cannot scan NULL into non-pointer dest"}
		}
	}
	sv := reflect.ValueOf(src)
	if sv.Type().AssignableTo(de.Type()) {
		de.Set(sv)
		return nil
	}
	// Double-pointer dest (**int page_count): allocate and convert.
	if de.Kind() == reflect.Ptr && de.Type().Elem().Kind() != reflect.Ptr {
		elem := reflect.New(de.Type().Elem())
		if sv.Type().AssignableTo(elem.Elem().Type()) {
			elem.Elem().Set(sv)
			de.Set(elem)
			return nil
		}
		if sv.Type().ConvertibleTo(elem.Elem().Type()) {
			switch elem.Elem().Kind() {
			case reflect.String, reflect.Int, reflect.Int64:
				elem.Elem().Set(sv.Convert(elem.Elem().Type()))
				de.Set(elem)
				return nil
			}
		}
	}
	// Named string kinds (DocType, DocumentStatus) and int<->int64 widths.
	if sv.Type().ConvertibleTo(de.Type()) {
		switch de.Kind() {
		case reflect.String, reflect.Int, reflect.Int64:
			de.Set(sv.Convert(de.Type()))
			return nil
		}
	}
	// *uuid.UUID dest with uuid value.
	if d, ok := dest.(*uuid.UUID); ok {
		v, ok := src.(uuid.UUID)
		if !ok {
			return &scanError{"uuid type mismatch"}
		}
		*d = v
		return nil
	}
	return &scanError{"unsupported scan destination"}
}

// fakeQuerier scripts Query/QueryRow/Exec.
type fakeQuerier struct {
	query func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	row   func(ctx context.Context, sql string, args ...any) pgx.Row
	exec  func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func (f *fakeQuerier) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return f.query(ctx, sql, args...)
}

func (f *fakeQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return f.row(ctx, sql, args...)
}

func (f *fakeQuerier) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return f.exec(ctx, sql, args...)
}

func okTag(n int64) pgconn.CommandTag {
	if n == 0 {
		return pgconn.NewCommandTag("SELECT 0")
	}
	return pgconn.NewCommandTag("UPDATE 1")
}

var errFakeDB = &scanError{"fake db error"}

func TestFakeAssignNullSemantics(t *testing.T) {
	// **string accepts NULL (nullable columns); *string rejects it.
	// This is the exact rule that bit linkedDocuments/case_number/exports.
	var p *string
	if err := assign(&p, nil); err != nil {
		t.Fatalf("**string must accept NULL: %v", err)
	}
	var s string
	if err := assign(&s, nil); err == nil {
		t.Fatal("*string must reject NULL")
	}
	_ = kernel.ErrNotFound
	_ = context.Background
}
