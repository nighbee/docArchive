package application

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"docarchive/internal/modules/ocr/domain"
)

// Page manifest: preprocess writes pages/{doc}/manifest.json next to the
// per-page PNGs; the OCR handler reads it to learn the page list, the
// render DPI and which pages carry a usable PDF text layer (born-digital
// pages skip OCR). A missing/unreadable manifest means the document was
// preprocessed before the manifest existed: the OCR handler then falls back
// to the per-page blobs pages/{doc}/{n}.png (never the whole original for
// a multi-page file).
const manifestVersion = 1

// Manifest sources.
const (
	sourceRaster   = "raster"   // rendered by the OCR service (PDF/TIFF)
	sourceOriginal = "original" // single PNG/JPEG upload stored as page 1
)

type pageManifest struct {
	Version int            `json:"version"`
	DPI     int            `json:"dpi"`
	Source  string         `json:"source"`
	Pages   []manifestPage `json:"pages"`
}

type manifestPage struct {
	PageNo   int    `json:"page_no"`
	ImageKey string `json:"image_key"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	// TextChars is the non-space character count of the PDF text layer
	// (0 for scans/images); kept for metrics even when below threshold.
	TextChars int `json:"text_chars"`
	// TextLayer is present only when the layer passed the preprocess
	// threshold; the OCR handler then skips recognition for this page.
	TextLayer *manifestText `json:"text_layer,omitempty"`
}

type manifestText struct {
	Text  string         `json:"text"`
	Lines []manifestLine `json:"lines"`
}

type manifestLine struct {
	Text string `json:"text"`
	BBox [4]int `json:"bbox"`
}

func manifestKey(docID uuid.UUID) string {
	return fmt.Sprintf("pages/%s/manifest.json", docID)
}

func pageImageKey(docID uuid.UUID, n int) string {
	return fmt.Sprintf("pages/%s/%d.png", docID, n)
}

func toManifestText(t *domain.TextLayer) *manifestText {
	if t == nil {
		return nil
	}
	out := &manifestText{Text: t.Text, Lines: make([]manifestLine, 0, len(t.Lines))}
	for _, l := range t.Lines {
		out.Lines = append(out.Lines, manifestLine{Text: l.Text, BBox: l.BBox})
	}
	return out
}

func (m *manifestText) toDomain() *domain.TextLayer {
	if m == nil {
		return nil
	}
	out := &domain.TextLayer{Text: m.Text, Lines: make([]domain.Line, 0, len(m.Lines))}
	for _, l := range m.Lines {
		out.Lines = append(out.Lines, domain.Line{Text: l.Text, BBox: l.BBox})
	}
	return out
}

// loadManifest returns the manifest, or ok=false when it is missing or
// unreadable (legacy document).
func loadManifest(ctx context.Context, objs ObjectStore, docID uuid.UUID) (pageManifest, bool) {
	raw, err := objs.Get(ctx, manifestKey(docID))
	if err != nil || len(raw) == 0 {
		return pageManifest{}, false
	}
	var m pageManifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Version != manifestVersion {
		return pageManifest{}, false
	}
	return m, true
}
