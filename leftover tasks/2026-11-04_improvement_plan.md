# Improvement plan — speed and accuracy of the pipeline and the process (2026-11-04)

Companion to `2026-11-04_plan.md` (what is missing) and `2026-11-04_implementation_plan.md` (what was built). This file is about making what exists **faster and more accurate**. Update it as items land (tick the box, add a line to the log at the bottom).

**Honesty note.** No real OCR, LLM or document has been run through the system yet, so every gain below is a hypothesis with a stated way to measure it. Item **A0 (baseline)** comes first on purpose: without it we cannot tell which of these actually matter. Numbers marked "est." are order-of-magnitude guesses, not measurements.

Legend: `[ ]` open · `[~]` in progress · `[x]` done · **P0** correctness bug or prerequisite · **P1** big win · **P2** nice to have · Effort S ≤ 1 day, M ≈ 2–4 days, L > 1 week.

---

## 0. Findings from reading the code (2026-11-04)

These are what the plan below is built on. They are from reading the source, not from running it.

1. **PDFs probably cannot be OCR'd by the real engine (P0, likely bug).** `internal/modules/ocr/domain/types.go` `SplitPages` cuts a PDF at `/Type/Page` byte markers, which does not produce valid standalone PDFs, and `deploy/compose/ocr/server.py` only opens images (`Image.open(...)`); there is no PDF rasterisation (no pdf2image/poppler/PyMuPDF in the OCR image). The spec's main input is PDF scans.
2. **OCR handler ignores the per-page blobs (P0, likely bug).** `internal/modules/ocr/application/ocr_handler.go` downloads the *original* file once and sends that same `raw` to the engine for every page `n` (`ImageBytes: raw`). Preprocess already stored `pages/<doc>/<n>.png`, but OCR never reads it. For a multi-page file every page is recognised from the same bytes: wrong text per page, and N× the work.
3. **The OCR page pool uses the generic worker setting.** `NewOCRService(..., d.Cfg.Worker.Concurrency)` in `internal/app/worker.go`, not `OCR_CONCURRENCY`; the queue runner has its own separate concurrency, so the effective parallelism is the product of two knobs nobody tuned.
4. **Extraction is strictly sequential and double-round-trip.** `classify` (first 2 pages) and `extract` are two jobs, two LLM calls; `extract.go` loops over 8,000-char chunks one by one. Latency per document = classify + Σ chunks.
5. **Confidence is the model's own number.** `llmField.Confidence` comes straight from the LLM, is never calibrated, and routing uses its plain average (`routeDecision`). LLMs are typically over-confident; the 0.85/0.9 thresholds are therefore unvalidated.
6. **Grounding is exact-substring after normalisation.** `domain.QuoteGrounded` zeroes a field's confidence if the quote is not found verbatim. One OCR character error inside an otherwise correct quote sends a correct value to the review queue (hurts review rate), and a hallucinated value with a copied wrong quote can pass.
7. **No deterministic validation of values.** Only schema/enum checks (`checkFieldValue`). Nothing checks the Kazakhstan BIN checksum, date plausibility/ordering, case-number format, or consistency with the Excel registry.
8. **Queue polls every second per kind** (`Runner`, `WORKER_POLL_INTERVAL=1s`, one `Claim` at a time). Fine at 3,000 documents; wasteful and adds up to ~1 s latency per stage × 5 stages.
9. **No benchmark or accuracy harness has ever produced a number** (`eval/golden/v1` and `eval/reports` empty).
10. **Process:** CI quality gates are partial (≈ 35 files not gofmt-clean, integration tests only run if someone exports `DATABASE_URL`, no eval gate on prompt/model changes).

---

## A. Foundations (do first; everything else is measured against these)

- [ ] **A0. Benchmark + baseline harness (P0, M).** Add `cmd/bench` (or extend `evalrunner`) that runs N documents through the real pipeline and prints per-stage latency (p50/p95), pages/s, docs/hour, LLM tokens in/out, GPU/CPU use, plus field accuracy against labels. Use `cmd/synthdoc` for synthetic volume and the golden set for accuracy. Record the first report in `eval/reports/` and a "baseline" row in the log. *Measures:* every later item.
- [ ] **A1. Golden set v1 (P0, M + people).** 50 documents double-labelled per `eval/README.md` (already described). Slices: clean / noisy / stamps / Kazakh / multi-page / born-digital PDF. *Without this, accuracy work is guesswork.*
- [x] **A2. Per-stage metrics in Prometheus (P1, S).** Histograms for OCR s/page, LLM s/call, tokens, queue wait per kind, review rate, auto-approve rate; Grafana panel "pipeline funnel". Some queue metrics exist (`metrics_hooks.go`); add the missing ones.
- [x] **A3. Fix findings 1 and 2 before any tuning (P0, M).** Rasterise PDFs/TIFF pages to PNG at a fixed DPI inside the OCR service or in a preprocess step (PyMuPDF or `pdftoppm`), store real per-page PNGs, and make the OCR handler read `pages/<doc>/<n>.png`. Add a contract test that a 3-page fixture yields three *different* texts. *Measures:* correctness first, then pages/s.

---

## B. Speed

Order is by expected payoff per effort. Each item states how to measure it.

### B1. Skip OCR when the PDF already has a text layer (P1, S–M) — est. 10–100× on those files
- [x] Detect born-digital PDFs (extractable text above a per-page character threshold) and take the text and word boxes directly (PyMuPDF / `pdftotext -bbox`). Use OCR only for scanned pages or pages with too little text. Keep `engine: "pdf-text"` in `ocr/*.json` so provenance stays honest.
- *Measure:* share of archive files that are born-digital (count in A1 sample); pages/s before/after.

### B2. Right-size OCR parallelism and batching (P1, S)
- [x] Use `OCR_CONCURRENCY` for the page pool (finding 3), size the Paddle service workers to GPU memory, send pages in small batches to the engine when it supports it, and cap total in-flight pages across jobs (one semaphore per worker process, not per job).
- [ ] Lower DPI for classification-only needs; keep 300 DPI only for extraction pages (est. 1.5–2× on CPU).
- *Measure:* A0 pages/s at concurrency 1/2/4/8.

### B3. LLM throughput (P1, M) — est. 2–4× on GPU
- [ ] **vLLM prefix caching on** (same system prompt + schema on every call) and a fixed, stable prompt prefix: put the schema and instructions first, document text last.
- [ ] Match `LLM_CONCURRENCY` to vLLM's batch capacity (continuous batching rewards 8–32 concurrent requests, not 1–4).
- [ ] Quantised model (AWQ/FP8) and compare quality on the golden set; measure tokens/s.
- [ ] Set `max_tokens` from the schema size, request only the fields the document type needs (a "contract" does not need "outcome"), and keep `temperature: 0` (already set).
- [ ] Optional: speculative decoding / a small draft model if the engine supports it.
- *Measure:* docs/hour and p95 LLM latency; accuracy must not drop (golden set gate).

### B4. Fewer LLM round-trips (P1, M) — est. 30–45% fewer calls
- [x] For documents ≤ 1 chunk, **merge classify + extract into one call** (one prompt returns `doc_type` and fields). Keep the two-step path for long documents.
- [ ] Cheap rule-based pre-classifier (title/keywords from `field_hints.yaml`: «договор», «заявление», «заключение»); call the LLM only when the rule is not confident.
- [x] **Process chunks in parallel** (bounded, e.g. 4) instead of the sequential loop in `extract.go`; merge as today.
- [x] Smart chunking: split on page/paragraph boundaries rather than a fixed 8,000 chars with 500 overlap, and drop obviously irrelevant pages (blank, certificates, stamps-only) via OCR confidence/length filters.
- *Measure:* LLM calls per document, end-to-end latency per document.

### B5. Queue latency and pipeline flow (P2, S–M)
- [x] Replace fixed 1 s polling with PostgreSQL `LISTEN/NOTIFY` wake-ups plus a slow fallback poll; claim small batches (`LIMIT n`) per round-trip.
- [ ] Per-kind concurrency and priorities so cheap steps (preprocess, link_case) never wait behind GPU steps; backpressure so OCR does not outrun the LLM and pile up GBs of text.
- [ ] Revisit stuck-job timeouts in `internal/app/scheduler.go` once real per-stage times are known (5 min OCR / 3 min LLM are guesses).
- *Measure:* queue-wait histograms (A2).

### B6. Data and API path (P2, S)
- [ ] Check slow queries with `EXPLAIN` on real volume (3,000 docs × ~10 pages): `pages_fts_*` GIN indexes, case list/search filters, `/stats/summary` aggregates (materialised view or cached 60 s).
- [ ] Presigned URLs and page images: set cache headers, serve thumbnails for the review screen so the operator screen opens fast.
- [ ] Web: prefetch next review task while the operator works on the current one (target: zero visible wait between tasks).

---

## C. Accuracy

### C1. Make confidence mean something (P1, M)
- [x] **Calibrate** on the golden set: compare model confidence with correctness per field, fit a monotone mapping (isotonic/Platt), store it in `thresholds.yaml`, and use calibrated values for routing. Re-fit when the model or prompt changes.
- [x] **Per-field thresholds** instead of one global 0.85 (the outcome already has 0.9); choose them from the precision/recall curve to hit "auto-approved precision ≥ 98%" while minimising review rate.
- [ ] Combine signals rather than trusting one: LLM confidence, OCR line confidence under the quote, whether the value validates (C3), whether it agrees with the Excel registry, whether two passes agree (C4).
- *Measure:* precision of auto-approved fields; review rate; both at fixed recall of errors.

### C2. Tolerant, stricter-where-it-matters grounding (P1, S–M)
- [x] Replace exact substring with **fuzzy match** (normalised whitespace/hyphenation, Cyrillic/Latin confusables, Levenshtein ratio ≥ 0.9, report the matched span and its page). Fewer false rejections → lower review rate.
- [x] Also check that the **value is supported by the quote** (numbers, BIN and dates in `value` must appear in `quote` after normalisation). Closes the "wrong value, copied quote" hole.
- [x] Verify the quote lies on the claimed `page_no`; otherwise lower confidence.
- *Measure:* review rate, hallucination rate on the golden set (attack cases from TC-SEC-07).

### C3. Deterministic validators (P1, S)
- [x] **BIN/IIN**: 12 digits + control-digit algorithm; reject or flag mismatches (OCR often confuses 0/O, 1/l).
- [x] **Dates**: parse RU/KZ formats, range 2019–today, `period_from ≤ period_to`, contract date ≤ filing date.
- [x] **Case number format** from real registry samples; **closed lists** for outcome/circumstance with synonym mapping («признан», «отказано» …).
- [x] **Cross-check with the Excel registry**: if applicant/number/date agree with the imported row, raise confidence; if they differ, flag a discrepancy (already stored, now surfaced in the review UI and the export).
- *Measure:* field accuracy per validator on the golden set.

### C4. Second opinion only where it pays (P1, M)
- [ ] **Targeted re-ask**: for fields that failed grounding/validation, call the LLM again with only that field, the relevant page(s) and a stricter prompt (small, cheap).
- [ ] **Self-consistency on disputed fields**: two independent runs (different prompt order or temperature 0.3); disagree → review. Do not apply to every field (cost).
- [ ] **Few-shot examples** in the prompt drawn from the golden set per document type; operator corrections become the next examples (see C6).
- *Measure:* accuracy gain vs. extra tokens per document.

### C5. OCR quality (P1, M)
- [ ] **Image preprocessing** before OCR: deskew, denoise, adaptive binarisation, stamp/seal suppression (colour-channel filtering for red/blue stamps), 300 DPI normalisation. Compare engines on the golden "noisy/stamps" slice rather than trusting the options flags passed today (`deskew`/`denoise`).
- [ ] **Language handling:** detect language per page and pick the model (Russian vs. Kazakh; Tesseract `kaz` fallback exists) instead of one hint for all pages; evaluate Kazakh separately.
- [ ] **Layout awareness:** keep line/paragraph order and bboxes (already stored), send headings and table structure to the LLM as marked-up text so "contract №" and "date" fields are located in context.
- [ ] Re-OCR only low-confidence pages with the alternative engine rather than the whole document.
- *Measure:* character/word error rate per slice; downstream field accuracy.

### C6. Learn from operator corrections (P2, M)
- [ ] Log every correction as `(field, ocr text window, model value, corrected value, schema version)`; export weekly into a "corrections" eval set and propose few-shot candidates.
- [ ] Dashboard: top fields by correction rate, common confusions (e.g. outcome category), per-operator disagreement.
- [ ] **Sampled audit of auto-approved documents** (e.g. 5%) shown to operators blind; its error rate is the real "silent error" metric.

### C7. Prompt and model discipline (P2, S)
- [ ] Version prompts and schemas together (already in `configs/extraction-schemas/.../v1`); every change must pass the eval gate (D2).
- [ ] Compare ≥ 2 models on the same set (Qwen vs. Llama; KazLLM if available) with both accuracy and latency on one table.

---

## D. Process and engineering

- [x] **D1. CI that actually runs everything (P1, M).** One pipeline: `gofmt`/`golangci-lint` (format the ≈ 35 flagged files once, then enforce), `go test ./...`, integration tests with PostgreSQL/MinIO as CI services (so they stop silently skipping), web `tsc` + `vitest`, Playwright smoke against compose, `helm template`/`helm lint`, shell `bash -n`/shellcheck.
- [x] **D2. Eval gate on every prompt, schema, model or threshold change (P1, S–M).** `evalrunner` on the golden set in CI; fail if field accuracy drops > 1 pt or auto-approved precision drops below target. Publish the report as a build artifact.
- [x] **D3. Performance regression check (P2, S).** Nightly `cmd/bench` on synthetic documents with a stored baseline; alert on > 15% slowdown.
- [x] **D4. Review-screen throughput (P1, S–M).** Keyboard-only flow (approve/next/skip), batch approve for groups with all fields ≥ calibrated threshold plus a spot-check, jump to the exact bbox of the quote, show the registry value beside the extracted one. Measure operator seconds/document with the 20-document before/after test.
- [ ] **D5. Cheaper iteration (P2, S).** Cache OCR output per file hash so prompt/model experiments re-run only the LLM step; `evalrunner --from-ocr-cache`.
- [ ] **D6. Release safety (P2, S).** Schema/prompt versions pinned per batch; reprocess endpoint to re-run from `extract` after a prompt change without re-OCR (route exists, make it cheap via D5 cache).

---

## E. Suggested order and expected payoff

| Wave | Items | Why this order |
| --- | --- | --- |
| 1 (days) | A3 (PDF/page bugs), A2, D1 format+CI skeleton | Correctness first; without A3 nothing downstream is trustworthy |
| 2 (1–2 weeks, needs data) | A0, A1, then B1, B2, B3 | Baseline, then the cheapest big speedups |
| 3 (2–3 weeks) | C2, C3, C1, C5 | Biggest accuracy gains per effort; calibration needs the golden set |
| 4 | B4, C4, D2, D4 | Round-trip reduction and second opinions once the eval gate exists |
| 5 | B5, B6, C6, C7, D3, D5, D6 | Polish, learning loop, regression guards |

**Targets to set after the baseline** (do not commit to numbers before A0): end-to-end docs/hour on the target GPU (spec NFR: 3,000 documents ≤ 48 h), field accuracy ≥ 90% on key fields (spec), review rate ≤ 20% (spec), auto-approved precision ≥ 98% (proposed here, not in the spec), p95 operator time per review task.

## Risks
- Gains from B1 depend on how many archive files are born-digital; the Chamber's archive is described as "scans", so it may be small. Check in A1 before investing.
- Fuzzy grounding (C2) trades review rate for hallucination risk; the golden set's attack slice must gate it.
- Calibration (C1) is only as good as the golden set; a 50-document set gives wide confidence intervals for rare fields, so report intervals, not point values.
- Quantised models and merged prompts can shift accuracy; every speed change passes D2 before it ships.

## Log
| Date | Item | Change | Commit / PR |
| --- | --- | --- | --- |
| 2026-11-04 | — | Plan created from a read of the pipeline code (OCR, extraction, queue, config) | — |
| 2026-11-05 | A3, B1, B2, B4, B5, A2, C1 (lib+wiring), C2, C3, D1–D4 | Implemented by WP-A…WP-X, see `2026-11-05_detailed_tasks.md`. Not measured: every speed/accuracy gain still needs the A0 baseline and A1 golden set. Open from this plan: A0, A1, B3 (GPU tuning), B6, C4 (second opinion), C5 (image preprocessing quality), C6, C7, D5, D6, queue-wait metric | see git log |
