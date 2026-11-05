package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"docarchive/internal/modules/ocr/domain"
	ocrinfra "docarchive/internal/modules/ocr/infrastructure"
)

// TestRasterizeContractWithGoClient drives devmock /rasterize through the
// real Go client, so the CI stand-in and the client agree on the wire shape.
func TestRasterizeContractWithGoClient(t *testing.T) {
	srv := httptest.NewServer(newMux("", defaultExtraction, false))
	defer srv.Close()
	r := ocrinfra.NewRasterizer(srv.URL, 10*time.Second)
	pdf := []byte("%PDF-1.4\n1 0 obj <</Type/Pages>> endobj\n2 0 obj <</Type/Page>> endobj\n3 0 obj <</Type/Page>> endobj\n4 0 obj <</Type/Page>> endobj\n")

	res, err := r.Rasterize(context.Background(), domain.RasterizeRequest{
		Data: pdf, ContentType: "application/pdf", DPI: 300, FirstPage: 1, LastPage: 8,
	})
	if err != nil {
		t.Fatalf("Rasterize: %v", err)
	}
	if res.PageCount != 3 || len(res.Pages) != 3 || res.DPI != 300 {
		t.Fatalf("got count=%d pages=%d dpi=%d, want 3/3/300", res.PageCount, len(res.Pages), res.DPI)
	}
	for i, p := range res.Pages {
		if p.PageNo != i+1 || !bytes.HasPrefix(p.PNG, []byte("\x89PNG")) || p.TextLayer != nil {
			t.Fatalf("page %d: no=%d png=%v text=%v", i, p.PageNo, bytes.HasPrefix(p.PNG, []byte("\x89PNG")), p.TextLayer)
		}
		for j := 0; j < i; j++ {
			if bytes.Equal(p.PNG, res.Pages[j].PNG) {
				t.Fatalf("pages %d and %d have identical bytes", j+1, i+1)
			}
		}
	}

	// A range request returns only that range, numbered absolutely.
	res, err = r.Rasterize(context.Background(), domain.RasterizeRequest{
		Data: pdf, ContentType: "application/pdf", FirstPage: 2, LastPage: 2,
	})
	if err != nil || len(res.Pages) != 1 || res.Pages[0].PageNo != 2 {
		t.Fatalf("range: err=%v pages=%+v", err, res.Pages)
	}
}

func TestRasterizeErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("corrupt pdf is fatal", func(t *testing.T) {
		srv := httptest.NewServer(newMux("", defaultExtraction, false))
		defer srv.Close()
		_, err := ocrinfra.NewRasterizer(srv.URL, 10*time.Second).Rasterize(ctx, domain.RasterizeRequest{
			Data: []byte("%PDF-1.4 no pages"), ContentType: "application/pdf", FirstPage: 1, LastPage: 1,
		})
		if !domain.IsFatal(err) {
			t.Fatalf("want fatal, got %v", err)
		}
	})
	t.Run("injected 500 is retriable", func(t *testing.T) {
		srv := httptest.NewServer(newMux("raster500", defaultExtraction, false))
		defer srv.Close()
		_, err := ocrinfra.NewRasterizer(srv.URL, 10*time.Second).Rasterize(ctx, domain.RasterizeRequest{
			Data: []byte("%PDF-1.4 /Type/Page"), ContentType: "application/pdf", FirstPage: 1, LastPage: 1,
		})
		var ee *domain.EngineError
		if !domain.IsRetriable(err) || !errors.As(err, &ee) {
			t.Fatalf("want retriable engine error, got %v", err)
		}
	})
}
