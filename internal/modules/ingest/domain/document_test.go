package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

func TestDocumentTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    DocumentStatus
		to      DocumentStatus
		wantErr bool
	}{
		{name: "happy: uploaded->ocr_done", from: DocUploaded, to: DocOcrDone},
		{name: "happy: ocr_done->classified", from: DocOcrDone, to: DocClassified},
		{name: "happy: classified->extracted", from: DocClassified, to: DocExtracted},
		{name: "happy: extracted->approved", from: DocExtracted, to: DocApproved},
		{name: "happy: extracted->in_review", from: DocExtracted, to: DocInReview},
		{name: "happy: approved->indexed", from: DocApproved, to: DocIndexed},
		{name: "happy: in_review->indexed", from: DocInReview, to: DocIndexed},
		{name: "happy: in_review->approved", from: DocInReview, to: DocApproved},
		{name: "happy: indexed->failed", from: DocIndexed, to: DocFailed},
		{name: "happy: failed->uploaded (reprocess)", from: DocFailed, to: DocUploaded},
		{name: "happy: any->failed", from: DocClassified, to: DocFailed},
		{name: "invalid: skip step", from: DocUploaded, to: DocClassified, wantErr: true},
		{name: "invalid: backwards", from: DocExtracted, to: DocOcrDone, wantErr: true},
		{name: "invalid: indexed terminal", from: DocIndexed, to: DocApproved, wantErr: true},
		{name: "invalid: self", from: DocUploaded, to: DocUploaded, wantErr: true},
		{name: "invalid: reprocess wrong origin", from: DocUploaded, to: DocIndexed, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Document{Status: tt.from}
			err := d.TransitionTo(tt.to)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error for %q -> %q", tt.from, tt.to)
				}
				if kernel.CodeOf(err) != kernel.CodeInvalidState {
					t.Fatalf("want invalid_state, got %v (%v)", kernel.CodeOf(err), err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d.Status != tt.to {
				t.Fatalf("got %q, want %q", d.Status, tt.to)
			}
		})
	}
}

func TestReprocessTarget(t *testing.T) {
	tests := []struct {
		name    string
		step    string
		want    DocumentStatus
		wantErr bool
	}{
		{name: "preprocess", step: "preprocess", want: DocUploaded},
		{name: "ocr", step: "ocr", want: DocUploaded},
		{name: "classify", step: "classify", want: DocOcrDone},
		{name: "extract", step: "extract", want: DocClassified},
		{name: "unknown", step: "link_case", wantErr: true},
		{name: "empty", step: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReprocessTarget(tt.step)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error for %q", tt.step)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateUploadFile(t *testing.T) {
	good := UploadFile{ClientRef: "a", Filename: "scan.pdf", Size: 100,
		ContentType: "application/pdf", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	if err := ValidateUploadFile(good); err != nil {
		t.Fatalf("good file rejected: %v", err)
	}
	tests := []struct {
		name string
		mut  func(*UploadFile)
	}{
		{name: "empty ref", mut: func(f *UploadFile) { f.ClientRef = "" }},
		{name: "empty name", mut: func(f *UploadFile) { f.Filename = " " }},
		{name: "too big", mut: func(f *UploadFile) { f.Size = MaxFileBytes + 1 }},
		{name: "zero size", mut: func(f *UploadFile) { f.Size = 0 }},
		{name: "bad type", mut: func(f *UploadFile) { f.ContentType = "text/plain" }},
		{name: "bad sha", mut: func(f *UploadFile) { f.SHA256 = "xyz" }},
		{name: "uppercase sha", mut: func(f *UploadFile) { f.SHA256 = "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := good
			tt.mut(&f)
			if err := ValidateUploadFile(f); err == nil {
				t.Fatal("want validation error")
			}
		})
	}
}

func TestUploadTicketRoundTrip(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long........")
	batch := uuid.New()
	f := UploadFile{ClientRef: "a", Filename: "паспорт.pdf", Size: 10,
		ContentType: "application/pdf", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	now := time.Now()
	tok := MintUploadID(secret, batch, f, now)
	got, err := ParseUploadID(secret, tok, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.BatchID != batch || got.SHA256 != f.SHA256 || got.Filename != f.Filename {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if got.ClientRef != "a" {
		t.Fatalf("clientRef lost: %+v", got)
	}
	if _, err := ParseUploadID(secret, tok, now.Add(UploadIDLifetime+time.Minute)); err == nil {
		t.Fatal("want expiry error")
	}
	other := uuid.New()
	tok2 := MintUploadID(secret, other, f, now)
	got2, err := ParseUploadID(secret, tok2, now)
	if err != nil || got2.BatchID == batch {
		t.Fatalf("batch binding broken: %+v %v", got2, err)
	}
	if _, err := ParseUploadID([]byte("wrong-secret"), tok, now); err == nil {
		t.Fatal("want signature error")
	}
}

func TestUploadTicketPipeFilename(t *testing.T) {
	// Filenames may contain "|" (and any other bytes): length-prefixing must
	// survive them, and clientRef must round-trip for key reconstruction.
	secret := []byte("test-secret-32-bytes-long........")
	batch := uuid.New()
	f := UploadFile{ClientRef: "1245-21/договор.pdf", Filename: "a|b|c.pdf", Size: 10,
		ContentType: "application/pdf", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	now := time.Now()
	tok := MintUploadID(secret, batch, f, now)
	got, err := ParseUploadID(secret, tok, now)
	if err != nil {
		t.Fatalf("parse pipe filename: %v", err)
	}
	if got.Filename != "a|b|c.pdf" || got.ClientRef != "1245-21/договор.pdf" {
		t.Fatalf("pipe round trip mismatch: %+v", got)
	}
}

func TestValidateRegistryMapping(t *testing.T) {
	good := RegistryMapping{Sheet: "Reestr", HeaderRow: 1,
		Columns: map[string]string{"case_number": "A", "applicant_name": "B"}}
	if err := ValidateRegistryMapping(good); err != nil {
		t.Fatalf("good mapping rejected: %v", err)
	}
	bad := RegistryMapping{HeaderRow: 0, Columns: map[string]string{}}
	if err := ValidateRegistryMapping(bad); err == nil {
		t.Fatal("want validation error")
	}
}

// --- TDD edge cases: upload validation boundaries (TC-ING-05/06, TC-SEC-08) ---

func TestValidateUploadFileBoundaries(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	base := UploadFile{ClientRef: "a", Filename: "scan.pdf", Size: 1,
		ContentType: "application/pdf", SHA256: sha}
	if err := ValidateUploadFile(base); err != nil {
		t.Fatalf("size=1 must be valid: %v", err)
	}
	atMax := base
	atMax.Size = MaxFileBytes
	if err := ValidateUploadFile(atMax); err != nil {
		t.Fatalf("size=MaxFileBytes must be valid: %v", err)
	}
	overMax := base
	overMax.Size = MaxFileBytes + 1
	if err := ValidateUploadFile(overMax); err == nil {
		t.Fatal("want error for size=MaxFileBytes+1 (TC-ING-06)")
	}
	neg := base
	neg.Size = -5
	if err := ValidateUploadFile(neg); err == nil {
		t.Fatal("want error for negative size")
	}
	for _, ct := range []string{"application/pdf", "image/jpeg", "image/png", "image/tiff"} {
		ok := base
		ok.ContentType = ct
		if err := ValidateUploadFile(ok); err != nil {
			t.Fatalf("allowlisted %q rejected: %v", ct, err)
		}
	}
	for _, ct := range []string{"", "application/docx", "application/octet-stream", "text/plain", "IMAGE/JPEG"} {
		bad := base
		bad.ContentType = ct
		if err := ValidateUploadFile(bad); err == nil {
			t.Fatalf("want error for content-type %q (TC-ING-05)", ct)
		}
	}
	for _, shaBad := range []string{"", "xyz", strings.Repeat("0", 63), strings.Repeat("0", 65), strings.ToUpper(sha), "g" + sha[1:]} {
		bad := base
		bad.SHA256 = shaBad
		if err := ValidateUploadFile(bad); err == nil {
			t.Fatalf("want error for sha %q", shaBad)
		}
	}
	multi := base
	multi.Filename = ".."
	if err := ValidateUploadFile(multi); err != nil {
		// ".." is non-empty so validation passes; sanitizer handles it (see below).
		t.Fatalf("unexpected: %v", err)
	}
}

func TestSanitizeZipPath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{name: "simple file", in: "scan.pdf", want: "scan.pdf", ok: true},
		{name: "nested cyrillic", in: "1245-21/договор.pdf", want: "1245-21/договор.pdf", ok: true},
		{name: "backslashes normalized", in: `1245-21\заявление.jpg`, want: "1245-21/заявление.jpg", ok: true},
		{name: "dot segments dropped", in: "a/./b.pdf", want: "a/b.pdf", ok: true},
		{name: "dotdot escape", in: "../etc/passwd", ok: false},
		{name: "nested dotdot", in: "a/../../b.pdf", ok: false},
		{name: "absolute unix", in: "/etc/passwd", ok: false},
		{name: "absolute windows", in: `C:\scan.pdf`, ok: false},
		{name: "drive relative", in: "C:scan.pdf", ok: false},
		{name: "empty", in: "", ok: false},
		{name: "blank segment collapses", in: "a//b.pdf", want: "a/b.pdf", ok: true},
		{name: "control chars stripped", in: "a\x00b/c.pdf", want: "ab/c.pdf", ok: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := SanitizeZipPath(tt.in)
			if ok != tt.ok || (ok && got != tt.want) {
				t.Fatalf("SanitizeZipPath(%q) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestSniffZipContentType(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want string
	}{
		{name: "pdf", body: []byte("%PDF-1.7 fake"), want: "application/pdf"},
		{name: "jpeg", body: []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00}, want: "image/jpeg"},
		{name: "png", body: []byte("\x89PNG\r\n\x1a\nfake"), want: "image/png"},
		{name: "tiff little-endian", body: []byte{'I', 'I', 42, 0, 1}, want: "image/tiff"},
		{name: "tiff big-endian", body: []byte{'M', 'M', 0, 42, 1}, want: "image/tiff"},
		{name: "text rejected", body: []byte("hello world, not a scan"), want: ""},
		{name: "nested zip rejected (no recursion)", body: []byte{'P', 'K', 3, 4, 1}, want: ""},
		{name: "empty rejected", body: nil, want: ""},
		{name: "truncated magic rejected", body: []byte("%PD"), want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SniffZipContentType(tt.body); got != tt.want {
				t.Fatalf("SniffZipContentType = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSanitizeFilenameEdges(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "path traversal stripped", in: "../../etc/passwd", want: "....etcpasswd"},
		{name: "backslashes stripped", in: `a\b\c.pdf`, want: "abc.pdf"},
		{name: "nul + control stripped", in: "a\x00\x1fb.pdf", want: "ab.pdf"},
		{name: "dotdot becomes upload.bin", in: "..", want: "upload.bin"},
		{name: "empty becomes upload.bin", in: "", want: "upload.bin"},
		{name: "spaces-only becomes upload.bin", in: "   ", want: "upload.bin"},
		{name: "cyrillic kept", in: "Договор Д-101.pdf", want: "Договор Д-101.pdf"},
		{name: "emoji kept", in: "скан 📄.pdf", want: "скан 📄.pdf"},
		{name: "spaces kept", in: "my scan 01.pdf", want: "my scan 01.pdf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SanitizeFilename(tt.in); got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
	long := strings.Repeat("ф", 300) + ".pdf"
	got := SanitizeFilename(long)
	if n := len([]rune(got)); n != 200 {
		t.Fatalf("long name must truncate to 200 runes, got %d (%q)", n, got)
	}
	if !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("truncation must keep the tail (extension): %q", got)
	}
}

func TestLegacyTicketStillParses(t *testing.T) {
	// Pre-clientRef pipe-format tickets must keep working (backward compat):
	// build one by hand with the old "a|b|c|d|e|sig" layout.
	secret := []byte("test-secret-32-bytes-long........")
	batch := uuid.New()
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	now := time.Now()
	exp := now.Add(time.Minute).UTC().Unix()
	msg := batch.String() + "|" + sha + "|old.pdf|application/pdf|" + itoa64(exp)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(msg))
	sig := hex.EncodeToString(mac.Sum(nil))
	tok := base64.RawURLEncoding.EncodeToString([]byte(msg + "|" + sig))
	got, err := ParseUploadID(secret, tok, now)
	if err != nil {
		t.Fatalf("legacy ticket must parse: %v", err)
	}
	if got.BatchID != batch || got.SHA256 != sha || got.Filename != "old.pdf" {
		t.Fatalf("legacy round trip mismatch: %+v", got)
	}
	if got.ClientRef != "" {
		t.Fatalf("legacy tickets carry no clientRef, got %q", got.ClientRef)
	}
}
