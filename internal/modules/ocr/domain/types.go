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
	Engine     string  // "devmock" | "paddle" | "tesseract"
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

// RecognizeRequest is the engine input.
type RecognizeRequest struct {
	ImageBytes []byte
	LangHint   string
	DPI        int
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

// DetectPageCount returns the page count for an uploaded original.
// MVP honesty (no poppler in CI): images count as 1 page (validated via
// stdlib decode), PDFs count /Type /Page entries, TIFF is trusted as 1 page
// (stdlib cannot decode it). Corrupt input yields ErrUnreadableFile.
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

// SplitPages slices an original into per-page byte blobs for page-scoped OCR
// input and stable pages/{doc}/{n} keys. No external renderer (distroless):
//   - image/jpeg/png: single page, raw bytes.
//   - image/tiff: split on IFD magic (II*\0 / MM\0*) when present, else 1 page.
//   - application/pdf: split the content stream on "/Type /Page" object
//     markers; each blob is the raw range for that page (the OCR service
//     renders internally). Falls back to whole-file blob when markers are few.
// Blobs never overlap; len(blobs) <= pageCount (caller pads with raw).
func SplitPages(contentType string, data []byte, pageCount int) [][]byte {
	if pageCount <= 1 || len(data) == 0 {
		return [][]byte{data}
	}
	switch contentType {
	case "application/pdf":
		return splitPDF(data, pageCount)
	case "image/tiff":
		return splitTIFF(data, pageCount)
	default:
		out := make([][]byte, 0, pageCount)
		for i := 0; i < pageCount; i++ {
			out = append(out, data)
		}
		return out
	}
}

func splitPDF(data []byte, pageCount int) [][]byte {
	markers := findAll(data, []byte("/Type/Page"))
	if len(markers) < 2 {
		markers = findAll(data, []byte("/Type /Page"))
	}
	if len(markers) < pageCount {
		out := make([][]byte, 0, pageCount)
		for i := 0; i < pageCount; i++ {
			out = append(out, data)
		}
		return out
	}
	// First pageCount-1 blobs end at the next marker; last blob runs to EOF.
	out := make([][]byte, 0, pageCount)
	start := 0
	for i := 0; i < pageCount-1 && i < len(markers); i++ {
		end := markers[i+1]
		if end > start {
			out = append(out, data[start:end])
			start = end
		}
	}
	out = append(out, data[start:])
	for len(out) < pageCount {
		out = append(out, data)
	}
	return out[:pageCount]
}

func splitTIFF(data []byte, pageCount int) [][]byte {
	marks := [][]byte{{'I', 'I', 42, 0}, {'M', 'M', 0, 42}}
	var cuts []int
	for _, m := range marks {
		for _, at := range findAll(data, m) {
			if at != 0 { // offset 0 is the file header, not a new frame
				cuts = append(cuts, at)
			}
		}
	}
	if len(cuts)+1 < pageCount {
		out := make([][]byte, 0, pageCount)
		for i := 0; i < pageCount; i++ {
			out = append(out, data)
		}
		return out
	}
	// Sort cuts (insertion sort; tiny n) and slice.
	for i := 1; i < len(cuts); i++ {
		for j := i; j > 0 && cuts[j] < cuts[j-1]; j-- {
			cuts[j], cuts[j-1] = cuts[j-1], cuts[j]
		}
	}
	out := [][]byte{}
	start := 0
	for i := 0; i < pageCount-1 && i < len(cuts); i++ {
		out = append(out, data[start:cuts[i]])
		start = cuts[i]
	}
	out = append(out, data[start:])
	for len(out) < pageCount {
		out = append(out, data)
	}
	return out[:pageCount]
}

func findAll(data, sep []byte) []int {
	var out []int
	for i := 0; ; {
		j := bytes.Index(data[i:], sep)
		if j < 0 {
			return out
		}
		// Skip "/Type/Pages" parent nodes: require the byte after "/Type/Page"
		// to NOT continue as "s" (parent) — check both spellings' tail.
		abs := i + j
		after := abs + len(sep)
		if after < len(data) && data[after] == 's' {
			i = abs + 1
			continue
		}
		out = append(out, abs)
		i = abs + 1
	}
}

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
