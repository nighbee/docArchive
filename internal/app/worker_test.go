// Queue kind coverage for the worker switch: every queue.Kind the worker
// dispatches must be distinct and non-empty so a typo can never silently
// route two pipelines to the same queue. Layer: Infrastructure (job queue),
// pure constants only — no Docker/DB.
package app

import (
	"testing"

	"docarchive/internal/platform/queue"
)

func TestWorkerQueueKinds_AllDistinct(t *testing.T) {
	kinds := []queue.Kind{
		queue.KindPreprocess,
		queue.KindOCR,
		queue.KindClassify,
		queue.KindExtract,
		queue.KindLinkCase,
		queue.KindExport,
		queue.KindRegistryImport,
	}
	seen := map[queue.Kind]bool{}
	for _, k := range kinds {
		if k == "" {
			t.Fatal("queue Kind must not be empty")
		}
		if seen[k] {
			t.Fatalf("duplicate queue Kind %q", k)
		}
		seen[k] = true
	}
	// Modes that runWorker switches on.
	modes := []Mode{ModeWorkerOCR, ModeWorkerLLM, ModeAPI, ModeScheduler, ModeMigrate, ModeAll}
	mseen := map[Mode]bool{}
	for _, m := range modes {
		if m == "" {
			t.Fatal("app Mode must not be empty")
		}
		if mseen[m] {
			t.Fatalf("duplicate app Mode %q", m)
		}
		mseen[m] = true
	}
	// The OCR and LLM workers handle disjoint kind sets: OCR handles
	// preprocess+ocr, LLM handles classify+extract+link_case+export.
	ocrKinds := map[queue.Kind]bool{queue.KindPreprocess: true, queue.KindOCR: true}
	llmKinds := map[queue.Kind]bool{
		queue.KindClassify: true, queue.KindExtract: true,
		queue.KindLinkCase: true, queue.KindExport: true,
	}
	for k := range ocrKinds {
		if llmKinds[k] {
			t.Fatalf("kind %q handled by both workers", k)
		}
	}
}
