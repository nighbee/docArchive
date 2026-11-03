// Package jobs holds the registry background handlers: the export job that
// streams the filtered cases query to xlsx/csv and uploads to MinIO.
package jobs

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"docarchive/internal/modules/registry/application"
	"docarchive/internal/platform/queue"
)

// Handler runs queue.KindExport jobs.
type Handler struct {
	exports *application.ExportService
}

// NewHandler builds the job handler.
func NewHandler(exports *application.ExportService) *Handler {
	return &Handler{exports: exports}
}

// HandleExport streams the export to object storage and marks it done.
func (h *Handler) HandleExport(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var payload struct {
		ExportID string `json:"export_id"`
	}
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(payload.ExportID)
	if err != nil {
		return nil, err
	}
	if err := h.exports.RunExport(ctx, id); err != nil {
		return nil, err
	}
	return nil, nil
}
