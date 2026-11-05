# Journal (newest first)

Append-only. Format and rules: `README.md` in this folder.

## 2026-11-05 — Queue LISTEN config wired; stale plan items closed
- New env vars `QUEUE_LISTEN` (default true), `QUEUE_LISTEN_FALLBACK` (0 = queue default), `QUEUE_LISTEN_DSN` (direct PostgreSQL URL for PgBouncer setups): `internal/platform/config/config.go`, `internal/app/worker.go`, `.env.example`, all `deploy/envs/*.example`, README table, config test.
- Found already done, plan ticked: new env vars present in all `deploy/envs/*.example`; `gofmt -l internal cmd test eval` prints nothing.
- Not changed: audit atomicity (needs repositories to accept a per-call `postgres.Querier`, a cross-module refactor); web folder-upload check, axe pass and real-browser review check (need a browser run); Kazakh legal terminology review (needs a native speaker).
- Evidence: `go build ./... && go vet ./internal/...` ok; `go test -count=1 ./internal/platform/config/ ./internal/app/` ok. Full suite not re-run.
- Not verified: LISTEN through a real PgBouncer.
- Commit: uncommitted.

## 2026-11-05 — README rewrite and live-journal setup
- Rewrote the root `README.md` (full tech stack, architecture, API, quick start, status). Renamed `leftover tasks/` to `live journal/`, added this journal and the repository `CLAUDE.md`.
- Evidence: README facts cross-checked against `go.mod`, `web/package.json`, `Taskfile.yml`, compose files, migrations.
- Commits: `c95208d` (README).

## 2026-11-05 — Speed and accuracy improvements (wave 1 + 2)
- **OCR:** PyMuPDF `/rasterize`, real per-page PNGs + manifest, OCR reads its own page (it previously sent the whole original for every page), `pdf-text` shortcut for digital PDFs. **Bug fixed:** Paddle returned no confidence, so every page fell back to Tesseract.
- **Extraction:** fuzzy grounding, value-in-quote and page checks, parallel page-aware chunks, optional merged classify+extract (`EXTRACT_MERGE_CLASSIFY`, off by default), validators (BIN checksum, dates, case number, closed lists), isotonic calibration + per-field thresholds (`cmd/calibrate`, off until `EXTRACT_CALIBRATION_FILE` is set), registry cross-check (+0.05 on agreement, on by default). **Bug fixed:** the strict guided-JSON schema described bare values while the parser expects `{value, confidence, page_no, quote}` wrappers.
- **Queue:** `LISTEN/NOTIFY` wake-up (14 ms measured on live PostgreSQL), batched claim. **Found and fixed:** queue metric hooks were never installed; worker/scheduler modes served no `/metrics`.
- **Tooling:** evalrunner scorer + regression gate, `cmd/bench`, GitHub Actions CI, pipeline metrics + Grafana dashboard, gofmt baseline (46 files), review keyboard flow/prefetch/registry display.
- Evidence: `go build`, `go vet` (also `-tags integration`), all Go tests, `tsc`, 90 vitest tests pass; Python OCR tests 8/8.
- **Not verified:** OCR Docker image build, real PaddleOCR/Tesseract output, `cmd/bench` on a live stack, CI on GitHub, BIN checksum against real BINs (written from memory), every speed/accuracy gain (no baseline, golden set empty).
- Plans: `2026-11-05_detailed_tasks.md`, `2026-11-04_improvement_plan.md`. Commit: `8d48295`.

## 2026-11-04 — Improvement plan written from a code read
- Findings: PDFs never rasterised; OCR sent the original for each page; confidence uncalibrated; exact-substring grounding; no validators; queue polling; no baseline harness. See `2026-11-04_improvement_plan.md` section 0. Commit: `6c25433`.

## 2026-11-04 — Frontend bugs fixed
- `WorkScreen.save()` now sends `If-Match`; "Claim next" uses the confidence-sorted order; `ErrorState` translates `rate_limited`. 75/75 web tests at the time. Commit: `412867e`.

## 2026-11-04 — Code-doable leftovers (WP1–WP5)
- Integration-test compile fix (`postgres.BeginPool`; 23 DB tests pass, 4 MinIO tests skipped), scheduled backups (compose service + Helm CronJobs), audit coverage for all mutating paths (`docs/audit-coverage.md`; remaining: audit row in a separate transaction for own-tx services), +70 frontend tests, historical banners on `docs/tasks`. Commit: `e861992`.

## 2026-11-04 — Gap analysis against the spec; first plan
- Cross-check of code vs. PRD/SAD/API/test plan produced `2026-11-04_plan.md`. Already closed by `0b7505b` the same day: Tesseract contract, schema-guided output, export audit, ZIP intake, backup script, LUKS runbook, Kazakh UI namespaces, provenance export columns.
- Open then and still open: no measured accuracy (golden set empty), no end-to-end run with real engines.

## 2026-11-03/04 — Earlier history (from git log)
- 2026-11-03: initial commit (infra + backend + frontend tracks), audit-gap closure, upload hardening, LDAP codec, registry provenance. 2026-11-04: TDD rounds (edge-case and service/handler/infra tests, real bugs fixed), P0 gaps (registry-import worker, by-folder merge, review wiring, sweep, reprocess routing), coverage 47% → 57%.
