package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

type BatchStatus string

const (
	BatchOpen                BatchStatus = "open"
	BatchProcessing          BatchStatus = "processing"
	BatchCompleted           BatchStatus = "completed"
	BatchCompletedWithErrors BatchStatus = "completed_with_errors"
)

// Grouping says how uploaded files become documents.
type Grouping string

const (
	GroupOneFileOneDoc Grouping = "one_file_one_doc"
	GroupByFolder      Grouping = "by_folder" // pages from one folder = one document
)

const maxBatchName = 200

// Batch is one upload session; documents belong to exactly one batch.
type Batch struct {
	ID        uuid.UUID
	Name      string
	Status    BatchStatus
	Grouping  Grouping
	Tags      []string
	SchemaID  *uuid.UUID // nil = the active extraction schema at creation time
	CreatedBy *uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewBatch validates input and returns an open batch.
func NewBatch(name string, grouping Grouping, tags []string, schemaID, createdBy *uuid.UUID) (*Batch, error) {
	name = strings.TrimSpace(name)
	var errs []kernel.FieldError
	if name == "" || utf8.RuneCountInString(name) > maxBatchName {
		errs = append(errs, kernel.FieldError{Field: "name", Code: "length", Message: "1–200 characters"})
	}
	if grouping == "" {
		grouping = GroupOneFileOneDoc
	}
	if grouping != GroupOneFileOneDoc && grouping != GroupByFolder {
		errs = append(errs, kernel.FieldError{Field: "grouping", Code: "enum", Message: "one_file_one_doc | by_folder"})
	}
	if len(errs) > 0 {
		return nil, &kernel.ValidationError{Detail: "invalid batch", Fields: errs}
	}
	if tags == nil {
		tags = []string{}
	}
	return &Batch{
		ID:        uuid.New(),
		Name:      name,
		Status:    BatchOpen,
		Grouping:  grouping,
		Tags:      tags,
		SchemaID:  schemaID,
		CreatedBy: createdBy,
	}, nil
}

// CanAcceptUploads reports whether new files may still be added.
func (b *Batch) CanAcceptUploads() bool { return b.Status == BatchOpen }

// Close moves an open batch into processing (uploads/complete close_batch).
func (b *Batch) Close() error {
	if b.Status != BatchOpen {
		return &kernel.ValidationError{Detail: "batch is not open", Fields: []kernel.FieldError{{Field: "status", Code: "invalid_state", Message: string(b.Status)}}}
	}
	b.Status = BatchProcessing
	return nil
}
