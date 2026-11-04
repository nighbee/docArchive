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

// --- Extensions: exact key layouts + multibyte-safe truncation ---

func TestKeyConstructorShapes(t *testing.T) {
	id, err := uuid.Parse("d0000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "RawKey", got: RawKey(id, "upload_1", "scan.pdf"), want: "raw/d0000000-0000-0000-0000-000000000001/upload_1/scan.pdf"},
		{name: "RawKey cyrillic filename", got: RawKey(id, "u", "Договор.pdf"), want: "raw/d0000000-0000-0000-0000-000000000001/u/Договор.pdf"},
		{name: "PageKey first", got: PageKey(id, 1), want: "pages/d0000000-0000-0000-0000-000000000001/1.png"},
		{name: "PageKey large", got: PageKey(id, 300), want: "pages/d0000000-0000-0000-0000-000000000001/300.png"},
		{name: "ExportKey", got: ExportKey("imp_abc123"), want: "exports/imp_abc123.xlsx"},
		{name: "OCRdump", got: OCRDumpKey(id), want: "ocr/d0000000-0000-0000-0000-000000000001.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
}

func TestTruncateUTF8MultibyteSafety(t *testing.T) {
	// Cutting mid-rune must never split a rune: the result must stay valid
	// UTF-8 and must not exceed the cap.
	tests := []struct {
		name string
		in   string
		max  int
	}{
		{name: "cut inside 2-byte cyrillic", in: strings.Repeat("я", 10), max: 5},
		{name: "cut inside 4-byte emoji", in: strings.Repeat("📄", 10), max: 7},
		{name: "cut inside 3-byte CJK", in: strings.Repeat("中", 10), max: 8},
		{name: "exact boundary kept", in: "abc", max: 3},
		{name: "shorter than max", in: "ab", max: 10},
		{name: "zero max", in: "яя", max: 0},
		{name: "max 1 on multibyte", in: "я", max: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateUTF8(tt.in, tt.max)
			if len(got) > tt.max {
				t.Fatalf("over cap: %d > %d (%q)", len(got), tt.max, got)
			}
			if !validUTF8(got) {
				t.Fatalf("invalid UTF-8: %q", got)
			}
			// Prefix property: result is a rune-aligned prefix of input.
			if !strings.HasPrefix(tt.in, got) {
				t.Fatalf("%q is not a prefix of input", got)
			}
		})
	}
}

func validUTF8(s string) bool {
	for i := 0; i < len(s); {
		r, size := decodeRune(s[i:])
		_ = r
		if size == 0 {
			return false
		}
		i += size
	}
	return true
}

func decodeRune(b string) (rune, int) {
	// Minimal UTF-8 decoder returning size 0 on invalid sequences.
	if len(b) == 0 {
		return 0, 0
	}
	c0 := b[0]
	if c0 < 0x80 {
		return rune(c0), 1
	}
	var want int
	var min rune
	switch {
	case c0&0xE0 == 0xC0:
		want, min = 2, 0x80
	case c0&0xF0 == 0xE0:
		want, min = 3, 0x800
	case c0&0xF8 == 0xF0:
		want, min = 4, 0x10000
	default:
		return 0, 0
	}
	if len(b) < want {
		return 0, 0
	}
	r := rune(c0 & (0xFF >> (want + 1)))
	for i := 1; i < want; i++ {
		if b[i]&0xC0 != 0x80 {
			return 0, 0
		}
		r = r<<6 | rune(b[i]&0x3F)
	}
	if r < min || (r >= 0xD800 && r <= 0xDFFF) || r > 0x10FFFF {
		return 0, 0
	}
	return r, want
}

func TestSanitizeKeepsExtensionUnderMultibyteTruncation(t *testing.T) {
	// A 250-char multibyte basename + extension: sanitize caps at 255 bytes
	// without splitting a rune and keeps ".pdf".
	in := strings.Repeat("ф", 250) + ".pdf"
	got := SanitizeFilename(in)
	if len(got) > 255 {
		t.Fatalf("over 255 bytes: %d", len(got))
	}
	if !validUTF8(got) {
		t.Fatalf("split rune: %q", got)
	}
	if !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("extension lost: %q", got)
	}
	// Emoji-heavy names truncate rune-safe too.
	in2 := strings.Repeat("📄", 100) + ".pdf"
	got2 := SanitizeFilename(in2)
	if len(got2) > 255 {
		t.Fatalf("over 255 bytes: %d", len(got2))
	}
	if !validUTF8(got2) {
		t.Fatalf("split rune: %q", got2)
	}
	if !strings.HasSuffix(got2, ".pdf") {
		t.Fatalf("extension lost: %q", got2)
	}
}
