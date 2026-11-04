// Package application tests the ingest pure helpers: shortRef edge cases,
// folderOf shapes, uploadObjectKey layout, sniffContentType mapping and
// isZip magic. Service flows with fakes live in uploads_test.go; this file
// covers only the pure functions.
package application

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// --- shortRef ---

func TestShortRefTable(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty falls back", in: "", want: "f"},
		{name: "only symbols fall back", in: "!!!", want: "f"},
		{name: "only spaces fall back", in: "   ", want: "f"},
		{name: "plain ref kept", in: "ref1", want: "ref1"},
		{name: "dashes underscores kept", in: "a-b_c", want: "a-b_c"},
		{name: "cyrillic stripped to fallback", in: "папка", want: "f"},
		{name: "mixed keeps latin", in: "папка-1245", want: "-1245"},
		{name: "slash stripped", in: "a/b", want: "ab"},
		{name: "dots stripped", in: "file.pdf", want: "filepdf"},
		{name: "exactly 24 kept", in: strings.Repeat("a", 24), want: strings.Repeat("a", 24)},
		{name: "long truncated to 24", in: strings.Repeat("b", 100), want: strings.Repeat("b", 24)},
		{name: "unicode heavy truncated", in: strings.Repeat("é", 100), want: "f"},
		{name: "emoji only", in: "📁📄", want: "f"},
		{name: "long mixed", in: "prefix-" + strings.Repeat("x", 40), want: "prefix-" + strings.Repeat("x", 17)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shortRef(tt.in); got != tt.want {
				t.Fatalf("shortRef(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// --- folderOf ---

func TestFolderOfTable(t *testing.T) {
	tests := []struct {
		name   string
		ref    string
		want   string
		wantOK bool
	}{
		{name: "nested forward slash", ref: "1245-21/договор.pdf", want: "1245-21", wantOK: true},
		{name: "deep path takes first", ref: "a/b/c.pdf", want: "a", wantOK: true},
		{name: "backslash windows", ref: `folder\file.pdf`, want: "folder", wantOK: true},
		{name: "no folder", ref: "plain.pdf", want: "", wantOK: false},
		{name: "empty", ref: "", want: "", wantOK: false},
		{name: "leading slash rejected", ref: "/file.pdf", want: "", wantOK: false},
		{name: "folder needs sanitizing", ref: "my folder/file.pdf", want: "my folder", wantOK: true},
		{name: "dot folder rejected", ref: "./file.pdf", want: "", wantOK: false},
		{name: "dotdot folder rejected", ref: "../file.pdf", want: "", wantOK: false},
		{name: "single slash only", ref: "/", want: "", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := folderOf(tt.ref)
			if ok != tt.wantOK || got != tt.want {
				t.Fatalf("folderOf(%q) = (%q, %v), want (%q, %v)", tt.ref, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// --- uploadObjectKey / objectKeyFor ---

func TestUploadObjectKeyShape(t *testing.T) {
	batch := uuid.New()
	key := uploadObjectKey(batch, "ref1", "doc.pdf")
	want := "raw/" + batch.String() + "/" + shortRef("ref1") + "/doc.pdf"
	if key != want {
		t.Fatalf("uploadObjectKey = %q, want %q", key, want)
	}
	t.Run("mirrors request layout for odd refs", func(t *testing.T) {
		batch2 := uuid.New()
		got := uploadObjectKey(batch2, "папка-1", "scan.pdf")
		want2 := "raw/" + batch2.String() + "/" + shortRef("папка-1") + "/scan.pdf"
		if got != want2 {
			t.Fatalf("got %q want %q", got, want2)
		}
		if strings.Contains(got, "папка") {
			t.Fatalf("sanitized ref must not leak unicode: %q", got)
		}
	})
}

// --- sniffContentType ---

func TestSniffContentTypeTable(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{name: "scan.pdf", want: "application/pdf"},
		{name: "SCAN.PDF", want: "application/pdf"},
		{name: "photo.jpg", want: "image/jpeg"},
		{name: "photo.JPG", want: "image/jpeg"},
		{name: "photo.jpeg", want: "image/jpeg"},
		{name: "photo.JPEG", want: "image/jpeg"},
		{name: "scan.png", want: "image/png"},
		{name: "scan.PNG", want: "image/png"},
		{name: "scan.tif", want: "image/tiff"},
		{name: "scan.TIF", want: "image/tiff"},
		{name: "scan.tiff", want: "image/tiff"},
		{name: "scan.TIFF", want: "image/tiff"},
		{name: "clip.mp4", want: "application/octet-stream"},
		{name: "noext", want: "application/octet-stream"},
		{name: "empty", want: "application/octet-stream"},
		{name: "pdfish suffix", want: "application/octet-stream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sniffContentType(tt.name)
			if tt.name == "pdfish suffix" {
				got = sniffContentType("scan.pdfx")
			}
			if got != tt.want {
				t.Fatalf("sniffContentType(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

// --- isZip ---

func TestIsZipTable(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want bool
	}{
		{name: "nil", body: nil, want: false},
		{name: "empty", body: []byte{}, want: false},
		{name: "short", body: []byte("PK"), want: false},
		{name: "exact magic", body: []byte("PK\x03\x04"), want: true},
		{name: "magic with payload", body: append([]byte("PK\x03\x04"), []byte("xlsx...")...), want: true},
		{name: "wrong magic", body: []byte("PK\x05\x06rest"), want: false},
		{name: "text", body: []byte("not a zip at all"), want: false},
		{name: "lowercase pk", body: []byte("pk\x03\x04"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isZip(tt.body); got != tt.want {
				t.Fatalf("isZip(%q) = %v, want %v", tt.body, got, tt.want)
			}
		})
	}
}

// --- itoa (ingest-local) ---

func TestItoaIngest(t *testing.T) {
	tests := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{3, "3"},
		{19, "19"},
		{100, "100"},
	}
	for _, tt := range tests {
		if got := itoa(tt.in); got != tt.want {
			t.Fatalf("itoa(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
