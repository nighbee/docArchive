package application

import (
	"github.com/google/uuid"
)

// IdemKeyUUID derives a stable export id from the Idempotency-Key header
// when present (safe replay: same key -> same row), else a fresh UUID.
func (in CreateExportInput) IdemKeyUUID() uuid.UUID {
	if in.IdemKey != "" {
		if id, err := uuid.Parse(in.IdemKey); err == nil {
			return id
		}
	}
	return uuid.New()
}
