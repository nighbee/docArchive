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
