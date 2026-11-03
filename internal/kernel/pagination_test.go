package kernel

import (
	"strings"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	id := "d0000000-0000-0000-0000-000000000001"
	cur := EncodeCursor(at, id)
	if strings.Contains(cur, "|") || strings.Contains(cur, "+") || strings.Contains(cur, "/") || strings.Contains(cur, "=") {
		t.Fatalf("cursor must be opaque base64url, got %q", cur)
	}
	dec, err := DecodeCursor(cur)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !dec.At.Equal(at) || dec.ID != id {
		t.Fatalf("round trip mismatch: %+v", dec)
	}
	// Empty cursor = first page.
	dec, err = DecodeCursor("")
	if err != nil || !dec.At.IsZero() || dec.ID != "" {
		t.Fatalf("empty cursor must decode to zero value, got %+v, %v", dec, err)
	}
}

func TestCursorInvalid(t *testing.T) {
	for _, cur := range []string{"!!!", "bm90LWpzb24=", EncodeCursor(time.Time{}, "")} {
		if _, err := DecodeCursor(cur); err == nil {
			t.Fatalf("want error for %q", cur)
		}
	}
}

func TestParseLimit(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int
		wantErr bool
	}{
		{name: "default", raw: "", want: 50},
		{name: "ok", raw: "20", want: 20},
		{name: "max", raw: "200", want: 200},
		{name: "zero invalid", raw: "0", wantErr: true},
		{name: "over max", raw: "201", wantErr: true},
		{name: "negative", raw: "-5", wantErr: true},
		{name: "not a number", raw: "abc", wantErr: true},
		{name: "trailing garbage", raw: "10x", wantErr: true},
		{name: "fraction", raw: "10.5", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseLimit(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error for %q", tt.raw)
				}
				if CodeOf(err) != CodeBadRequest {
					t.Fatalf("want bad_request code, got %v", CodeOf(err))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestClampLimit(t *testing.T) {
	if ClampLimit(0) != DefaultPageLimit || ClampLimit(500) != MaxPageLimit || ClampLimit(10) != 10 {
		t.Fatal("clamp mismatch")
	}
}

func TestKeysetFragment(t *testing.T) {
	sql, args := KeysetFragment(DecodedCursor{}, 3)
	if sql != "" || args != nil {
		t.Fatal("empty cursor must produce no fragment")
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sql, args = KeysetFragment(DecodedCursor{At: at, ID: "x"}, 3)
	if sql != "AND (created_at, id) < ($3, $4)" || len(args) != 2 {
		t.Fatalf("unexpected fragment: %q %v", sql, args)
	}
}
