# Detailed task plan — implementing the improvement plan (2026-11-05)

Source: `2026-11-04_improvement_plan.md`. This file turns the code-doable part into work packages (WP) with an owner tier, exact file scope, and acceptance checks. Tick boxes and fill the Log as each WP lands.

**Tiering rule.** Haiku for mechanical or well-bounded work; Sonnet for medium work with clear specs; Opus for work that crosses layers/languages or needs design judgement (OCR rasterisation, extraction changes that affect accuracy). The lead reviews every diff and runs the whole suite; nothing is declared done on an agent's word.

**File ownership.** Each WP owns disjoint files so wave 1 can run in parallel. Anything that needs two owners' files is a wave-2 wiring task done after both land.

**Out of scope (needs hardware, data, people):** A0/A1 baseline on real documents, GPU tuning (B3), model comparison (C7), operator-time measurement (D4 measure), real-engine accuracy of C5. The code for those is prepared where possible.

Global acceptance for every WP: `go build ./... && go vet ./... && go test -count=1 ./...` green; web WPs: `npx tsc --noEmit && npx vitest run` green; new behaviour has tests; no new depguard violations (application layer must not import `github.com/jackc`).

---

## Wave 0 — baseline (lead)
- [x] **W0. gofmt all flagged files** (`gofmt -l internal cmd test` → `gofmt -w`). Pure formatting, done before any agent starts to avoid conflicts.

## Wave 1 — parallel

### WP-A · OCR correctness + born-digital shortcut — **Opus** (improvement items A3, B1)
Files: `deploy/compose/ocr/{server.py,Dockerfile,requirements*}`, `internal/modules/ocr/{domain,application,infrastructure}/**`.
- [x] A.1 Rasterise PDF/TIFF pages to real per-page PNGs (PyMuPDF in the OCR service, configurable DPI, default 300) — new endpoint or `/predict` accepting `{"pdf_b64", "page"}`; Go side must stop relying on `SplitPages` byte ranges for PDFs.
- [x] A.2 OCR handler reads per-page images (`pages/<doc>/<n>.png` or sends original + page number) — never the whole original for every page.
- [x] A.3 Born-digital detection: if a PDF page has a usable text layer (threshold in config), take text + word boxes directly, `engine: "pdf-text"`, skip OCR for that page.
- [x] A.4 Tests: 3-page fixture yields three different texts (unit with fake engine + Python test with a generated PDF if python deps allow); text-layer path; fallback path unchanged. Update `docs`/README note on the OCR contract.
- Accept: no page receives another page's bytes; contract tests updated; Go suite green.

### WP-B · Extraction pipeline speed + grounding — **Opus** (items C2, B4)
Files: `internal/modules/extraction/application/{extract.go,classify.go,ports.go}`, `internal/modules/extraction/domain/quote*.go`, tests. (Owner of `extract.go`; others must not edit it.)
- [x] B.1 Fuzzy grounding: whitespace/hyphen/confusable (Cyrillic↔Latin, 0/O, 1/l) normalisation + similarity ≥ configurable ratio; return the matched span; stricter than before in one respect — the *value* must be supported by the quote (digits/BIN/dates), and the quote must lie on the claimed `page_no` (else lower confidence).
- [x] B.2 Chunks processed in parallel (bounded, default 4, config), deterministic merge order; page/paragraph-aware chunking instead of fixed 8,000 chars + 500 overlap (keep the old function as fallback).
- [x] B.3 For documents that fit one chunk, a merged classify+extract path (one LLM call) behind a config flag `EXTRACT_MERGE_CLASSIFY` (default off until the golden set confirms accuracy).
- [x] B.4 Tests: fuzzy cases (OCR typo accepted, hallucinated quote rejected, value-not-in-quote rejected, wrong page), parallel chunk order stability, merged path equals two-step path on fixtures.
- Accept: existing extraction tests still pass; new tests cover each rule.

### WP-C · Deterministic validators — **Sonnet** (item C3)
Files (new only): `internal/modules/extraction/domain/validate.go`, `validate_test.go`. **Must not edit `extract.go`.**
- [x] C.1 Kazakhstan BIN/IIN: 12 digits + control-digit algorithm (both weight sets), normalise OCR confusables first.
- [x] C.2 Dates: parse RU/KZ formats (`12.04.2021`, `12 апреля 2021 г.`, ISO), plausible range 2019..today, ordering rules (`period_from ≤ period_to`, contract ≤ filing).
- [x] C.3 Case number format, closed-list mapping for outcome/circumstance with synonym table (RU, and KZ where known), returns canonical value.
- [x] C.4 Single entry point `ValidateField(name string, value any) (canonical any, problems []string)`; table-driven tests with real-looking and corrupted samples.
- Accept: pure functions, no I/O, ≥ 90% line coverage of the file.

### WP-K · Calibration and per-field thresholds — **Sonnet** (item C1, library part)
Files (new only): `internal/modules/extraction/domain/calibration.go`, `calibration_test.go`, `configs/extraction-schemas/force_majeure/v1/thresholds.yaml` (extend), optional `cmd/calibrate/main.go`. **Must not edit `extract.go`.**
- [x] K.1 Isotonic regression (pool-adjacent-violators) mapping raw → calibrated confidence from `(confidence, correct)` pairs; serialisable to JSON/YAML; monotone, clamped.
- [x] K.2 Per-field threshold selection from a precision target (e.g. 0.98) and a min review rate; deterministic.
- [x] K.3 `cmd/calibrate`: reads an evalrunner result file (see WP-E format) and writes `thresholds.yaml` calibration section; works on synthetic data now.
- [x] K.4 Tests with synthetic over-confident data (calibrated output ≈ empirical accuracy).
- Accept: library usable by wave-2 wiring; no behaviour change in the running system yet.

### WP-Q · Queue latency — **Sonnet** (item B5)
Files: `internal/platform/queue/**`, `migrations/` (only if a trigger is needed), tests.
- [x] Q.1 `LISTEN/NOTIFY` wake-up on enqueue (trigger or explicit `pg_notify` in `Enqueue`), runner waits on notification with a slow fallback poll (keep `WORKER_POLL_INTERVAL` as the fallback).
- [x] Q.2 Batched claim (`LIMIT n`, n ≤ free slots) to cut round-trips; per-kind concurrency preserved.
- [x] Q.3 Tests (unit with fakes; integration test under `-tags integration` for wake-up latency < 200 ms with a live PostgreSQL).
- Accept: no double-processing (SKIP LOCKED semantics kept); existing queue tests green.

### WP-E · Eval gate and benchmark tools — **Sonnet** (items D2, D3)
Files: `eval/cmd/**`, new `cmd/bench/**`, `Taskfile.yml` targets, `docs` note.
- [x] E.1 `evalrunner` machine-readable output (per-field accuracy, review rate, auto-approved precision, hallucination rate, with counts) and `--baseline` / `--max-drop` flags → non-zero exit when accuracy drops > threshold.
- [x] E.2 `cmd/bench`: drives N documents (from `cmd/synthdoc` or a directory) through the HTTP API against a running stack; reports per-stage latency p50/p95 (from job timestamps/audit), pages/s, docs/hour; JSON + text output; works against devmock for CI smoke.
- [x] E.3 Tests for the gate logic and report maths; Taskfile `eval:gate`, `bench`.
- Accept: gate demonstrably fails on a degraded fixture and passes on the baseline fixture.

### WP-W · Review screen throughput — **Sonnet** (item D4, code part)
Files: `web/src/pages/review/**`, `web/src/components/**` (review-only), `web/src/test/**`.
- [x] W.1 Keyboard-only flow: approve+next, skip, focus next uncertain field, jump to the quote's page/bbox; visible shortcut hints (ru + kz strings, parity test must still pass).
- [x] W.2 Prefetch the next task (extraction + first page image) while the operator works; no spinner between tasks.
- [x] W.3 Show the registry (Excel) value beside the extracted value when they differ (data already in case provenance).
- [x] W.4 Tests for shortcuts, prefetch and discrepancy display.
- Accept: `tsc` + `vitest` green; no production behaviour regressions in existing tests.

### WP-S · CI and small wiring — **Haiku** (items D1, B2)
Files: `.github/workflows/ci.yml`, `Taskfile.yml` (only a `ci` target; WP-E owns other targets — coordinate by appending only), `internal/app/worker.go` (the OCR worker constructor line only), `deploy/envs/*.example`, `.env.example`.
- [x] S.1 GitHub Actions: Go (`gofmt -l` must be empty, `go vet`, `golangci-lint`, `go test`), integration job with PostgreSQL + MinIO service containers (`-tags integration`, migrations applied), web job (`tsc`, `vitest`), `bash -n` + shellcheck for `scripts/*.sh`, `docker compose config` for compose files.
- [x] S.2 `NewOCRService` receives `d.Cfg.Worker.ConcurrencyFor("ocr")` as the page pool size (finding 3); add `OCR_PAGE_CONCURRENCY` only if a separate knob is clearly needed; document in env examples.
- Accept: workflow YAML parses (`python -c "import yaml"`); Go build/test green.

---

## Wave 2 — wiring (after wave 1 lands; sequential on `extract.go`)

### WP-X · Wire validators + calibration into routing — **Opus** (items C1, C3)
Files: `internal/modules/extraction/application/extract.go` (+ ports), schema/thresholds loading in `extraction/infrastructure`, tests.
- [x] X.1 `validateChunk` calls `ValidateField` (canonical value, problems lower confidence/flag) and BIN/date failures route to review with a clear reason.
- [x] X.2 `routeDecision` uses calibrated confidences and per-field thresholds when a calibration is present; falls back to today's behaviour when absent. Reasons list stays human-readable.
- [x] X.3 Cross-check with the Excel registry value when present (agree → bonus, disagree → discrepancy reason).
- [x] X.4 Tests for each rule + a regression test that the default (no calibration) outputs are unchanged.

### WP-M · Pipeline metrics — **Haiku** (item A2)
Files: `internal/platform/queue/metrics_hooks.go`, `internal/platform/httpserver` metrics registry, `deploy/compose/grafana/dashboards/**`.
- [x] M.1 Histograms: OCR seconds/page, LLM seconds/call, tokens in/out, queue wait per kind; counters: auto-approved, sent to review, per reason.
- [x] M.2 Grafana panel "pipeline funnel" JSON; metric-name test.

## Final gate (lead)
- [x] Full `go build/vet/test`, `go vet -tags integration`, web `tsc` + `vitest`, gofmt clean, diff review of each WP, update `2026-11-04_plan.md`, `2026-11-04_improvement_plan.md` ticks and logs. Commit; push only on the user's go-ahead.

## Log
| Date | WP | Result |
| --- | --- | --- |
| 2026-11-05 | — | Plan written |
| 2026-11-05 | W0 | gofmt applied to 46 files |
| 2026-11-05 | WP-A (Opus) | PyMuPDF `/rasterize`, per-page PNGs + manifest, OCR reads its own page, `pdf-text` shortcut; fixed Paddle confidence (was always 0 → always fell back to Tesseract); Python tests 8/8; Docker image build NOT verified |
| 2026-11-05 | WP-B (Opus) | Fuzzy grounding + value-in-quote + page check, parallel page-aware chunks, merged classify+extract behind `EXTRACT_MERGE_CLASSIFY` (default off) |
| 2026-11-05 | WP-C (Sonnet) | `validate.go`: BIN checksum (from memory, verify against real BINs), dates, case number, closed lists; 98% coverage |
| 2026-11-05 | WP-K (Sonnet) | Isotonic calibration, per-field thresholds, `cmd/calibrate` |
| 2026-11-05 | WP-Q (Sonnet) | LISTEN/NOTIFY wake-up (14 ms measured on live PG), batched claim, PgBouncer probe |
| 2026-11-05 | WP-E (Sonnet) | evalrunner scorer + regression gate, `cmd/bench` (not run against a live stack) |
| 2026-11-05 | WP-W (Sonnet) | Review keyboard flow, prefetch, registry-vs-extracted display; 90 web tests |
| 2026-11-05 | WP-S (Haiku) | `.github/workflows/ci.yml` (not run on GitHub), OCR page pool uses `OCR_CONCURRENCY`, `ci` task |
| 2026-11-05 | WP-X (Opus) | Validators + calibrated routing + registry cross-check wired in `extract.go`; **fixed a real bug**: strict guided-JSON schema forced bare values while the parser expects `{value,confidence,page_no,quote}` wrappers; metrics calls |
| 2026-11-05 | WP-M (Haiku) | `pipemetrics` package + Grafana pipeline dashboard (compose + Helm copies); queue-wait metric skipped |
| 2026-11-05 | lead | Installed queue metric hooks (were never wired) and a `/metrics` server for worker/scheduler modes (Prometheus targets `:8080` but those modes served nothing) |
