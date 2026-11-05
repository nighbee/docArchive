// Package domain holds the ocr entities, value objects and business rules: image preprocessing and text recognition through the OCR engine. It must not import any other layer or infrastructure library.
package domain

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	// Blank image-format imports register decoders with image.DecodeConfig
	// (used by DetectPageCount); they have no other references by design.
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// ErrUnreadableFile marks a corrupt or empty source: the document goes to
// `failed` without retry burn. The application layer maps it to a fatal job
// outcome (see backend plan §8.3, TC-EDGE-01).
var ErrUnreadableFile = errors.New("unreadable_file")

// Line is one recognized text line with its bounding box.
type Line struct {
	BBox       [4]int
	Text       string
	Confidence float64
}

// PageResult is the normalized output of any OCR engine.
type PageResult struct {
	Lines      []Line
	Confidence float64 // mean over lines; 1.0 for a blank page
	Lang       string  // "rus" | "kaz" (engine label, heuristic fallback)
	Engine     string  // "devmock" | "paddle" | "tesseract*" | "pdf-text"
}

// MeanConfidence averages line confidences. A blank page keeps Confidence.
func (p PageResult) MeanConfidence() float64 {
	if len(p.Lines) == 0 {
		return p.Confidence
	}
	sum := 0.0
	for _, l := range p.Lines {
		sum += l.Confidence
	}
	return sum / float64(len(p.Lines))
}

// RecognizeRequest is the engine input for ONE page. ImageBytes is always a
// single-page raster image (the per-page PNG written by preprocess, or the
// original upload when it is itself a single PNG/JPEG); it is never a
// multi-page original. PageNo is informational (1-based) for engines/logs.
type RecognizeRequest struct {
	ImageBytes []byte
	LangHint   string
	DPI        int
	PageNo     int
}

// EngineError is a structured OCR failure. Component is always "ocr";
// Retriable (5xx/timeout) jobs go through queue backoff, Fatal (4xx/contract)
// jobs mark the document failed without retry burn.
type EngineError struct {
	Component string
	Detail    string
	Retriable bool
	Fatal     bool
	Err       error
}

func (e *EngineError) Error() string {
	if e.Detail != "" {
		return "ocr: " + e.Detail
	}
	if e.Err != nil {
		return "ocr: " + e.Err.Error()
	}
	return "ocr: engine error"
}

func (e *EngineError) Unwrap() error { return e.Err }

// NewRetriable builds a transient engine failure (5xx, timeout, 429).
func NewRetriable(detail string, err error) *EngineError {
	return &EngineError{Component: "ocr", Detail: detail, Retriable: true, Err: err}
}

// NewFatal builds a permanent engine failure (4xx, contract mismatch).
func NewFatal(detail string, err error) *EngineError {
	return &EngineError{Component: "ocr", Detail: detail, Fatal: true, Err: err}
}

// IsRetriable reports whether err is a transient OCR failure.
func IsRetriable(err error) bool {
	var ee *EngineError
	if errors.As(err, &ee) {
		return ee.Retriable
	}
	return false
}

// IsFatal reports whether err is a permanent OCR failure.
func IsFatal(err error) bool {
	if errors.Is(err, ErrUnreadableFile) {
		return true
	}
	var ee *EngineError
	if errors.As(err, &ee) {
		return ee.Fatal
	}
	return false
}

// DetectPageCount returns a cheap, local page count for an uploaded original.
// Images count as 1 page (validated via stdlib decode), PDFs count /Type /Page
// entries, TIFF is trusted as 1 page (stdlib cannot decode it). Corrupt input
// yields ErrUnreadableFile. The authoritative count for PDF/TIFF comes from
// the OCR service's /rasterize call (PDFs with compressed object streams hide
// their /Type /Page markers); this function is only the pre-check and the
// legacy (no page manifest) path.
func DetectPageCount(contentType string, data []byte) (int, error) {
	switch contentType {
	case "image/jpeg", "image/png":
		if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
			return 0, fmt.Errorf("decode image: %w: %w", err, ErrUnreadableFile)
		}
		return 1, nil
	case "image/tiff":
		if len(data) == 0 {
			return 0, fmt.Errorf("empty tiff: %w", ErrUnreadableFile)
		}
		return 1, nil
	case "application/pdf":
		return countPDFPages(data)
	default:
		return 0, fmt.Errorf("unsupported content type %q: %w", contentType, ErrUnreadableFile)
	}
}

func countPDFPages(data []byte) (int, error) {
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return 0, fmt.Errorf("missing %%PDF header: %w", ErrUnreadableFile)
	}
	// "/Type/Pages" (parent node) contains "/Type/Page" as a prefix, so
	// subtract parent hits from total hits, in both spellings.
	total := bytes.Count(data, []byte("/Type/Page")) + bytes.Count(data, []byte("/Type /Page"))
	parents := bytes.Count(data, []byte("/Type/Pages")) + bytes.Count(data, []byte("/Type /Pages"))
	n := total - parents
	if n <= 0 {
		return 0, fmt.Errorf("0-page pdf: %w", ErrUnreadableFile)
	}
	return n, nil
}

// kazakhRunes marks Kazakh-specific letters absent from Russian.
const kazakhRunes = "қғңөұүіәһ"

// DetectLang returns "kaz" when Kazakh-specific letters are present,
// "rus" otherwise. The engine label wins when non-empty; this is the fallback.
func DetectLang(text string) string {
	lower := strings.ToLower(text)
	for _, r := range kazakhRunes {
		if strings.ContainsRune(lower, r) {
			return "kaz"
		}
	}
	return "rus"
}
