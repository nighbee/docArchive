package infrastructure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"docarchive/internal/modules/ocr/domain"
)

func devmockFixture(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestDevMockRecognize(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr bool
		retri   bool
	}{
		{
			name:   "happy path",
			status: 200,
			body:   `{"lang":"rus","confidence":0.95,"lines":[{"text":"hello","bbox":[1,2,3,4],"confidence":0.9}]}`,
		},
		{name: "5xx retriable", status: 500, body: `{}`, wantErr: true, retri: true},
		{name: "4xx fatal", status: 422, body: `{}`, wantErr: true},
		{name: "truncated json retriable", status: 200, body: `{"lang":`, wantErr: true, retri: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := devmockFixture(tt.status, tt.body)
			defer srv.Close()
			d := NewDevMock(srv.URL, time.Minute)
			res, err := d.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error")
				}
				if tt.retri && !domain.IsRetriable(err) {
					t.Fatalf("want retriable, got %v", err)
				}
				if !tt.retri && !domain.IsFatal(err) {
					t.Fatalf("want fatal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Engine != "devmock" || len(res.Lines) != 1 || res.Lines[0].Text != "hello" {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestTesseractRecognize(t *testing.T) {
	srv := devmockFixture(200, `{"lang":"kaz","confidence":0.8,"lines":[{"text":"сәлем","bbox":[0,0,9,9],"confidence":0.8}]}`)
	defer srv.Close()
	tx := NewTesseract(srv.URL, time.Minute)
	res, err := tx.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Engine != "tesseract" {
		t.Fatalf("want engine label tesseract, got %s", res.Engine)
	}
	if res.Lang != "kaz" {
		t.Fatalf("want kaz, got %s", res.Lang)
	}
}

func TestPaddleRecognize(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    bool
		retri      bool
		wantEngine string
	}{
		{
			name:       "happy path",
			status:     200,
			body:       `{"lines":[{"text":"Договор","box":[1,2,3,4],"confidence":0.9}],"confidence":0.9,"lang":"rus"}`,
			wantEngine: "paddle",
		},
		{
			name:       "alt bbox key",
			status:     200,
			body:       `{"lines":[{"text":"Договор","bbox":[5,6,7,8],"confidence":0.7}],"confidence":0.7}`,
			wantEngine: "paddle",
		},
		{name: "5xx retriable", status: 502, body: `{}`, wantErr: true, retri: true},
		{name: "4xx fatal", status: 400, body: `{}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := devmockFixture(tt.status, tt.body)
			defer srv.Close()
			p := NewPaddle(srv.URL, time.Minute)
			res, err := p.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
			if tt.wantErr {
				if err == nil {
					t.Fatalf("want error")
				}
				if tt.retri && !domain.IsRetriable(err) {
					t.Fatalf("want retriable, got %v", err)
				}
				if !tt.retri && !domain.IsFatal(err) {
					t.Fatalf("want fatal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Engine != tt.wantEngine {
				t.Fatalf("want %s, got %s", tt.wantEngine, res.Engine)
			}
		})
	}
}
