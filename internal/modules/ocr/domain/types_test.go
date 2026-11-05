package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestDetectPageCount(t *testing.T) {
	// validPNG is a 1x1 pixel PNG (stdlib-decodable).
	const validPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\fIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82"
	tests := []struct {
		name        string
		contentType string
		data        string
		want        int
		wantErr     bool
		fatal       bool
	}{
		{name: "png image one page", contentType: "image/png", data: validPNG, want: 1},
		{name: "corrupt png unreadable", contentType: "image/png", data: "not an image", wantErr: true, fatal: true},
		{name: "empty tiff unreadable", contentType: "image/tiff", data: "", wantErr: true, fatal: true},
		{name: "tiff one page", contentType: "image/tiff", data: "II*\x00", want: 1},
		{name: "pdf two pages", contentType: "application/pdf", data: "%PDF-1.4 /Type/Page /Type/Page /Type/Pages", want: 2},
		{name: "pdf counted pages", contentType: "application/pdf", data: "%PDF-1.4 /Type/Pages /Type/Page /Type/Page /Type/Page", want: 3},
		{name: "pdf zero pages unreadable", contentType: "application/pdf", data: "%PDF-1.4 /Type/Pages", wantErr: true, fatal: true},
		{name: "not a pdf unreadable", contentType: "application/pdf", data: "hello world", wantErr: true, fatal: true},
		{name: "unknown type unreadable", contentType: "text/plain", data: "hi", wantErr: true, fatal: true},
		// TDD: hostile inputs (TC-SEC-08).
		{name: "empty bytes unreadable", contentType: "application/pdf", data: "", wantErr: true, fatal: true},
		{name: "pdf header only unreadable", contentType: "application/pdf", data: "%PDF-1.4", wantErr: true, fatal: true},
		{name: "zip bomb masquerading as pdf", contentType: "application/pdf", data: "PK\x03\x04" + string(make([]byte, 100)), wantErr: true, fatal: true},
		{name: "polyglot png+zip: png wins", contentType: "image/png", data: validPNG + "PK\x03\x04", want: 1},
		{name: "uppercase content type rejected", contentType: "IMAGE/PNG", data: validPNG, wantErr: true, fatal: true},
		{name: "trailing-space type rejected", contentType: "image/png ", data: validPNG, wantErr: true, fatal: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DetectPageCount(tt.contentType, []byte(tt.data))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error, got %d", got)
				}
				if tt.fatal && !errors.Is(err, ErrUnreadableFile) {
					t.Fatalf("want ErrUnreadableFile, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("want %d, got %d", tt.want, got)
			}
		})
	}
}

func TestDetectLang(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "russian", input: "Договор поставки оборудования", want: "rus"},
		{name: "kazakh letters", input: "Қазақстан Республикасы, ғимарат", want: "kaz"},
		{name: "empty defaults rus", input: "", want: "rus"},
		{name: "mixed kazakh wins", input: "ТОО Пример і", want: "kaz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DetectLang(tt.input); got != tt.want {
				t.Fatalf("want %s, got %s", tt.want, got)
			}
		})
	}
}

func TestMeanConfidence(t *testing.T) {
	full := PageResult{Lines: []Line{{Confidence: 0.9}, {Confidence: 0.7}}, Confidence: 0.8}
	if got := full.MeanConfidence(); got != 0.8 {
		t.Fatalf("want 0.8, got %v", got)
	}
	blank := PageResult{Confidence: 1.0}
	if got := blank.MeanConfidence(); got != 1.0 {
		t.Fatalf("want 1.0 for blank page, got %v", got)
	}
}

func TestEngineErrorClassification(t *testing.T) {
	ret := NewRetriable("boom", errors.New("500"))
	if !IsRetriable(ret) || IsFatal(ret) {
		t.Fatalf("want retriable, got %v", ret)
	}
	fat := NewFatal("bad image", errors.New("400"))
	if !IsFatal(fat) || IsRetriable(fat) {
		t.Fatalf("want fatal, got %v", fat)
	}
	if !IsFatal(ErrUnreadableFile) {
		t.Fatalf("want ErrUnreadableFile fatal")
	}
	plain := errors.New("boom")
	if IsRetriable(plain) || IsFatal(plain) {
		t.Fatalf("plain error must be neither: %v", plain)
	}
	var _ = strings.TrimSpace
}
