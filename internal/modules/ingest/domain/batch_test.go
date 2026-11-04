package domain

import (
	"errors"
	"strings"
	"testing"

	"docarchive/internal/kernel"
)

func TestNewBatch(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		grouping Grouping
		wantErr  bool
	}{
		{"defaults grouping", "Архив 2021", "", false},
		{"by folder", "Архив", GroupByFolder, false},
		{"empty name", "   ", "", true},
		{"name too long", strings.Repeat("я", 201), "", true},
		{"unknown grouping", "Архив", "by_magic", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := NewBatch(tt.input, tt.grouping, nil, nil, nil)
			if tt.wantErr {
				if !errors.Is(err, kernel.ErrValidation) {
					t.Fatalf("want validation error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if b.Status != BatchOpen || b.Grouping == "" || b.Tags == nil {
				t.Fatalf("unexpected batch: %+v", b)
			}
		})
	}
}

func TestBatchCloseEdges(t *testing.T) {
	b, err := NewBatch("Архив", GroupOneFileOneDoc, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !b.CanAcceptUploads() {
		t.Fatal("open batch must accept uploads")
	}
	if err := b.Close(); err != nil {
		t.Fatalf("close open batch: %v", err)
	}
	if b.CanAcceptUploads() {
		t.Fatal("closed batch must reject uploads")
	}
	if err := b.Close(); err == nil {
		t.Fatal("double close must fail")
	}
	closed := &Batch{Status: BatchCompleted}
	if err := closed.Close(); err == nil {
		t.Fatal("close on completed must fail")
	}
}

func TestBatchNameBoundariesTDD(t *testing.T) {
	// Exactly 200 runes (multi-byte) passes; 201 fails.
	ok, err := NewBatch(strings.Repeat("я", 200), "", nil, nil, nil)
	if err != nil || ok.Name != strings.Repeat("я", 200) {
		t.Fatalf("200-rune name must pass: %v", err)
	}
	// Leading/trailing whitespace is trimmed, not rejected.
	ws, err := NewBatch("  Архив  ", "", nil, nil, nil)
	if err != nil || ws.Name != "Архив" {
		t.Fatalf("whitespace must trim: %+v %v", ws, err)
	}
}
