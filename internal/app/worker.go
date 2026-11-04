package app

import (
	"context"
	"strings"
	"time"

	"docarchive/internal/modules/extraction/application"
	extractioninfra "docarchive/internal/modules/extraction/infrastructure"
	ingestjobs "docarchive/internal/modules/ingest/transport/jobs"
	ocrapp "docarchive/internal/modules/ocr/application"
	ocrinfra "docarchive/internal/modules/ocr/infrastructure"
	"docarchive/internal/modules/registry"
	registryinfra "docarchive/internal/modules/registry/infrastructure"
	auditmod "docarchive/internal/modules/audit"
	"docarchive/internal/platform/queue"
)

func runWorker(ctx context.Context, d Deps, mode Mode) error {
	concurrency := d.Cfg.Worker.ConcurrencyFor("default")
	switch mode {
	case ModeWorkerOCR:
		concurrency = d.Cfg.Worker.ConcurrencyFor("ocr")
	case ModeWorkerLLM:
		concurrency = d.Cfg.Worker.ConcurrencyFor("llm")
	}
	r := queue.NewRunner(d.Pool, d.Queue, d.Log.With("mode", mode), concurrency, d.Cfg.Worker.PollInterval)

	// B4: export jobs run on the LLM worker (shared pool until B3 lands its
	// own classify/extract/link handlers).
	// The worker mounts the audit module too: export.request/complete rows
	// are written in the same transactions as the API path (plan 2.10).
	auditSvc := auditmod.New(d.Pool).Service
	reg := registry.New(registry.Deps{
		Pool: d.Pool, Audit: registryAudit{write: auditSvc.Write},
		Queue: exportEnqueuer{pool: d.Pool, queue: d.Queue},
		Store: objectStore{client: d.Storage},
	})

	// Shared adapters for both OCR and extraction workers.
	ocrDocs := ocrinfra.NewDocumentRepository(d.Pool)
	ocrPages := ocrinfra.NewPageRepository(d.Pool)
	ocrObjs := ocrObjectStore{client: d.Storage}
	extRepo := extractioninfra.NewRepository(d.Pool)
	llm := extractioninfra.NewClient(d.Cfg.LLM.BaseURL, d.Cfg.LLM.Model, d.Cfg.LLM.APIKey, d.Cfg.LLM.Timeout)

	switch mode {
	case ModeWorkerOCR:
		pre := ocrapp.NewPreprocessService(ocrDocs, ocrPages, ocrObjs)
		r.Handle(queue.KindPreprocess, pre.Handle)
		primary := selectOCRPrimary(d.Cfg.OCR.Backend, d.Cfg.OCR.BaseURL, d.Cfg.OCR.Timeout)
		fallback := ocrinfra.NewTesseract(d.Cfg.OCR.BaseURL, d.Cfg.OCR.Timeout)
		ocrSvc := ocrapp.NewOCRService(ocrDocs, ocrPages, ocrObjs, primary, fallback, d.Cfg.Worker.Concurrency)
		r.Handle(queue.KindOCR, ocrSvc.Handle)
	case ModeWorkerLLM:
		classify := application.NewClassifyService(extRepo, llm, extRepo)
		r.Handle(queue.KindClassify, classify.Handle)
		extract := application.NewExtractService(extRepo, llm, extRepo, linkCaseAdapter{}, d.Cfg.Review.ConfidenceThreshold)
		r.Handle(queue.KindExtract, extract.Handle)
		r.Handle(queue.KindLinkCase, linkCaseAdapter{}.Handle)
		r.Handle(queue.KindExport, reg.ExportJobHandler().HandleExport)
		regImport := ingestjobs.NewHandler(ocrObjectStoreAsGet(d.Storage), registryCaseUpserter{repo: registryinfra.NewCaseRepository(d.Pool)})
		r.Handle(queue.KindRegistryImport, regImport.Handle)
	}
	return r.Run(ctx)
}

// selectOCRPrimary picks the OCR primary backend from the explicit
// OCR_BACKEND setting ("paddle" default, "devmock" for CI/dev). The old
// URL-sniffing heuristic (8090/devmock in OCR_BASE_URL) is gone: the URL
// and the backend are independent choices. The fallback is always
// Tesseract (wired by the caller).
func selectOCRPrimary(backend, baseURL string, timeout time.Duration) ocrapp.Recognizer {
	if strings.EqualFold(strings.TrimSpace(backend), "devmock") {
		return ocrinfra.NewDevMock(baseURL, timeout)
	}
	return ocrinfra.NewPaddle(baseURL, timeout)
}
