package storage

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Extra key-shape contract: exact layouts for every constructor.
// Complements TestObjectKeyShapes/TestKeyConstructorShapes without duplicating them.
func TestExtraKeyExactShapes(t *testing.T) {
	id := uuid.MustParse("d0000000-0000-0000-0000-000000000001")
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "RawKey layout", got: RawKey(id, "ticket_7", "report.pdf"), want: "raw/d0000000-0000-0000-0000-000000000001/ticket_7/report.pdf"},
		{name: "RawKey nested upload stays flat", got: RawKey(id, "u", "a.pdf"), want: "raw/d0000000-0000-0000-0000-000000000001/u/a.pdf"},
		{name: "PageKey zero", got: PageKey(id, 0), want: "pages/d0000000-0000-0000-0000-000000000001/0.png"},
		{name: "PageKey multi-digit", got: PageKey(id, 42), want: "pages/d0000000-0000-0000-0000-000000000001/42.png"},
		{name: "ExportKey id", got: ExportKey("exp_99"), want: "exports/exp_99.xlsx"},
		{name: "ExportKey registry import", got: ExportKey("imp_01"), want: "exports/imp_01.xlsx"},
		{name: "OCRdump layout", got: OCRDumpKey(id), want: "ocr/d0000000-0000-0000-0000-000000000001.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
}

func TestExtraTruncateUTF8RuneSafe(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
	}{
		{name: "split 2-byte cyrillic", in: strings.Repeat("ж", 20), max: 7},
		{name: "split 4-byte emoji", in: strings.Repeat("📄", 20), max: 9},
		{name: "split 3-byte CJK", in: strings.Repeat("中", 20), max: 10},
		{name: "mixed ascii+cyrillic", in: "ab" + strings.Repeat("я", 20), max: 5},
		{name: "max zero", in: "hello", max: 0},
		{name: "max one multibyte", in: "я", max: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateUTF8(tt.in, tt.max)
			if len(got) > tt.max {
				t.Fatalf("over cap: %d > %d (%q)", len(got), tt.max, got)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("split rune, invalid UTF-8: %q", got)
			}
			if !strings.HasPrefix(tt.in, got) {
				t.Fatalf("%q is not a prefix of input", got)
			}
			// Full string under cap passes through untouched.
			if full := truncateUTF8("abc", 10); full != "abc" {
				t.Fatalf("short string altered: %q", full)
			}
		})
	}
}

func TestExtraSanitizeWindowsReserved(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "colon mapped", input: "report:final.pdf", want: "report_final.pdf"},
		{name: "question mapped", input: "what?.pdf", want: "what_.pdf"},
		{name: "colon+question combo", input: "a:b?c.pdf", want: "a_b_c.pdf"},
		{name: "drive path basename", input: `C:\docs\scan.pdf`, want: "scan.pdf"},
		{name: "unc basename", input: `\\share\docs\file.pdf`, want: "file.pdf"},
		{name: "reserved star pipe", input: "a*b|c.pdf", want: "a_b_c.pdf"},
		{name: "quotes and brackets", input: `a"b<c>.pdf`, want: "a_b_c_.pdf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SanitizeFilename(tt.input)
			if got != tt.want {
				t.Fatalf("SanitizeFilename(%q) = %q, want %q", tt.input, got, tt.want)
			}
			if strings.ContainsAny(got, ":?") {
				t.Fatalf("windows reserved chars survive: %q", got)
			}
		})
	}
}
