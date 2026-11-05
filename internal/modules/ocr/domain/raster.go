package domain

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
)

// EnginePDFText labels a page whose text came straight from the PDF's
// embedded text layer (born-digital page, OCR skipped). Provenance in
// ocr/{doc}.json and pages.ocr_lines keeps this label so it stays honest.
const EnginePDFText = "pdf-text"

// Rasterisation defaults. DPI 300 is the OCR sweet spot for A4 scans;
// 40 non-space characters per page is the "usable text layer" threshold
// (a page with only a stamp caption or page number is still OCR'd).
const (
	DefaultRasterDPI       = 300
	DefaultTextLayerMinLen = 40
	MinRasterDPI           = 72
	MaxRasterDPI           = 600
)

// NeedsRaster reports whether an original must be rendered to per-page PNGs
// by the OCR service before recognition (multi-page containers). PNG/JPEG
// originals are already a single raster page.
func NeedsRaster(contentType string) bool {
	return contentType == "application/pdf" || contentType == "image/tiff"
}

// CheckRasterSource is the cheap local sanity check for a PDF/TIFF original
// before it is sent to the rasteriser: non-empty and the right magic bytes.
// The page count is NOT derived here (see DetectPageCount for why).
func CheckRasterSource(contentType string, data []byte) error {
	switch contentType {
	case "application/pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return fmt.Errorf("missing %%PDF header: %w", ErrUnreadableFile)
		}
		return nil
	case "image/tiff":
		if !bytes.HasPrefix(data, []byte("II*\x00")) && !bytes.HasPrefix(data, []byte("MM\x00*")) {
			return fmt.Errorf("missing TIFF header: %w", ErrUnreadableFile)
		}
		return nil
	default:
		return fmt.Errorf("content type %q is not rasterised: %w", contentType, ErrUnreadableFile)
	}
}

// ClampDPI returns dpi bounded to [MinRasterDPI, MaxRasterDPI]; zero or
// negative means DefaultRasterDPI.
func ClampDPI(dpi int) int {
	switch {
	case dpi <= 0:
		return DefaultRasterDPI
	case dpi < MinRasterDPI:
		return MinRasterDPI
	case dpi > MaxRasterDPI:
		return MaxRasterDPI
	}
	return dpi
}

// RasterizeRequest asks the OCR service to render pages [FirstPage,
// LastPage] (1-based, inclusive) of a PDF/TIFF original to PNG.
type RasterizeRequest struct {
	Data        []byte
	ContentType string
	DPI         int
	FirstPage   int
	LastPage    int
}

// TextLayer is the embedded text of one PDF page, with line boxes in the
// pixel space of the rendered PNG ([x, y, w, h], same as OCR lines).
type TextLayer struct {
	Text  string
	Lines []Line
}

// Chars counts non-whitespace runes in the text layer.
func (t *TextLayer) Chars() int {
	if t == nil {
		return 0
	}
	n := 0
	for _, r := range t.Text {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// Usable reports whether the text layer is rich enough to skip OCR. A
// minChars <= 0 disables the shortcut (always OCR).
func (t *TextLayer) Usable(minChars int) bool {
	if t == nil || minChars <= 0 {
		return false
	}
	return t.Chars() >= minChars
}

// PageResult converts a usable text layer into the normalized OCR result
// (engine "pdf-text", confidence 1.0, language by heuristic).
func (t *TextLayer) PageResult() PageResult {
	lines := make([]Line, 0, len(t.Lines))
	for _, l := range t.Lines {
		l.Confidence = 1.0
		lines = append(lines, l)
	}
	if len(lines) == 0 { // text without boxes: keep the text, zero boxes
		for _, s := range strings.Split(t.Text, "\n") {
			if strings.TrimSpace(s) != "" {
				lines = append(lines, Line{Text: s, Confidence: 1.0})
			}
		}
	}
	return PageResult{Lines: lines, Confidence: 1.0, Lang: DetectLang(t.Text), Engine: EnginePDFText}
}

// RasterPage is one rendered page.
type RasterPage struct {
	PageNo    int
	PNG       []byte
	Width     int
	Height    int
	TextLayer *TextLayer // nil for TIFF/images and PDFs without text
}

// RasterizeResult is the rasteriser output for one requested page range.
// PageCount is the total number of pages in the original (not just the
// range), so the caller can loop until done.
type RasterizeResult struct {
	PageCount int
	DPI       int
	Pages     []RasterPage
}
