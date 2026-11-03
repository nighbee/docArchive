package storage

import (
	"strings"
	"testing"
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
