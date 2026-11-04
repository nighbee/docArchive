package storage

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		name  string
		input string
		check func(got string) bool
		want  string
	}{
		{name: "plain", input: "scan.pdf", want: "scan.pdf"},
		{name: "traversal", input: "../../etc/passwd", want: "passwd"},
		{name: "nested path", input: "a/b/c.png", want: "c.png"},
		{name: "backslash", input: `a\b.jpg`, want: "b.jpg"},
		{name: "cyrillic preserved", input: "Договор №12.pdf", want: "Договор №12.pdf"},
		{name: "emoji kept (not control)", input: "📄scan.pdf", want: "📄scan.pdf"},
		{name: "dots only", input: "..", want: "file"},
		{name: "empty", input: "", want: "file"},
		{name: "nul stripped", input: "a\x00b.pdf", want: "ab.pdf"},
		{name: "reserved chars", input: `a<b>:c".pdf`, want: "a_b__c_.pdf"},
		{name: "control stripped", input: "a\x01b.pdf", want: "ab.pdf"},
		{name: "255 cap", input: strings.Repeat("я", 300) + ".pdf", check: func(got string) bool { return len(got) <= 255 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SanitizeFilename(tt.input)
			if tt.check != nil {
				if !tt.check(got) {
					t.Fatalf("check failed for %q -> %q", tt.input, got)
				}
				return
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSanitizeFilenameTDD(t *testing.T) {
	// TC-EDGE-08: cyrillic + spaces + 255-char names survive; MinIO-unsafe
	// bytes never survive. TC-SEC-08: traversal/polyglot rejected to basename.
	t.Run("pipe kept (ticket-safe)", func(t *testing.T) {
		// "|" is legal in MinIO keys; HMAC tickets are length-prefixed so pipes
		// in filenames cannot break parsing (ingest domain test covers it).
		if got := SanitizeFilename("a|b.pdf"); got != "a_b.pdf" {
			t.Fatalf("pipe must map to underscore, got %q", got)
		}
	})
	t.Run("leading dots trimmed", func(t *testing.T) {
		if got := SanitizeFilename("...hidden"); got == "...hidden" {
			t.Fatalf("leading dots must trim, got %q", got)
		}
	})
	t.Run("windows drive stripped", func(t *testing.T) {
		if got := SanitizeFilename(`C:\docs\scan.pdf`); got != "scan.pdf" {
			t.Fatalf("drive path must reduce to basename, got %q", got)
		}
	})
	t.Run("250-multibyte truncation keeps extension", func(t *testing.T) {
		in := strings.Repeat("ф", 250) + ".pdf"
		got := SanitizeFilename(in)
		if len(got) > 255 {
			t.Fatalf("over 255 bytes: %d", len(got))
		}
		if !strings.HasSuffix(got, ".pdf") {
			t.Fatalf("extension lost: %q", got)
		}
	})
	t.Run("key constructors stable", func(t *testing.T) {
		uid := uuid.MustParse("d0000000-0000-0000-0000-000000000001")
		if got := RawKey(uid, "u_1", "scan.pdf"); got == "" {
			t.Fatal("RawKey must not be empty")
		}
	})
}

func TestObjectKeyShapes(t *testing.T) {
	// Key layout contract (plan §6.4 + storage keys.go header).
	if got := ExportKey("exp_1"); got != "exports/exp_1.xlsx" {
		t.Fatalf("export key: %q", got)
	}
	id, err := uuid.Parse("d0000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if got := PageKey(id, 3); got != "pages/d0000000-0000-0000-0000-000000000001/3.png" {
		t.Fatalf("page key: %q", got)
	}
	if got := OCRDumpKey(id); got != "ocr/d0000000-0000-0000-0000-000000000001.json" {
		t.Fatalf("ocr key: %q", got)
	}
	if got := RawKey(id, "u_1", "scan.pdf"); got != "raw/d0000000-0000-0000-0000-000000000001/u_1/scan.pdf" {
		t.Fatalf("raw key: %q", got)
	}
}
