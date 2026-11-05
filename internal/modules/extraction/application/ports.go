// Package application implements the extraction use cases and declares the ports (interfaces) it needs from infrastructure.
package application

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/modules/extraction/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// LLMClient is the OpenAI-compatible chat port. temperature 0,
// response_format json_object. Implemented in infrastructure.
type LLMClient interface {
	// Complete sends messages and returns the assistant content (raw JSON),
	// model label, and prompt/completion token counts.
	Complete(ctx context.Context, req ChatRequest) (content, model string, promptTokens, completionTokens int, err error)
}

// ChatRequest is one structured-output call. JSONSchema, when non-nil, is
// the schema of the REPLY (not the raw extraction schema): extract calls send
// the per-field wrapper schema built by extractResponseSchema, merged
// classify+extract calls the envelope from mergedResponseSchema. Servers that
// support schema-guided decoding (vLLM guided_json) constrain the output to
// it; json_object remains the fallback. Validation runs either way
// (validateChunk).
type ChatRequest struct {
	System     string
	User       string
	JSONSchema map[string]any
	SchemaID   *uuid.UUID // for dedup_key / cache attribution
}

// DocumentReader loads pipeline inputs for classify/extract.
type DocumentReader interface {
	// OCRText returns concatenated OCR text (limitPages 0 = all).
	OCRText(ctx context.Context, docID uuid.UUID) (string, error)
	// ActiveSchema returns the active extraction schema for hints/threshold.
	ActiveSchema(ctx context.Context) (Schema, error)
	// SchemaByID returns an explicit schema (reprocess with schema_id).
	SchemaByID(ctx context.Context, id uuid.UUID) (Schema, error)
}

// PageTextReader is an optional extension of DocumentReader: per-page OCR
// text in page order. When the reader implements it, extraction chunks on
// page boundaries, tells the model the page numbers and verifies that each
// quote lies on its claimed page_no. Readers without it keep working on the
// concatenated OCRText (page checks are then skipped).
type PageTextReader interface {
	OCRPages(ctx context.Context, docID uuid.UUID) ([]domain.PageText, error)
}

// Schema is the extraction schema snapshot the prompts are built from.
type Schema struct {
	ID                  uuid.UUID
	Name                string
	Version             int
	JSONSchema          map[string]any
	RequiredFields      []string
	FieldHints          map[string]string
	DocTypes            []string
	ConfidenceThreshold float64
}

// ExtractionStore persists classify + extract outcomes.
type ExtractionStore interface {
	SetDocType(ctx context.Context, q postgres.Querier, docID uuid.UUID, docType string, confidence float64) error
	SetStatus(ctx context.Context, q postgres.Querier, docID uuid.UUID, from, to string) error
	UpsertExtraction(ctx context.Context, q postgres.Querier, row ExtractionRow) error
	CreateReviewTask(ctx context.Context, q postgres.Querier, task ReviewTaskRow) error
}

// ExtractionRow is one extractions upsert.
type ExtractionRow struct {
	DocumentID        uuid.UUID
	SchemaID          uuid.UUID
	Fields            map[string]domain.FieldValue
	OverallConfidence float64
	Model             string
	Status            string // pending_review | approved | auto_approved | superseded
	AutoApproved      bool
	PromptTokens      int
	CompletionTokens  int
}

// ReviewTaskRow is one review_tasks insert.
type ReviewTaskRow struct {
	DocumentID   uuid.UUID
	ExtractionID uuid.UUID
	Reason       string // reason list joined: missing_field:<f> | low_confidence:<f>
	Confidence   float64
}

// CaseLinker attaches the document to a case (registry module owns SQL).
type CaseLinker interface {
	LinkCase(ctx context.Context, q postgres.Querier, docID uuid.UUID, fields map[string]domain.FieldValue) (caseID uuid.UUID, indexed bool, err error)
}

// RegistryKey identifies the registry (Excel import) case row an extraction
// is cross-checked against. Empty members are not used. The adapter matches
// on CaseNumber first, then on ApplicantBIN + ContractNo (a BIN alone is
// ambiguous: one applicant may file several cases).
type RegistryKey struct {
	CaseNumber   string
	ApplicantBIN string
	ContractNo   string
}

// RegistryLookup is the optional registry cross-check port (WP-X X.3). It
// returns the matched case as schema-shaped values (keys are extraction
// field names: case_number, applicant {name, bin}, counterparty, contract_no,
// contract_date, outcome, filed_at ...; dates ISO). found is false when no
// unambiguous case matches, or when the only evidence would be this
// document's own earlier extraction. A nil port disables the cross-check.
type RegistryLookup interface {
	LookupRegistry(ctx context.Context, docID uuid.UUID, key RegistryKey) (values map[string]any, found bool, err error)
}

// JobPayload is the shared worker payload for classify/extract jobs.
type JobPayload struct {
	DocumentID string     `json:"document_id"`
	SchemaID   *uuid.UUID `json:"schema_id,omitempty"`
	TraceID    string     `json:"trace_id,omitempty"`
}

// NextStep enqueues the follow-up job inside the commit transaction.
func NextStep(ctx context.Context, q postgres.Querier, kind queue.Kind, payload JobPayload, dedupKey string) error {
	return queue.Enqueue(ctx, q, kind, payload, dedupKey)
}
