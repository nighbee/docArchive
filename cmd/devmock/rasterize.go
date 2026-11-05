package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"

	"docarchive/internal/modules/ocr/domain"
)

// rasterizeReq mirrors the OCR service POST /rasterize body
// (see internal/modules/ocr/infrastructure/rasterizer.go).
type rasterizeReq struct {
	FileB64     string `json:"file_b64"`
	ContentType string `json:"content_type"`
	DPI         int    `json:"dpi"`
	FirstPage   int    `json:"first_page"`
	LastPage    int    `json:"last_page"`
}

// handleRasterize fakes the page renderer: devmock has no PDF engine, so it
// counts pages locally and returns a tiny PNG per page whose pixels encode
// the page number (every page's bytes differ, like real renders). No text
// layer is returned, so the OCR path is exercised for every page.
func handleRasterize(w http.ResponseWriter, r *http.Request) {
	var req rasterizeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.FileB64)
	if err != nil || len(data) == 0 {
		http.Error(w, "bad file_b64", http.StatusBadRequest)
		return
	}
	var count int
	switch req.ContentType {
	case "application/pdf":
		n, err := domain.DetectPageCount("application/pdf", data)
		if err != nil {
			http.Error(w, "unreadable pdf", http.StatusBadRequest)
			return
		}
		count = n
	case "image/tiff", "image/png", "image/jpeg":
		count = 1
	default:
		http.Error(w, "unsupported content_type", http.StatusBadRequest)
		return
	}
	first, last := req.FirstPage, req.LastPage
	if first < 1 {
		first = 1
	}
	if last < first || last > count {
		last = count
	}
	if first > count {
		http.Error(w, "first_page out of range", http.StatusBadRequest)
		return
	}
	dpi := domain.ClampDPI(req.DPI)
	pages := make([]map[string]any, 0, last-first+1)
	for n := first; n <= last; n++ {
		pages = append(pages, map[string]any{
			"page":       n,
			"png_b64":    base64.StdEncoding.EncodeToString(pagePNG(n)),
			"width":      8,
			"height":     8,
			"text_layer": nil,
		})
	}
	writeJSON(w, map[string]any{"page_count": count, "dpi": dpi, "pages": pages})
}

// pagePNG returns an 8x8 grey PNG whose first row encodes n.
func pagePNG(n int) []byte {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for x := 0; x < 8; x++ {
		bit := (n >> x) & 1
		img.SetGray(x, 0, color.Gray{Y: uint8(bit * 255)})
	}
	img.SetGray(0, 7, color.Gray{Y: uint8(n % 256)})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
