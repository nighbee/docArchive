// Package application tests the OCR/preprocess payload validation paths
// (no OCR engines, no storage). RecognizeWithFallback is covered in
// recognize_test.go; this file covers the handler entry guards that run
// before any I/O: malformed payloads and document IDs.
package application

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/platform/queue"
)

func badJob(payload string) queue.Job {
	return queue.Job{ID: 1, Kind: queue.KindPreprocess, Payload: json.RawMessage(payload)}
}

func TestPreprocessPayloadValidation(t *testing.T) {
	ctx := context.Background()
	// Nil stores: validation fails before any store access, so nil is safe.
	svc := NewPreprocessService(nil, nil, nil)
	tests := []struct {
		name    string
		payload string
		code    kernel.ErrorCode
	}{
		{name: "invalid json", payload: `{bad`, code: kernel.CodeBadRequest},
		{name: "bad uuid", payload: `{"document_id":"not-a-uuid"}`, code: kernel.CodeBadRequest},
		{name: "empty document id", payload: `{}`, code: kernel.CodeBadRequest},
		{name: "missing field", payload: `{"trace_id":"t"}`, code: kernel.CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Handle(ctx, badJob(tt.payload)); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

func TestOCRHandlerPayloadValidation(t *testing.T) {
	ctx := context.Background()
	svc := NewOCRService(nil, nil, nil, nil, nil, 1)
	tests := []struct {
		name    string
		payload string
		code    kernel.ErrorCode
	}{
		{name: "invalid json", payload: `{bad`, code: kernel.CodeBadRequest},
		{name: "bad uuid", payload: `{"document_id":"not-a-uuid"}`, code: kernel.CodeBadRequest},
		{name: "empty document id", payload: `{}`, code: kernel.CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Handle(ctx, queue.Job{ID: 2, Kind: queue.KindOCR, Payload: json.RawMessage(tt.payload)}); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

func TestOCRServiceWorkerFloor(t *testing.T) {
	// workers < 1 must be floored to 1 so the semaphore never deadlocks.
	svc := NewOCRService(nil, nil, nil, nil, nil, 0)
	if svc.workers != 1 {
		t.Fatalf("workers = %d, want 1", svc.workers)
	}
	svc = NewOCRService(nil, nil, nil, nil, nil, 4)
	if svc.workers != 4 {
		t.Fatalf("workers = %d, want 4", svc.workers)
	}
}

func TestPreprocessJobPayloadRoundtrip(t *testing.T) {
	id := uuid.New()
	body, err := json.Marshal(JobPayload{DocumentID: id.String(), TraceID: "tr-1"})
	if err != nil {
		t.Fatal(err)
	}
	var got JobPayload
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.DocumentID != id.String() || got.TraceID != "tr-1" {
		t.Fatalf("roundtrip = %+v", got)
	}
}
