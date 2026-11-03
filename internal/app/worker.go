package app

import (
	"context"

	"docarchive/internal/modules/extraction/application"
	extractioninfra "docarchive/internal/modules/extraction/infrastructure"
	ocrapp "docarchive/internal/modules/ocr/application"
	ocrinfra "docarchive/internal/modules/ocr/infrastructure"
	"docarchive/internal/modules/registry"
	"docarchive/internal/platform/queue"
)

func runWorker(ctx context.Context, d Deps, mode Mode) error {
	r := queue.NewRunner(d.Pool, d.Queue, d.Log.With("mode", mode), d.Cfg.Worker.Concurrency, d.Cfg.Worker.PollInterval)

	// B4: export jobs run on the LLM worker (shared pool until B3 lands its
	// own classify/extract/link handlers).
	reg := registry.New(registry.Deps{
		Pool: d.Pool, Audit: nil,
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
		primary := ocrinfra.NewDevMock(d.Cfg.OCR.BaseURL, d.Cfg.OCR.Timeout)
		fallback := ocrinfra.NewTesseract(d.Cfg.OCR.BaseURL, d.Cfg.OCR.Timeout)
		ocrSvc := ocrapp.NewOCRService(ocrDocs, ocrPages, ocrObjs, primary, fallback, d.Cfg.Worker.Concurrency)
		r.Handle(queue.KindOCR, ocrSvc.Handle)
	case ModeWorkerLLM:
		classify := application.NewClassifyService(extRepo, llm, extRepo)
		r.Handle(queue.KindClassify, classify.Handle)
		extract := application.NewExtractService(extRepo, llm, extRepo, linkCaseAdapter{pool: d.Pool}, d.Cfg.Review.ConfidenceThreshold)
		r.Handle(queue.KindExtract, extract.Handle)
		r.Handle(queue.KindLinkCase, linkCaseStub)
		r.Handle(queue.KindExport, reg.ExportJobHandler().HandleExport)
	}
	return r.Run(ctx)
}
