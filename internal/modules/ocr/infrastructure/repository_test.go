// Package infrastructure exercises OCR repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): original lookups, version
// guards, page upserts, OCR text concatenation.
package infrastructure

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ocr/application"
	"docarchive/internal/modules/ocr/domain"
)

func TestDocumentRepository_GetOriginal(t *testing.T) {
	tests := []struct {
		name    string
		scan    func(dest ...any) error
		wantKey string
		wantErr bool
	}{
		{
			name: "happy path",
			scan: func(dest ...any) error {
				if err := assign(dest[0], "raw/k1"); err != nil {
					return err
				}
				if err := assign(dest[1], "application/pdf"); err != nil {
					return err
				}
				return assign(dest[2], "scan.pdf")
			},
			wantKey: "raw/k1",
		},
		{
			name:    "missing maps to 404",
			scan:    func(_ ...any) error { return pgx.ErrNoRows },
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				row: func(_ context.Context, _ string, _ ...any) pgx.Row {
					return fakeRow{scan: tt.scan}
				},
			}
			r := NewDocumentRepository(q)
			key, ctype, name, err := r.GetOriginal(context.Background(), uuid.New())
			if tt.wantErr {
				if err == nil || !errors.Is(err, kernel.ErrNotFound) {
					t.Fatalf("want kernel.ErrNotFound, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetOriginal: %v", err)
			}
			if key != tt.wantKey || ctype != "application/pdf" || name != "scan.pdf" {
				t.Fatalf("wrong original: %q %q %q", key, ctype, name)
			}
		})
	}
}

func TestDocumentRepository_SetStatusGuard(t *testing.T) {
	q := &fakeQuerier{
		exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
			return okTag(0), nil
		},
	}
	r := NewDocumentRepository(q)
	err := r.SetStatus(context.Background(), q, uuid.New(), "uploaded", "preprocessed")
	if err == nil || !errors.Is(err, kernel.ErrInvalidState) {
		t.Fatalf("zero rows must map to invalid_state, got %v", err)
	}
}

func TestPageRepository_UpsertPages(t *testing.T) {
	var stmts int
	var sawConflict bool
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			stmts++
			if strings.Contains(sql, "ON CONFLICT (document_id, page_no)") {
				sawConflict = true
			}
			return okTag(1), nil
		},
	}
	r := NewPageRepository(q)
	pages := []application.PageRow{
		{PageNo: 1, ImageKey: "pages/d/1.png", OCRText: "hello", Confidence: 0.9, Lang: "rus",
			OCRLines: []domain.Line{{Text: "hello", BBox: [4]int{0, 0, 10, 10}, Confidence: 0.9}}},
		{PageNo: 2, ImageKey: "pages/d/2.png"},
	}
	if err := r.UpsertPages(context.Background(), q, uuid.New(), pages); err != nil {
		t.Fatalf("UpsertPages: %v", err)
	}
	if stmts != 2 {
		t.Fatalf("want 1 exec per page (2), got %d", stmts)
	}
	if !sawConflict {
		t.Fatal("upsert must carry ON CONFLICT (document_id, page_no)")
	}
}

func TestPageRepository_OCRText(t *testing.T) {
	tests := []struct {
		name string
		rows [][]any
		want string
	}{
		{name: "concat with newline", rows: [][]any{{"one"}, {"two"}}, want: "one\ntwo"},
		{name: "empty set", rows: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
					return &fakeRows{rows: tt.rows}, nil
				},
			}
			r := NewPageRepository(q)
			got, err := r.OCRText(context.Background(), uuid.New(), 0)
			if err != nil {
				t.Fatalf("OCRText: %v", err)
			}
			if got != tt.want {
				t.Fatalf("OCRText = %q, want %q", got, tt.want)
			}
		})
	}
}
