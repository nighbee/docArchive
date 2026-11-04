package infrastructure

import (
	"context"
	"encoding/json"
	"io"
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
	// Real server shape: {text, boxes (x1,y1,x2,y2), lang, engine}.
	// The fixture asserts the client hits /predict-tesseract with image_b64
	// and pairs text lines with boxes.
	var gotQuery, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/predict-tesseract" {
			t.Errorf("path = %q, want /predict-tesseract", r.URL.Path)
		}
		gotQuery = r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"сәлем\nәлем","boxes":[[0,0,9,9],[0,10,9,19]],"lang":"kaz","engine":"tesseract-kaz"}`))
	}))
	defer srv.Close()
	tx := NewTesseract(srv.URL, time.Minute)
	res, err := tx.Recognize(context.Background(), domain.RecognizeRequest{ImageBytes: []byte("img")})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotQuery != "lang=kaz" {
		t.Errorf("query = %q, want lang=kaz (default hint is Kazakh)", gotQuery)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("request body is not JSON: %v", err)
	}
	if _, ok := payload["image_b64"]; !ok {
		t.Errorf("request body keys = %v, want image_b64 (server contract)", payload)
	}
	if len(payload) != 1 {
		t.Errorf("request body has extra keys beyond server contract: %v", payload)
	}
	if res.Engine != "tesseract-kaz" {
		t.Fatalf("want engine label tesseract-kaz from server, got %s", res.Engine)
	}
	if res.Lang != "kaz" {
		t.Fatalf("want kaz, got %s", res.Lang)
	}
	if len(res.Lines) != 2 || res.Lines[0].Text != "сәлем" || res.Lines[1].Text != "әлем" {
		t.Fatalf("lines not paired with boxes: %+v", res.Lines)
	}
	if res.Lines[0].BBox != [4]int{0, 0, 9, 9} {
		t.Fatalf("x1,y1,x2,y2 must become x,y,w,h: %+v", res.Lines[0].BBox)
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
