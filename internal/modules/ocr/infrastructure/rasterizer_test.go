package infrastructure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"docarchive/internal/modules/ocr/domain"
)

func TestRasterizerContract(t *testing.T) {
	var got rasterizeRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rasterize" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"page_count":3,"dpi":200,"pages":[
			{"page":2,"png_b64":"` + base64.StdEncoding.EncodeToString([]byte("png2")) + `","width":10,"height":20,
			 "text_layer":{"text":"hello world","chars":10,"lines":[{"text":"hello world","bbox":[1,2,3,4]}]}},
			{"page":3,"png_b64":"` + base64.StdEncoding.EncodeToString([]byte("png3")) + `","width":10,"height":20,"text_layer":null}]}`))
	}))
	defer srv.Close()

	res, err := NewRasterizer(srv.URL+"/", time.Minute).Rasterize(context.Background(), domain.RasterizeRequest{
		Data: []byte("%PDF-x"), ContentType: "application/pdf", DPI: 9999, FirstPage: 2, LastPage: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ContentType != "application/pdf" || got.DPI != 600 || got.FirstPage != 2 || got.LastPage != 3 {
		t.Fatalf("request = %+v", got)
	}
	if raw, _ := base64.StdEncoding.DecodeString(got.FileB64); string(raw) != "%PDF-x" {
		t.Fatalf("file_b64 = %q", got.FileB64)
	}
	if res.PageCount != 3 || res.DPI != 200 || len(res.Pages) != 2 {
		t.Fatalf("res = %+v", res)
	}
	p2, p3 := res.Pages[0], res.Pages[1]
	if p2.PageNo != 2 || string(p2.PNG) != "png2" || p2.Width != 10 || p2.Height != 20 {
		t.Fatalf("p2 = %+v", p2)
	}
	if p2.TextLayer == nil || p2.TextLayer.Text != "hello world" || p2.TextLayer.Lines[0].BBox != [4]int{1, 2, 3, 4} {
		t.Fatalf("p2 text = %+v", p2.TextLayer)
	}
	if p3.TextLayer != nil || string(p3.PNG) != "png3" {
		t.Fatalf("p3 = %+v", p3)
	}
}

func TestRasterizerStatusMapping(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		retriable bool
		fatal     bool
	}{
		{status: 400, body: `{"detail":"unreadable pdf"}`, fatal: true},
		{status: 422, body: `{}`, fatal: true},
		{status: 404, body: `{}`, retriable: true},
		{status: 405, body: `{}`, retriable: true},
		{status: 429, body: `{}`, retriable: true},
		{status: 503, body: `{}`, retriable: true},
		{status: 200, body: `not json`, retriable: true},
		{status: 200, body: `{"page_count":1,"pages":[{"page":1,"png_b64":"%%%"}]}`, retriable: true},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := NewRasterizer(srv.URL, time.Minute).Rasterize(context.Background(), domain.RasterizeRequest{FirstPage: 1, LastPage: 1})
		srv.Close()
		if domain.IsRetriable(err) != c.retriable || domain.IsFatal(err) != c.fatal {
			t.Fatalf("status %d body %q: err=%v retriable=%v fatal=%v", c.status, c.body, err, domain.IsRetriable(err), domain.IsFatal(err))
		}
	}
	_, err := NewRasterizer("http://127.0.0.1:1", 200*time.Millisecond).Rasterize(context.Background(), domain.RasterizeRequest{})
	if !domain.IsRetriable(err) {
		t.Fatalf("unreachable must be retriable, got %v", err)
	}
}

func TestRasterSettingsFromEnv(t *testing.T) {
	t.Setenv("OCR_RASTER_DPI", "")
	t.Setenv("OCR_TEXT_LAYER_MIN_CHARS", "")
	if dpi, n := RasterSettingsFromEnv(); dpi != 300 || n != 40 {
		t.Fatalf("defaults = %d/%d", dpi, n)
	}
	t.Setenv("OCR_RASTER_DPI", "200")
	t.Setenv("OCR_TEXT_LAYER_MIN_CHARS", "0")
	if dpi, n := RasterSettingsFromEnv(); dpi != 200 || n != 0 {
		t.Fatalf("set = %d/%d", dpi, n)
	}
	t.Setenv("OCR_RASTER_DPI", "abc")
	t.Setenv("OCR_TEXT_LAYER_MIN_CHARS", "x")
	if dpi, n := RasterSettingsFromEnv(); dpi != 300 || n != 40 {
		t.Fatalf("garbage = %d/%d", dpi, n)
	}
}
