package domain

import (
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
