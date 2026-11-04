package infrastructure

import (
	"context"
	"net/http"
	"testing"
	"time"

	"docarchive/internal/modules/ocr/domain"
)

// --- Extensions: Paddle + Tesseract edge coverage (httptest canned JSON) ---

func TestDevMockBadBaseURL(t *testing.T) {
	// Unreachable host must surface a retriable error, never a fatal one.
	d := NewDevMock("http://127.0.0.1:1", 200*time.Millisecond)
	_, err := d.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
	if err == nil {
		t.Fatal("want error for unreachable devmock")
	}
	if !domain.IsRetriable(err) {
		t.Fatalf("want retriable, got %v", err)
	}
}

func TestDevMockStatusMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		fatal  bool
	}{
		{name: "400 fatal", status: 400, fatal: true},
		{name: "404 fatal", status: 404, fatal: true},
		{name: "429 retriable", status: 429},
		{name: "502 retriable", status: 502},
		{name: "503 retriable", status: 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := devmockFixture(tt.status, `{}`)
			defer srv.Close()
			d := NewDevMock(srv.URL, time.Minute)
			_, err := d.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
			if err == nil {
				t.Fatal("want error")
			}
			if tt.fatal && !domain.IsFatal(err) {
				t.Fatalf("want fatal, got %v", err)
			}
			if !tt.fatal && !domain.IsRetriable(err) {
				t.Fatalf("want retriable, got %v", err)
			}
		})
	}
}

func TestPaddleStatusMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		fatal  bool
		retri  bool
	}{
		{name: "400 fatal", status: 400, fatal: true},
		{name: "401 fatal", status: 401, fatal: true},
		{name: "422 fatal", status: 422, fatal: true},
		{name: "429 retriable", status: 429, retri: true},
		{name: "500 retriable", status: 500, retri: true},
		{name: "503 retriable", status: 503, retri: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := devmockFixture(tt.status, `{}`)
			defer srv.Close()
			p := NewPaddle(srv.URL, time.Minute)
			_, err := p.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
			if err == nil {
				t.Fatal("want error")
			}
			if tt.fatal && !domain.IsFatal(err) {
				t.Fatalf("want fatal, got %v", err)
			}
			if tt.retri && !domain.IsRetriable(err) {
				t.Fatalf("want retriable, got %v", err)
			}
		})
	}
}

func TestPaddleTruncatedAndFlatShapes(t *testing.T) {
	t.Run("truncated json retriable", func(t *testing.T) {
		srv := devmockFixture(200, `{"lines":[`)
		defer srv.Close()
		p := NewPaddle(srv.URL, time.Minute)
		_, err := p.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
		if err == nil || !domain.IsRetriable(err) {
			t.Fatalf("want retriable decode error, got %v", err)
		}
	})
	t.Run("flat text+boxes shape", func(t *testing.T) {
		srv := devmockFixture(200, `{"text":"one\ntwo","boxes":[[1,2,5,6],[7,8,9,10]],"confidence":0.9,"lang":"rus"}`)
		defer srv.Close()
		p := NewPaddle(srv.URL, time.Minute)
		res, err := p.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Engine != "paddle" || len(res.Lines) != 2 {
			t.Fatalf("want 2 flat lines, got %+v", res)
		}
		if res.Lines[0].BBox != [4]int{1, 2, 4, 4} {
			t.Fatalf("bbox not converted x1,y1,x2,y2 -> x,y,w,h: %+v", res.Lines[0].BBox)
		}
	})
	t.Run("unreachable retriable", func(t *testing.T) {
		p := NewPaddle("http://127.0.0.1:1", 200*time.Millisecond)
		_, err := p.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
		if err == nil || !domain.IsRetriable(err) {
			t.Fatalf("want retriable, got %v", err)
		}
	})
}

func TestTesseractStatusMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		fatal  bool
		retri  bool
	}{
		{name: "4xx fatal", status: 400, body: `{}`, fatal: true},
		{name: "404 fatal", status: 404, body: `{}`, fatal: true},
		{name: "5xx retriable", status: 500, body: `{}`, retri: true},
		{name: "429 retriable", status: 429, body: `{}`, retri: true},
		{name: "200 truncated retriable", status: 200, body: `{"lang":`, retri: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := devmockFixture(tt.status, tt.body)
			defer srv.Close()
			tx := NewTesseract(srv.URL, time.Minute)
			_, err := tx.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
			if err == nil {
				t.Fatal("want error")
			}
			if tt.fatal && !domain.IsFatal(err) {
				t.Fatalf("want fatal, got %v", err)
			}
			if tt.retri && !domain.IsRetriable(err) {
				t.Fatalf("want retriable, got %v", err)
			}
		})
	}
}

func TestTesseractUnreachableAndEngineLabel(t *testing.T) {
	tx := NewTesseract("http://127.0.0.1:1", 200*time.Millisecond)
	_, err := tx.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
	if err == nil || !domain.IsRetriable(err) {
		t.Fatalf("want retriable for unreachable, got %v", err)
	}
	if tx.Name() != "tesseract" {
		t.Fatalf("engine label = %q, want tesseract", tx.Name())
	}
	var _ = http.MethodPost // keep net/http import if fixtures change
}
