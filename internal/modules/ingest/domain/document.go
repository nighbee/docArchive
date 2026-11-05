// Package domain holds the ingest entities, value objects and business rules:
// uploads, batches, file storage and assembling pages into documents.
// It must not import any other layer or infrastructure library.
package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// DocumentStatus is the pipeline state of a single document.
// State machine (plan §6.1):
//
//	uploaded -> ocr_done -> classified -> extracted -> {approved|in_review} -> indexed
//	any -> failed (after 5 attempts); failed -> uploaded (reprocess)
type DocumentStatus string

const (
	DocUploaded   DocumentStatus = "uploaded"
	DocOcrDone    DocumentStatus = "ocr_done"
	DocClassified DocumentStatus = "classified"
	DocExtracted  DocumentStatus = "extracted"
	DocInReview   DocumentStatus = "in_review"
	DocApproved   DocumentStatus = "approved"
	DocIndexed    DocumentStatus = "indexed"
	DocFailed     DocumentStatus = "failed"
)

// DocType is the classified document kind (openapi DocType).
type DocType string

const (
	DocTypeContract       DocType = "contract"
	DocTypeApplication    DocType = "application"
	DocTypeConclusion     DocType = "conclusion"
	DocTypeCorrespondence DocType = "correspondence"
	DocTypeOther          DocType = "other"
)

// ValidDocType reports whether d is a known DocType.
func ValidDocType(d string) bool {
	switch DocType(d) {
	case DocTypeContract, DocTypeApplication, DocTypeConclusion, DocTypeCorrespondence, DocTypeOther:
		return true
	default:
		return false
	}
}

// ValidDocumentStatus reports whether s is a known status.
func ValidDocumentStatus(s string) bool {
	switch DocumentStatus(s) {
	case DocUploaded, DocOcrDone, DocClassified, DocExtracted,
		DocInReview, DocApproved, DocIndexed, DocFailed:
		return true
	default:
		return false
	}
}

// Document is one file (or folder group) inside a batch.
type Document struct {
	ID          uuid.UUID
	BatchID     uuid.UUID
	CaseID      *uuid.UUID
	DocType     *DocType
	Status      DocumentStatus
	SHA256      string // lowercase hex, 64 chars
	Filename    string
	ContentType string
	SizeBytes   int64
	ObjectKey   string
	PageCount   *int
	Version     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// allowedTransitions is the forward pipeline plus failure edges.
// Terminal approved/in_review both converge to indexed; any state may go to
// failed; failed may return to uploaded via reprocess.
var allowedTransitions = map[DocumentStatus][]DocumentStatus{
	DocUploaded:   {DocOcrDone, DocFailed},
	DocOcrDone:    {DocClassified, DocFailed},
	DocClassified: {DocExtracted, DocFailed},
	DocExtracted:  {DocApproved, DocInReview, DocFailed},
	DocInReview:   {DocApproved, DocIndexed, DocFailed},
	DocApproved:   {DocIndexed, DocFailed},
	DocIndexed:    {DocFailed},
	DocFailed:     {DocUploaded},
}

// CanTransition reports whether from -> to is a legal pipeline move.
func CanTransition(from, to DocumentStatus) bool {
	if from == to {
		return false
	}
	for _, next := range allowedTransitions[from] {
		if next == to {
			return true
		}
	}
	return false
}

// TransitionTo moves d to the next state or returns an invalid-state error.
// Pure: no I/O, no clock.
func (d *Document) TransitionTo(to DocumentStatus) error {
	if !ValidDocumentStatus(string(to)) {
		return kernel.ValidationFailed("unknown document status",
			[]kernel.FieldError{{Field: "status", Code: "enum", Message: fmt.Sprintf("got %q", string(to))}})
	}
	if !CanTransition(d.Status, to) {
		return kernel.InvalidState(fmt.Sprintf("cannot transition document from %q to %q", d.Status, to))
	}
	d.Status = to
	return nil
}

// CanReprocessFrom reports whether fromStep is a legal reprocess origin.
func CanReprocessFrom(step string) bool {
	switch step {
	case "preprocess", "ocr", "classify", "extract":
		return true
	default:
		return false
	}
}

// ReprocessTarget maps a from_step to the document status the pipeline
// must reset to before re-enqueueing.
func ReprocessTarget(fromStep string) (DocumentStatus, error) {
	switch fromStep {
	case "preprocess":
		return DocUploaded, nil
	case "ocr":
		return DocUploaded, nil
	case "classify":
		return DocOcrDone, nil
	case "extract":
		return DocClassified, nil
	default:
		return "", kernel.ValidationFailed("unknown from_step",
			[]kernel.FieldError{{Field: "from_step", Code: "enum", Message: "preprocess|ocr|classify|extract"}})
	}
}

// OcrLine is one OCR text line with bbox + confidence (openapi DocumentPage).
type OcrLine struct {
	ID         string
	Text       string
	BBox       [4]int
	Confidence float64
}

// PageView is GET .../pages/{n} payload data (transport formats URLs).
type PageView struct {
	PageNo        int
	ImageKey      string
	Width         int
	Height        int
	OcrConfidence *float64
	Lines         []OcrLine
	Lang          string
}

// SanitizeFilename strips path separators, NUL/controls, trims to 200 runes;
// Cyrillic/emoji preserved (stored in metadata, ASCII-folded in keys by
// storage layer). Pure.
func SanitizeFilename(name string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' {
			return -1
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	clean = strings.TrimSpace(clean)
	if clean == "" || clean == "." || clean == ".." {
		return "upload.bin"
	}
	if len([]rune(clean)) > 200 {
		runes := []rune(clean)
		clean = string(runes[len(runes)-200:])
	}
	return clean
}
