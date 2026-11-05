package infrastructure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"docarchive/internal/modules/ocr/application"
	"docarchive/internal/modules/ocr/domain"
)

var _ application.Rasterizer = (*Rasterizer)(nil)

// Rasterizer renders PDF/TIFF originals to per-page PNGs through the OCR
// service. Wire contract (deploy/compose/ocr/server.py, cmd/devmock):
//
//	POST {baseURL}/rasterize
//	  {"file_b64": "<base64 original>", "content_type": "application/pdf"|"image/tiff",
//	   "dpi": 300, "first_page": 1, "last_page": 4}
//	-> {"page_count": N, "dpi": 300,
//	    "pages": [{"page": 1, "png_b64": "<base64 png>", "width": W, "height": H,
//	               "text_layer": {"text": str, "chars": int,
//	                              "lines": [{"text": str, "bbox": [x,y,w,h]}]} | null}]}
//
// Page numbers are 1-based; last_page is clamped by the server to
// page_count. bboxes are in the pixel space of the returned PNG. 400/422 =
// corrupt or encrypted original (fatal); 5xx/429/timeout = retriable; 404/405
// = OCR image too old for this contract (retriable so a redeploy recovers).
type Rasterizer struct {
	baseURL string
	client  *http.Client
}

// NewRasterizer builds the /rasterize client (same base URL as the OCR
// engines: the Paddle service in prod, devmock in CI/dev).
func NewRasterizer(baseURL string, timeout time.Duration) *Rasterizer {
	return &Rasterizer{baseURL: strings.TrimRight(baseURL, "/"), client: &http.Client{Timeout: timeout}}
}

type rasterizeRequest struct {
	FileB64     string `json:"file_b64"`
	ContentType string `json:"content_type"`
	DPI         int    `json:"dpi"`
	FirstPage   int    `json:"first_page"`
	LastPage    int    `json:"last_page"`
}

type rasterizeLine struct {
	Text string `json:"text"`
	BBox [4]int `json:"bbox"`
}

type rasterizeTextLayer struct {
	Text  string          `json:"text"`
	Chars int             `json:"chars"`
	Lines []rasterizeLine `json:"lines"`
}

type rasterizePage struct {
	Page      int                 `json:"page"`
	PNGB64    string              `json:"png_b64"`
	Width     int                 `json:"width"`
	Height    int                 `json:"height"`
	TextLayer *rasterizeTextLayer `json:"text_layer"`
}

type rasterizeResponse struct {
	PageCount int             `json:"page_count"`
	DPI       int             `json:"dpi"`
	Pages     []rasterizePage `json:"pages"`
}

// rasterizeMaxBody bounds one response (rasterChunk pages of base64 PNG).
const rasterizeMaxBody = 256 << 20

// Rasterize implements application.Rasterizer.
func (r *Rasterizer) Rasterize(ctx context.Context, req domain.RasterizeRequest) (domain.RasterizeResult, error) {
	payload, err := json.Marshal(rasterizeRequest{
		FileB64:     base64.StdEncoding.EncodeToString(req.Data),
		ContentType: req.ContentType,
		DPI:         domain.ClampDPI(req.DPI),
		FirstPage:   req.FirstPage,
		LastPage:    req.LastPage,
	})
	if err != nil {
		return domain.RasterizeResult{}, domain.NewFatal("encode rasterize request", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/rasterize", bytes.NewReader(payload))
	if err != nil {
		return domain.RasterizeResult{}, domain.NewFatal("build rasterize POST", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(httpReq)
	if err != nil {
		return domain.RasterizeResult{}, domain.NewRetriable("rasterizer unreachable", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, rasterizeMaxBody))
	if err != nil {
		return domain.RasterizeResult{}, domain.NewRetriable("read rasterize body", err)
	}
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return domain.RasterizeResult{}, domain.NewRetriable(fmt.Sprintf("rasterize status %d", resp.StatusCode), nil)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return domain.RasterizeResult{}, domain.NewRetriable(
			fmt.Sprintf("rasterize status %d (OCR service lacks /rasterize?)", resp.StatusCode), nil)
	case resp.StatusCode != http.StatusOK:
		return domain.RasterizeResult{}, domain.NewFatal(fmt.Sprintf("rasterize status %d", resp.StatusCode), nil)
	}
	var out rasterizeResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.RasterizeResult{}, domain.NewRetriable("decode rasterize response", err)
	}
	res := domain.RasterizeResult{PageCount: out.PageCount, DPI: out.DPI, Pages: make([]domain.RasterPage, 0, len(out.Pages))}
	for _, p := range out.Pages {
		png, err := base64.StdEncoding.DecodeString(p.PNGB64)
		if err != nil {
			return domain.RasterizeResult{}, domain.NewRetriable(fmt.Sprintf("decode page %d png", p.Page), err)
		}
		rp := domain.RasterPage{PageNo: p.Page, PNG: png, Width: p.Width, Height: p.Height}
		if p.TextLayer != nil {
			tl := &domain.TextLayer{Text: p.TextLayer.Text, Lines: make([]domain.Line, 0, len(p.TextLayer.Lines))}
			for _, l := range p.TextLayer.Lines {
				tl.Lines = append(tl.Lines, domain.Line{Text: l.Text, BBox: l.BBox})
			}
			rp.TextLayer = tl
		}
		res.Pages = append(res.Pages, rp)
	}
	return res, nil
}

// RasterSettingsFromEnv reads the rasterisation knobs:
//
//	OCR_RASTER_DPI            render DPI (default 300, clamped 72..600)
//	OCR_TEXT_LAYER_MIN_CHARS  born-digital threshold in non-space chars per
//	                          page (default 40; 0 disables the shortcut)
//
// Kept here (not in platform/config) so the OCR module owns its knobs;
// move into config.OCR when that struct is next touched.
func RasterSettingsFromEnv() (dpi, minChars int) {
	dpi = envInt("OCR_RASTER_DPI", domain.DefaultRasterDPI)
	minChars = envInt("OCR_TEXT_LAYER_MIN_CHARS", domain.DefaultTextLayerMinLen)
	return domain.ClampDPI(dpi), minChars
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
