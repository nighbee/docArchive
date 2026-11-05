package application

import (
	"context"
	"errors"
	"testing"

	"docarchive/internal/modules/ocr/domain"
)

type stubRecognizer struct {
	name  string
	res   domain.PageResult
	err   error
	calls int
}

func (s *stubRecognizer) Name() string { return s.name }

func (s *stubRecognizer) Recognize(_ context.Context, _ domain.RecognizeRequest) (domain.PageResult, error) {
	s.calls++
	return s.res, s.err
}

func TestRecognizeWithFallback(t *testing.T) {
	good := domain.PageResult{Lines: []domain.Line{{Text: "hi", Confidence: 0.9}}, Confidence: 0.9, Engine: "paddle"}
	weak := domain.PageResult{Lines: []domain.Line{{Text: "hi", Confidence: 0.2}}, Confidence: 0.2, Engine: "paddle"}
	fb := domain.PageResult{Lines: []domain.Line{{Text: "hi", Confidence: 0.8}}, Confidence: 0.8, Engine: "tesseract"}

	tests := []struct {
		name       string
		primary    *stubRecognizer
		fallback   *stubRecognizer // nil = no fallback configured
		wantEngine string
		wantErr    bool
	}{
		{name: "primary confident, no fallback call", primary: &stubRecognizer{name: "paddle", res: good}, fallback: &stubRecognizer{name: "tesseract", res: fb}, wantEngine: "paddle"},
		{name: "primary weak triggers fallback", primary: &stubRecognizer{name: "paddle", res: weak}, fallback: &stubRecognizer{name: "tesseract", res: fb}, wantEngine: "tesseract"},
		{name: "primary 5xx triggers fallback", primary: &stubRecognizer{name: "paddle", err: domain.NewRetriable("boom", errors.New("500"))}, fallback: &stubRecognizer{name: "tesseract", res: fb}, wantEngine: "tesseract"},
		{name: "primary fatal never falls back", primary: &stubRecognizer{name: "paddle", err: domain.NewFatal("bad image", errors.New("400"))}, fallback: &stubRecognizer{name: "tesseract", res: fb}, wantErr: true},
		{name: "no fallback configured surfaces error", primary: &stubRecognizer{name: "paddle", err: domain.NewRetriable("down", errors.New("500"))}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fb Recognizer
			if tt.fallback != nil {
				fb = tt.fallback
			}
			got, err := RecognizeWithFallback(context.Background(), tt.primary, fb, domain.RecognizeRequest{})
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Engine != tt.wantEngine {
				t.Fatalf("want engine %s, got %s", tt.wantEngine, got.Engine)
			}
		})
	}
}
