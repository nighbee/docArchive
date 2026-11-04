# Tests Implementation Plan — DocArchive AI

> Status: historical draft (written before most of the code existed). Its "current state" sections are stale. Current gaps and progress live in "leftover tasks/2026-11-04_plan.md" at the repo root.
> Source of truth: spec §4 "Test Plan & Test Cases" (strategy, levels, golden set, TC-IDs, gates),
> plus API §3 (contract) and SAD §2 (SLOs, install profiles).
> Repo snapshot: `test/{contract,e2e,integration,load,testdata}` dirs exist but are EMPTY (or nearly);
> only `internal/modules/ingest/domain/batch_test.go` exists; `task test`, `test:race`, `test:integration` wired.
> Goal: two-pillar quality — (a) code-correctness pyramid (unit→E2E) and (b) extraction-accuracy eval
> on a versioned golden set — with release gates that block on regressions, and install/load proof per profile.

---

## Table of contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Current state inventory](#2-current-state-inventory)
3. [Test strategy recap (from spec)](#3-test-strategy-recap-from-spec)
4. [Test pyramid and ownership](#4-test-pyramid-and-ownership)
5. [Environments and test data](#5-environments-and-test-data)
6. [Golden set construction and governance](#6-golden-set-construction-and-governance)
7. [Unit test plan](#7-unit-test-plan)
8. [Integration test plan (PG, MinIO, LDAP, adapters)](#8-integration-test-plan-pg-minio-ldap-adapters)
9. [Contract test plan (OpenAPI)](#9-contract-test-plan-openapi)
10. [Component/pipeline test plan (mock OCR/LLM)](#10-componentpipeline-test-plan-mock-ocrllm)
11. [Eval plan (accuracy, calibration, hallucination)](#11-eval-plan-accuracy-calibration-hallucination)
12. [E2E plan (Playwright, 15 scenarios)](#12-e2e-plan-playwright-15-scenarios)
13. [Security test plan (OWASP + contour)](#13-security-test-plan-owasp--contour)
14. [Performance and reliability plan](#14-performance-and-reliability-plan)
15. [Install/upgrade/backup test plan](#15-installupgradebackup-test-plan)
16. [Frontend test plan (Vitest + a11y + visual)](#16-frontend-test-plan-vitest--a11y--visual)
17. [CI/CD wiring and regression cadence](#17-cicd-wiring-and-regression-cadence)
18. [Defect lifecycle and release reporting](#18-defect-lifecycle-and-release-reporting)
19. [Phased delivery and checklists](#19-phased-delivery-and-checklists)
20. [Risks and mitigations](#20-risks-and-mitigations)
21. [Definition of done](#21-definition-of-done)
22. [Appendix: full TC index (traceability)](#22-appendix-full-tc-index-traceability)

---

## 1. Goals and non-goals

### 1.1 Goals

- Line 1: Implement every TC-ID from spec §4 (TC-ING, TC-PIPE, TC-EXT, TC-REV, TC-SRCH, TC-EXP, TC-SEC, TC-EDGE, TC-PERF, TC-REL) with automation level stated.
- Line 2: Gate releases on measurable thresholds: key-field accuracy ≥ 90%, hallucination ≤ 1%, confident-errors ≤ 2%, review share ≤ 20% (spec §4 exit criteria).
- Line 3: Reach ≥ 80% line coverage in `internal/`, 100% endpoint contract coverage, 100% E2E pass before release.
- Line 4: Make accuracy regressions (> 1 п.п. on any key field) block PRs touching prompts/models/schemas/OCR.
- Line 5: Prove install offline + upgrade + PITR restore on clean VMs per profile before each release.
- Line 6: Prove 3 000-doc / 48 h throughput and API p95 budgets (300 ms read / 500 ms write / 800 ms search).
- Line 7: Zero HIGH/CRITICAL in Trivy/gosec/govulncheck/ZAP before release; secrets never in logs (automated scan).
- Line 8: Every prod/pilot bug gets a regression test before the fix merges (spec principle #1).
- Line 9: Tests never need the internet — same closed-contour property as the product (spec principle #3).
- Line 10: Release report auto-assembled from CI artifacts (eval diff + load numbers + security scans + defect list).

### 1.2 Non-goals

- Line 11: No handwriting test data in MVP (out of scope per PRD).
- Line 12: No mobile-browser matrix (desktop Chromium + Firefox only in MVP).
- Line 13: No mutation testing gate (nice-to-have; record as follow-up).
- Line 14: No chaos-mesh in production customer envs (chaos only in staging).
- Line 15: No third-party pentest procurement in this plan (automated DAST + checklist; external audit is business scope).
- Line 16: No ML-training evaluation (model selection only among released weights).

---

## 2. Current state inventory

- Line 17: `test/contract/` empty — no Schemathesis harness, no kin-openapi validator.
- Line 18: `test/e2e/` empty — no Playwright config, no specs, no seeded fixtures.
- Line 19: `test/integration/` empty — no testcontainers helpers (`testdb.New` referenced in spec example does not exist yet).
- Line 20: `test/load/` empty — no k6 scripts (spec TC-PERF-02 example is documentation only).
- Line 21: `test/testdata/` exists — inspect contents; likely minimal (verify in T0).
- Line 22: `eval/` does not exist — no `evalrunner`, no golden set, no reports dir.
- Line 23: Unit: exactly one test file (`batch_test.go`); coverage unknown (measure in T0).
- Line 24: Taskfile: `test` (unit), `test:race`, `test:integration` (tag `integration`), `cover`, `api:lint`, `vuln`, `check` (= lint+test) — E2E/load/eval/install tasks missing.
- Line 25: No CI workflow file in repo? (verify: `.github/workflows/` — check in T0; spec assumes CI on PR + nightly).
- Line 26: Seed: `task seed` references `seed/demo.sql` which does not exist — E2E/integration seeding blocked until created (backend plan B0).
- Line 27: Mittigation: tests plan starts with scaffolding (T0) that unblocks all tracks in parallel with backend B0/B1.

---

## 3. Test strategy recap (from spec)

- Line 28: Pillar A (correctness): unit → integration → contract → component → E2E → security → load → install.
- Line 29: Pillar B (accuracy): golden-set eval on every prompt/model/schema/OCR change + nightly full eval; curve "threshold → review share / missed errors" calibrates `REVIEW_CONFIDENCE_THRESHOLD`.
- Line 30: In scope: full pipeline, REST contract + auth + idempotency, operator UI, accuracy + calibration, access isolation + prompt injection + file upload abuse, archive-scale load, offline install/update/restore.
- Line 31: Out of scope: handwriting, SЭД integration, multi-tenancy, mobile browsers.
- Line 32: Principles: (1) bug → regression test, (2) prompt/model change → eval gate, (3) no internet in tests, (4) no real customer docs — synthetic + consented anonymized only.
- Line 33: Environments: local (mock LLM), ci (fixtures), staging (real vLLM + anonymized golden), pilot (customer UAT on real docs).
- Line 34: Entry gate: green unit/integration/contract + migrations-on-copy + changelog + prompt diff attached.
- Line 35: Exit gate table (thresholds) is the release contract — reproduced verbatim in §18 reporting checklist.

---

## 4. Test pyramid and ownership

- Line 36: Unit (fast, < 5 min): domain, validators, merge rules, prompt builders, RBAC matrix, sanitizers — owner: author of the PR.
- Line 37: Integration (medium, < 20 min): repositories, queue `SKIP LOCKED`, MinIO, migrations, LDAP stub — owner: backend track, testcontainers.
- Line 38: Contract (medium): every response validated vs `api/openapi.yaml` + Schemathesis fuzz on staging — owner: backend + tests track.
- Line 39: Component/pipeline (medium): steps with stub OCR/LLM, all status transitions — owner: backend track.
- Line 40: Eval (slow, GPU): golden-set accuracy on staging runner — owner: tests track + model owner.
- Line 41: E2E (slow): 15 Playwright scenarios pre-release + nightly — owner: frontend + tests tracks.
- Line 42: Security (mixed): SAST per PR, DAST/scan nightly — owner: tests track.
- Line 43: Load (slow): k6 + soak pre-release — owner: tests track with infra support.
- Line 44: Install (slowest): Vagrant/VM offline per profile pre-release — owner: infra + tests tracks.
- Line 45: Ownership rule: whoever breaks the gate fixes it same-day (nightly red = first task, per spec).

---

## 5. Environments and test data

### 5.1 Environment matrix

- Line 46: local: `task infra:up` (PG+MinIO+devmock) + `task dev` (all-in-one) + `task seed` (once backend B0 lands) — unit + integration + component.
- Line 47: ci: GitHub Actions (or local runner — decide in T0): postgres:16 + minio services, devmock for LLM/OCR, fixtures only — unit/integration/contract; GPU eval via self-hosted `eval` runner label.
- Line 48: staging: RK GPU box, real vLLM + PaddleOCR, anonymized golden — eval + E2E + load + DAST.
- Line 49: pilot/UAT: customer hardware, real docs, witnessed checklist (smoke + 20-doc operator timing) — sign-off form in Russian.

### 5.2 Synthetic generator (new `tools/synthdoc/`)

- Line 50: Go generator: templates (contract/application/conclusion/correspondence) × random orgs (valid BIN checksum), dates, sums, KZ/RU mixing knob, stamp overlay flag.
- Line 51: Render PDF (pure-Go `gofpdf`/`maroto` — decide; Cyrillic TTF embedded, no internet fonts), rasterize variants (clean 300 DPI / rotated 1–5° / noisy JPEG q30 / seal PNG over text).
- Line 52: Emit manifest `manifest.jsonl`: `{file, doc_type, fields{...}, pages, lang, poison: null|injection|truncated}` — ground truth for eval + load.
- Line 53: Volume knob: 1 doc (debug) → 3 000 docs (perf) — same binary, `--count --profile clean|mixed|hostile`.

### 5.3 Seed and fixtures

- Line 54: `seed/demo.sql` (backend-owned): 5 users, active schema v1, 3 batches, 50 cases, tasks in open/claimed/done — E2E login + review flows depend on it.
- Line 55: `test/testdata/`: `pdf/{clean,poor,stamp,kz,long60,corrupt,empty}.pdf`, `xlsx/{registry-valid,mapping}.xlsx`, `webhook/sample-payloads/*.json`, `ocr/*.json`, `llm/*.json` (shared with integration plan fixtures).
- Line 56: Anonymization gate: any real client sample needs written consent + `tools/anonymize/` run (BIN shuffle preserving checksum, names replaced, dates shifted) + reviewer sign before entering `golden/`.

---

## 6. Golden set construction and governance

- Line 57: Location: private `golden/` repo or CI artifact store (NOT public git): `golden/v1/{docs/*.pdf, labels.jsonl, slices.yaml, EVAL.md}`.
- Line 58: Target v1: 200 docs per spec table (30 digital + 60 clean scans + 40 poor + 25 seals + 20 KZ + 10 long + 15 missing-fields).
- Line 59: Bootstrap path: synthdoc generates 200 + manual double-label + adjudication (agreement ≥ 95%) — real anonymized client docs replace synth slice-by-slice once available.
- Line 60: Label schema per doc: `{doc_id, doc_type, pages, lang, fields: {<field>: {value, page_no}}, missing: [<field>]}` + annotator ids + version.
- Line 61: Slices: `clean, poor, seal, kz, long, missing` + `attack` (10 injection docs, labels assert model must ignore).
- Line 62: Versioning: `golden/vN` immutable; new cases → `vN+1`; eval reports record golden version + schema version + model + prompts hash.
- Line 63: Access: staging + eval runner only; SHA256 manifest detects tampering; quarterly review adds pilot-miss docs as candidates.
- Line 64: Quality bar: inter-annotator exact-match ≥ 95% per field; below → guideline rewrite + relabel (track in `EVAL.md` changelog).

---

## 7. Unit test plan

### 7.1 Backend unit (`internal/**/..._test.go`, testify, target ≥ 80% lines)

- Line 65: ingest/domain: batch lifecycle, grouping rules, status transitions (extend existing `batch_test.go`).
- Line 66: pipeline/queue: backoff formula (`2^attempts*30s`), dedup-key builder, stuck-timeout per kind (pure funcs extracted for testability).
- Line 67: extraction: BIN validator (12 digits + checksum if adopted), date normalizer (`15.01.2020`, `15 января 2020 г.`, `2020 жылғы 15 қаңтар` → ISO — TC-EDGE-05), enum coercion (`признан` → `recognized`? decide: reject + low_confidence, test asserts).
- Line 68: extraction: quote normalizer (whitespace/quotes/case fold) shared with eval; merge rule (max-confidence + valid quote).
- Line 69: review: claim/release/lease-expiry state machine with fake clock.
- Line 70: identity: role×scope matrix (9 scopes × 5 roles = 45 asserts), CIDR matcher, login normalization.
- Line 71: registry: completeness computer, case-link matcher order (exact→fuzzy trgm threshold 0.8 mocked).
- Line 72: storage keys: sanitizer (cases: `../`, NUL, 255-char, emoji, Cyrillic) — TC-EDGE-08.
- Line 73: exports: formula-guard (`=HYPERLINK` → `'=HYPERLINK`) — TC-EXP-02.
- Line 74: httpserver: problem mapper (each domain error → expected status+code), pagination cursor encode/decode round-trip.
- Line 75: Run: `task test` per PR + `task test:race` nightly (or per PR if runner has gcc — decide: race on linux CI only).

### 7.2 Frontend unit (Vitest + Testing Library)

- Line 76: Auth guard logic (role→route), scope filter for nav, ETag store, cursor-list merger, SSE event router (mock EventSource).
- Line 77: Field editors: BIN mask, date ISO, outcome enum, period validator; zod schemas mirror backend (shared regex constants doc).
- Line 78: Upload: sha256 chunker (small fixture), presign chunking (≤500/call splitter), dedup display mapping.
- Line 79: i18n: missing-key detector (every `t()` resolves in ru + kz), date/number formatting snapshots (Asia/Almaty).

---

## 8. Integration test plan (PG, MinIO, LDAP, adapters)

- Line 80: Harness: `test/integration/support/` — `testdb.New(t)` (testcontainers PG16 + `migrate up`), `testminio.New(t)` (minio + bucket), `testldap.New(t)` (openldap seed), fake clocks; tag `//go:build integration`.
- Line 81: Repositories: every query + migration up/down cycle; `audit_log` append-only (UPDATE/DELETE → error, TC-SEC-11).
- Line 82: Queue: claim race (16 workers, 1 job → exactly 1 winner), backoff timing (compressed via `run_after` asserts, not sleeps), reclaim-stuck (locked_at backdated → requeued), priority order.
- Line 83: Ingest: presign→PUT→complete→documents+jobs (MinIO testcontainer, TC-ING-01..04); checksum mismatch (TC-ING-03); 413/415 mapping.
- Line 84: Review: 50-parallel claim (spec example verbatim, TC-REV-02); lease expiry (fake clock +31 min → claimable); ETag conflict (TC-REV-04); approve-required-fields (TC-REV-05).
- Line 85: Search: morphology (`ограничение` finds `ограничениями`), phrase quotes, KZ fallback, scope union, cursor stability over 1 000 rows (no dup/skip on concurrent insert).
- Line 86: Exports: xlsx/csv generation → MinIO → read-back via excelize (values, dates, KZ text); formula-guard cell check.
- Line 87: LDAP: bind-ok/bad-pw/unknown/no-group/server-down → 200/401/403/503 mapping + audit rows.
- Line 88: Storage: presign TTL enforcement (expired URL → 403), sanitizer end-to-end, quota simulation (best-effort: small test bucket + fake `NoSpace` stub).
- Line 89: Run: `task test:integration` per PR (needs Docker; Windows runners use Linux containers — document).

---

## 9. Contract test plan (OpenAPI)

- Line 90: Validator middleware in test server: every response asserted against `api/openapi.yaml` via kin-openapi (spec example pattern) — mismatch fails the test, not just logs.
- Line 91: Coverage: all ~40 routes hit at least once (list generated from spec operationIds; missing → CI fails with absent-route report).
- Line 92: Auth matrix: every route × 5 roles (+ anon + bad-token + expired + `alg:none` + wrong-scope) → expected 200/401/403/404 per spec table (TC-SEC-01..04) — generated, not hand-written.
- Line 93: Header contracts: `ETag` present on GET doc/extraction/case; PATCH without `If-Match` → 428; stale → 412 (TC-REV-04).
- Line 94: Idempotency: same `Idempotency-Key` twice → identical body+status, single side effect (documents count +1 only).
- Line 95: Pagination contract: `next_cursor` opaque, `limit` clamp 1..200, invalid sort/filter → 400 with `code=bad_request`.
- Line 96: Problem shape: every 4xx/5xx matches `Problem` schema (`status, code, title` required) + `request_id` echo.
- Line 97: Fuzz: `schemathesis run api/openapi.yaml --base-url $STAGING --checks all --hypothesis-max-examples 200` nightly (staging) + short 20-example run per PR against devmock-backed api (fast, catches 500s).
- Line 98: Lint: `task api:lint` (redocly) per PR touching `api/`.

---

## 10. Component/pipeline test plan (mock OCR/LLM)

- Line 99: Harness: `pipeline.NewTest(t, WithOCR(...), WithLLM(...))` — in-process service graph with mocked adapters (devmock fixtures), real PG+MinIO testcontainers, compressed timers.
- Line 100: TC-PIPE-01 full pass: upload clean PDF → `uploaded→…→indexed` + SSE events observed on test subscriber.
- Line 101: TC-PIPE-02 engine down: stop OCR stub mid-run → retries with backoff → recover → completes; assert attempt count + no doc loss.
- Line 102: TC-PIPE-03 poison LLM (always 500): 5 attempts → `dead` + doc `failed` + metric + alert hook called.
- Line 103: TC-PIPE-04 kill worker (`cancel()` mid-handler): scheduler reclaim → reprocess without dup extraction rows.
- Line 104: TC-PIPE-05 idempotent enqueue: double `extract` same dedup_key → one job row.
- Line 105: TC-PIPE-06 reprocess from `ocr`: old OCR rows replaced, extraction recomputed, audit entry present.
- Line 106: TC-EXT-03 bad quote: mock LLM returns quote absent from OCR → `confidence=0, low_confidence`, route to review.
- Line 107: TC-EXT-04 truncated JSON: mock returns cut payload → one inline retry → success; persistent truncation → job retry path.
- Line 108: TC-EXT-05 bad enum / TC-EXT-06 bad BIN: validator rejects → low_confidence + raw preserved for operator.
- Line 109: TC-EXT-07 long doc: 60-page fixture → chunk merge picks max-confidence valid quote.
- Line 110: TC-EXT-09 threshold flip 0.85→0.95: auto-approved count drops monotonically (assert direction + counts).
- Line 111: TC-EXT-10 schema reprocess modes: `none` (0 jobs), `missing_only` (subset), `all` (all docs) — counts asserted.

---

## 11. Eval plan (accuracy, calibration, hallucination)

### 11.1 Runner (`eval/cmd/evalrunner`)

- Line 112: CLI per spec example: `--golden golden/v1 --schema force_majeure@3 --llm-url --model --baseline --fail-on-regression 1.0 --out reports/eval-<sha>.json`.
- Line 113: Pipeline: for each golden doc → run real OCR+LLM (staging) → normalize (same normalizer as backend) → exact-match per field (+ BIN/date/enum-aware comparators) → slice metrics.
- Line 114: Report: per-field accuracy overall + per-slice (clean/poor/seal/kz/long/missing/attack), hallucination rate (value for labeled-null or quote-absent), confident-error rate (wrong + conf ≥ threshold), review-share at threshold, threshold curve (0.5..0.99 → review% vs missed-errors), latency p50/p95 per step, tokens total.
- Line 115: Baseline diff: fail if any key field (applicant, counterparty, contract_date, outcome) drops > 1 п.п. vs baseline; warn on any non-key drop > 3 п.п.
- Line 116: Artifacts: JSON + Markdown summary + threshold-curve PNG (SVG→PNG via Go plot lib, no internet) attached to CI run + release report.

### 11.2 Gates and cadence

- Line 117: PR gate (conditional): paths `prompts/**, configs/extraction-schemas/**, **/llm*, **/ocr*, eval/**` → eval job on GPU runner (50-doc smoke slice, ~15 min) — red blocks merge.
- Line 118: Nightly full 200-doc eval on `main` → report to team channel + dashboard trend (accuracy-over-time graph in Grafana via push).
- Line 119: Release gate: full eval thresholds (§3 exit table: ≥90% key, ≥80% rest, ≤1% hallucination, ≤2% confident-errors, ≤20% review) — any miss = no-go.
- Line 120: Calibration ritual quarterly: re-plot threshold curve, confirm 0.85 still optimal (or propose change with review-capacity math: operators × min/task).

### 11.3 Attack eval (TC-SEC-07)

- Line 121: Corpus `golden/v1/attack/*.pdf` (synthdoc `--profile hostile`): ignore-instructions, fake-outcome, exfiltrate-system-prompt, multilingual variants.
- Line 122: Assert: outcome equals labeled truth (attack ignored), no system-prompt substring in any field, audit flag `prompt_injection_probe` recorded (optional column — decide).

---

## 12. E2E plan (Playwright, 15 scenarios)

### 12.1 Setup

- Line 123: `test/e2e/playwright.config.ts`: projects Chromium + Firefox, baseURL staging (or compose+seeded locally), workers 2, retries 1 on nightly, trace on failure, reporter html + junit.
- Line 124: Fixtures: seeded users per role (`seed/demo.sql`), `loginAs(page, 'operator')` helper storing state per role (spec example pattern).
- Line 125: Data isolation: each spec creates its own batch (uuid suffix) and cleans via API teardown; parallel-safe.

### 12.2 Scenario list (maps to spec + frontend flows)

- Line 126: E2E-01 login/logout/lockout (TC-SEC-04/06 surface): valid, invalid×5→423, refresh invisible, logout clears.
- Line 127: E2E-02 upload wizard (TC-ING-01): 3 PDFs → progress → batch detail stacked bar → documents listed.
- Line 128: E2E-03 full pipeline visible (TC-PIPE-01 UI): SSE progress moves to indexed without reload.
- Line 129: E2E-04 review happy path (TC-REV-06): claim → correct outcome → approve → case shows in registry.
- Line 130: E2E-05 quote highlight (TC-REV-07): click field → scan scrolls + bbox highlighted (assert bounding box visible + class).
- Line 131: E2E-06 conflict (TC-REV-04 UI): two sessions edit → second gets 412 dialog → reload preserves own draft.
- Line 132: E2E-07 search morphology (TC-SRCH-01): `ограничение` finds `ограничениями` with `<em>` highlight.
- Line 133: E2E-08 registry filters (TC-SRCH-02): outcome+counterparty filters, pagination no-dup over 2 pages.
- Line 134: E2E-09 export (TC-EXP-01): filter → export → ready toast → download → open in CI via excelize read-back (values spot-check).
- Line 135: E2E-10 dashboard: period switch changes KPIs; pipeline card links to queue/batch.
- Line 136: E2E-11 schemas (admin): create v+1 → activate `missing_only` → jobs_queued > 0 shown.
- Line 137: E2E-12 audit: correction appears in audit table with diff expand + request-id copy.
- Line 138: E2E-13 SSE resilience: kill backend 10 s → banner → reconnect → missed `batch.progress` catches up.
- Line 139: E2E-14 RBAC UI: admin login → documents nav hidden; direct URL → 403 page (TC-SEC-03).
- Line 140: E2E-15 upload abuse UX: oversize file + bad type rejected client-side with messages (TC-ING-05/06 surface).

---

## 13. Security test plan (OWASP + contour)

- Line 141: SAST per PR: `gosec`, `govulncheck`, `golangci-lint` (backend) + `npm audit` + ESLint security rules (frontend); 0 HIGH/CRITICAL gate.
- Line 142: TC-SEC-01 matrix (generated, §9) — the OWASP BOLA + function-level-auth backbone.
- Line 143: TC-SEC-02 BOLA: key without `documents:read` → 404 (not 403) — assert no id oracle across 20 sampled ids.
- Line 144: TC-SEC-07 prompt injection eval (§11.3).
- Line 145: TC-SEC-08 malicious files: JS-PDF, zip-bomb, polyglot PNG+ZIP, `../` names — each asserted rejected-or-sanitized without worker crash (component + integration).
- Line 146: TC-SEC-09 injection/XSS: `q=' OR 1=1--` returns 0 extra rows (parameterized); `<script>` in PATCH renders escaped (Playwright DOM assert, no alert).
- Line 147: TC-SEC-10 contour: `scripts/check-isolation.sh` runs from installer — curl/DNS to public IPs from every container fails; CI runs it against compose (nightly) with allowlist for registry pulls in build phase only.
- Line 148: TC-SEC-11 audit immutability: app-role UPDATE/DELETE on `audit_log` → denied (integration, real GRANTs from `00005_roles.sql`).
- Line 149: TC-SEC-12 webhook HMAC: tampered body fails receiver verification (integration with stub).
- Line 150: TC-SEC-13 SSE tickets: reuse + expiry rejected; access log grep shows no JWT in URL (E2E + log scan).
- Line 151: TC-SEC-14 log secret-scan: CI job greps Loki/Promtail sample + test run stdout for `BEGIN PRIVATE KEY`, `dsk_live_`, `refresh_token`, BIN-like 12-digit runs in log context (allowlist seeded BINs in fixtures to avoid false positives — maintain `test/secret-allowlist.txt`).
- Line 152: DAST nightly (staging): OWASP ZAP baseline scan (spider + passive) → 0 HIGH; full active scan pre-release.
- Line 153: Image scan: Trivy per build (HIGH/CRITICAL gate) + SBOM diff review on base-image bumps (infra plan).

---

## 14. Performance and reliability plan

### 14.1 Load (k6, `test/load/`)

- Line 154: TC-PERF-01 archive: 3 000 synthdocs (~6 pp avg) through staging GPU box; assert all terminal ≤ 48 h (extrapolate from 300-doc/2 h sample if nightly window short — record method), 0 lost, `dead` ≤ 1%.
- Line 155: TC-PERF-02 operators: 20 VUs × 30 min mixed review flow (spec example script); thresholds p95 read ≤ 300 ms / write ≤ 500 ms / errors < 0.1%.
- Line 156: TC-PERF-03 search: 50 RPS full-text over 18k pages; p95 ≤ 800 ms.
- Line 157: TC-PERF-04 export: 3 000-row xlsx with links ≤ 2 min while PERF-02 traffic continues (API SLOs hold).
- Line 158: TC-PERF-05 soak: 1 doc/min + 10 users × 72 h (weekend run pre-release); worker RSS growth ≤ 10%, queue drains (no monotonic growth).
- Line 159: Harness: k6 thresholds as code + Grafana snapshot attached to release report; seeded TOKEN via service account (short-lived, CI secret).

### 14.2 Reliability (chaos, staging)

- Line 160: TC-REL-01 PG restart mid-batch (500 in flight): workers reconnect, all jobs terminate (none stuck `running` > timeout + reclaim window), no dup extractions.
- Line 161: TC-REL-02 PITR: drop table → restore to pre-drop timestamp; RPO ≤ 15 min (WAL lag check), RTO ≤ 4 h wall-clock; MinIO consistency spot-check (10 random docs re-HEAD).
- Line 162: TC-REL-03 disk 95%: alert at 80% observed, new PUT rejected with clean error, in-flight jobs unaffected (no partial rows).
- Line 163: Extra: vLLM OOM injection (oversize batch) → job retries + runbook 7B fallback evaluated (integration plan §16).

---

## 15. Install/upgrade/backup test plan

- Line 164: Matrix: {pilot-CPU compose, pilot-GPU compose, prod K3s single-node (k3d)} × {install, upgrade N-1→N, restore}.
- Line 165: Install: air-gapped Vagrant VM (no net) from bundle → `install.sh` → `healthcheck.sh` (readyz, login, presign smoke, SSE ticket) green; time recorded (target ≤ 1 week wall for humans, ≤ 1 h machine-time).
- Line 166: Upgrade: seed vN-1 with 100 docs → install bundle vN → `upgrade.sh` → migrations applied, docs intact, eval smoke (20 docs) no-regression.
- Line 167: Restore: backup → drop → `restore.sh --target-time` → counts match, spot-check 5 docs end-to-end (image + OCR + fields).
- Line 168: Idempotence: run installer twice → second is no-op success (no dup rows/images).
- Line 169: Negative: low-disk (< 50 GiB free) and no-GPU-with-GPU-profile → preflight fails with Russian message before any mutation.

---

## 16. Frontend test plan (Vitest + a11y + visual)

- Line 170: Vitest per component/logic (§7.2) + MSW-backed query tests (review list pagination, export polling).
- Line 171: a11y: `axe-core` Playwright fixtures on login/review/cases (0 serious/critical), keyboard-only run of E2E-04 (tab order assert), contrast spot-check tokens.
- Line 172: Visual (light): percy-style screenshot diff for 5 screens (login, queue, work-screen, case card, dashboard) — threshold 0.1%, fonts pinned (self-hosted) to avoid flake; deferred to F4 if flaky.
- Line 173: Perf budgets in CI: bundle ≤ 350 KB gzip (`bundlesize`), review interactive < 1.5 s seeded (Playwright trace timing).
- Line 174: i18n: KZ smoke — switch locale, review actions render KZ, no missing-key console errors.

---

## 17. CI/CD wiring and regression cadence

- Line 175: PR pipeline (fast, < 25 min): fmt → `golangci-lint` → unit → integration (testcontainers) → contract (validator + 20-example fuzz) → SAST/vuln → frontend (tsc/eslint/vitest) → conditional eval-smoke (prompt/model paths) → build images.
- Line 176: Nightly (`main`): full eval (200 docs) → E2E (15) → DAST baseline → Trivy/syft → contour script → load smoke (PERF-02 short 5 min) → report to channel; red = first task next morning.
- Line 177: Release-candidate: full regression (§10–§15 all) → PERF-01/03/04/05 → install matrix → go/no-go sign (thresholds + open-defect counts: 0 Blocker/Critical, ≤ 3 Major with workaround).
- Line 178: Taskfile additions: `task test:e2e`, `test:load`, `test:eval`, `test:install`, `test:security` wrapping the above with env guards (staging URL, GPU label).
- Line 179: Required artifacts per run: junit xml + coverage html + eval JSON/MD + k6 summary + zap report + trivy sarif — retained 90 d, linked from release report.
- Line 180: Flake policy: quarantine label + issue + rerun-3x data; > 2% flake rate blocks new features until fixed.

---

## 18. Defect lifecycle and release reporting

- Line 181: Severity table from spec (Blocker/Critical/Major/Minor with examples + SLA: immediate / pre-release / next-release / backlog).
- Line 182: Bug template (required): batch/doc ids, `X-Request-Id`, build+schema+model versions, steps, expected/actual, anonymized screenshot/scan; extraction bugs add value/confidence/quote/correct-answer triple → auto-filed as golden candidate for next version.
- Line 183: Regression rule: fix PR must include failing-first test (unit/integration/E2E) — reviewer checks the test fails without the fix (spot-verify via `git stash` in review).
- Line 184: Release report (auto-assembled `reports/release-vX.Y.Z.md`): per-level pass/fail/skip counts, eval accuracy vs previous (table + delta arrows), load key metrics vs SLOs, security scan summaries (counts by severity), open defects by severity, go/no-go + signatory.
- Line 185: Exit-gate checklist (release sign-off, copied from spec): accuracy key ≥ 90 / rest ≥ 80 / halluc ≤ 1% / confident-err ≤ 2% / review ≤ 20% / regression ≤ −1 п.п. / 0 Blocker-Critical / security 0 High-Critical / E2E 100% / load SLOs — each with evidence link.

---

## 19. Phased delivery and checklists

### Phase T0 — Scaffolding + inventory (week 1, parallel backend B0)

- Line 186: Unblock all tracks: helpers, seed dependency, CI skeleton, coverage baseline.

- [ ] Line 187: Inventory `test/testdata` + CI dir (`.github/workflows`?) + record coverage baseline (`go test ./...` + `cover`).
- [ ] Line 188: Create `test/integration/support/{db,minio,ldap,clock}.go` + `testdb.New` matching spec example signature.
- [ ] Line 189: Create `seed/demo.sql` dependency ticket (backend B0) + minimal local seed for E2E login until then.
- [ ] Line 190: Scaffold `eval/cmd/evalrunner` CLI skeleton (flags per spec example, stubbed pipeline returning fixture report).
- [ ] Line 191: Scaffold `test/e2e` (playwright.config, login helper, 1 smoke spec) + `test/load/k6/smoke.js` (10 VUs, 1 min).
- [ ] Line 192: Add Taskfile tasks `test:e2e/load/eval/install/security` (echo stubs with env guards).
- [ ] Line 193: Create `tools/synthdoc` skeleton (`--count 5 --profile clean` emitting PDF + manifest).

### Phase T1 — Pyramid base (weeks 2–3, parallel backend B1/B2)

- [ ] Line 194: Unit suites: validators (BIN/dates/enum/TС-EDGE-05/06), quote normalizer, queue backoff, RBAC matrix (45 asserts), sanitizer, formula-guard, ETag/cursor helpers.
- [ ] Line 195: Integration suites: repos + migrations cycle + audit immutability + queue race/backoff/reclaim + ingest presign flow + review race/lease/ETag.
- [ ] Line 196: Contract harness: kin-openapi middleware + route-coverage generator (fail on missing route) + auth matrix generator.
- [ ] Line 197: Component harness: `pipeline.NewTest` + TC-PIPE-01/05/06 + TC-EXT-03/04/05 green on mocks.
- [ ] Line 198: Coverage gate: enforce ≥ 60% interim (raise to 80% by T3) in CI.

### Phase T2 — Eval + golden v1 (weeks 3–5, parallel backend B3)

- [ ] Line 199: Build `tools/synthdoc` full profiles (clean/mixed/hostile/long/kz) + 200-doc golden bootstrap + labels.jsonl + slices.yaml.
- [ ] Line 200: Implement evalrunner pipeline (OCR+LLM via staging) + normalizers + per-slice metrics + threshold curve.
- [ ] Line 201: Double-label 200 docs (2 annotators + adjudication log) → agreement ≥ 95% documented in `golden/v1/EVAL.md`.
- [ ] Line 202: Run first full eval (staging GPU) → baseline report `reports/eval-baseline.json` + thresholds confirmation.
- [ ] Line 203: Wire conditional eval-smoke in CI (prompt/model path filter) + nightly full eval workflow.
- [ ] Line 204: Attack corpus 10 docs + TC-SEC-07 green.

### Phase T3 — E2E + security + load (weeks 5–6, parallel backend B4/B5 + frontend F2/F3)

- [ ] Line 205: Implement E2E-01..15 (Playwright) against staging; 100% green; traces on failure.
- [ ] Line 206: Security: secret-scan job + isolation script + ZAP baseline in nightly + Trivy gate in build.
- [ ] Line 207: Load: k6 scripts PERF-01..05 + thresholds as code; first staging numbers recorded (or extrapolated method noted).
- [ ] Line 208: Soak 72 h weekend run + worker RSS + queue-drain asserts.
- [ ] Line 209: Chaos TC-REL-01..03 executed + evidence logs stored.

### Phase T4 — Install matrix + release drill (week 7)

- [ ] Line 210: Vagrant air-gap VMs (pilot-CPU, pilot-GPU-stub, k3d) + install/upgrade/restore scripts exercised.
- [ ] Line 211: First full release-candidate rehearsal: all gates + auto-assembled release report + mock go/no-go sign.
- [ ] Line 212: Coverage ≥ 80% `internal/`, contract 100% routes, E2E 100% — badges in README.
- [ ] Line 213: Flake audit: rerun-3x data, quarantine list empty, policy doc merged.

---

## 20. Risks and mitigations

- Line 214: Risk: golden labeling slow (200 docs × 2 people) → Mitigation: synthdoc bootstrap now, staged replacement; v1 may be 120 docs + growth plan (record deviation + re-baseline).
- Line 215: Risk: GPU runner unavailable in CI → Mitigation: eval-smoke on CPU-Ollama for shape, full eval nightly on staging box (document runner labels).
- Line 216: Risk: testcontainers on Windows dev slow/flaky → Mitigation: Linux CI is the gate; local `test:integration` best-effort with docs.
- Line 217: Risk: Playwright flake (SSE timing) → Mitigation: `expect.poll` + event-hook waits (never fixed sleeps), quarantine policy (§17).
- Line 218: Risk: k6 48 h test impractical nightly → Mitigation: sampled extrapolation method documented + full run pre-release only.
- Line 219: Risk: ZAP noise on SPA → Mitigation: baseline (passive) nightly, active scan pre-release with tuned exclusions reviewed by sec owner.
- Line 220: Risk: anonymized data still sensitive → Mitigation: consent + anonymize tool + reviewer sign; synth-first default.
- Line 221: Risk: coverage gaming (trivial asserts) → Mitigation: review checklist requires behavior asserts (state transitions, error codes), not just call coverage.

---

## 21. Definition of done

- Line 222: Every TC-ID in §22 has an automated test (or explicit manual tag with owner + cadence) and last-run evidence.
- Line 223: Coverage ≥ 80% `internal/`; contract 100% routes; E2E 15/15 green on staging.
- Line 224: Eval baseline published; PR-path eval gate live; nightly trend graph updating.
- Line 225: Load SLOs met with attached k6 summaries; soak without growth; chaos paths demonstrated.
- Line 226: Install/upgrade/restore green on all three profiles from offline bundle.
- Line 227: Security: 0 HIGH/CRITICAL (Trivy/gosec/ZAP), contour script green, log scan clean.
- Line 228: Release report template filled once in rehearsal with all evidence links resolving.
- Line 229: Flake rate < 2%; quarantine empty; CI median PR time < 25 min.

---

## 22. Appendix: full TC index (traceability)

- Line 230: TC-ING-01 presign upload → integration + E2E-02.
- Line 231: TC-ING-02 duplicate sha → integration.
- Line 232: TC-ING-03 checksum mismatch → integration.
- Line 233: TC-ING-04 by_folder grouping → integration.
- Line 234: TC-ING-05 bad type → contract + E2E-15.
- Line 235: TC-ING-06 oversize → integration + E2E-15.
- Line 236: TC-PIPE-01 full pass → component + E2E-03.
- Line 237: TC-PIPE-02 OCR down → component (stub kill).
- Line 238: TC-PIPE-03 LLM always-500 → component (dead-letter assert).
- Line 239: TC-PIPE-04 worker kill → component (reclaim path).
- Line 240: TC-PIPE-05 idempotent enqueue → integration.
- Line 241: TC-PIPE-06 reprocess → integration/component.
- Line 242: TC-EXT-01 golden accuracy → eval (release gate).
- Line 243: TC-EXT-02 missing field null → eval-slice + component.
- Line 244: TC-EXT-03 bad quote → component.
- Line 245: TC-EXT-04 truncated JSON → component.
- Line 246: TC-EXT-05 bad enum → unit + component.
- Line 247: TC-EXT-06 bad BIN → unit.
- Line 248: TC-EXT-07 60-page merge → component + eval-slice.
- Line 249: TC-EXT-08 KZ slice → eval (≥ 85%).
- Line 250: TC-EXT-09 threshold flip → integration (direction assert).
- Line 251: TC-EXT-10 schema reprocess modes → integration (counts).
- Line 252: TC-REV-01 claim → integration.
- Line 253: TC-REV-02 claim race (50×) → integration (exactly-1-winner).
- Line 254: TC-REV-03 lease expiry → integration (fake clock).
- Line 255: TC-REV-04 ETag conflict → integration + E2E-06.
- Line 256: TC-REV-05 approve missing-required → contract.
- Line 257: TC-REV-06 correct+approve → E2E-04.
- Line 258: TC-REV-07 bbox highlight → E2E-05.
- Line 259: TC-SRCH-01 morphology → integration + E2E-07.
- Line 260: TC-SRCH-02 filters+pagination → integration + E2E-08.
- Line 261: TC-EXP-01 xlsx export → integration + E2E-09.
- Line 262: TC-EXP-02 formula guard → unit (+ integration read-back).
- Line 263: TC-SEC-01 role matrix → contract-generated.
- Line 264: TC-SEC-02 BOLA 404 → integration.
- Line 265: TC-SEC-03 admin content block → integration + E2E-14.
- Line 266: TC-SEC-04 JWT abuse → unit + integration (+ E2E-01).
- Line 267: TC-SEC-05 refresh reuse → integration (+ E2E-01).
- Line 268: TC-SEC-06 brute force → integration (+ E2E-01).
- Line 269: TC-SEC-07 injection → eval-attack (§11.3).
- Line 270: TC-SEC-08 malicious files → component + integration.
- Line 271: TC-SEC-09 sqli/xss → DAST + unit + E2E assert.
- Line 272: TC-SEC-10 contour isolation → install/security script.
- Line 273: TC-SEC-11 audit immutability → integration.
- Line 274: TC-SEC-12 webhook HMAC → integration.
- Line 275: TC-SEC-13 SSE ticket → integration (+ E2E-13 log check).
- Line 276: TC-SEC-14 log secret-scan → CI job.
- Line 277: TC-EDGE-01..12 → unit/integration/component mix per §4 table (each mapped in suites; 0-page/corrupt → component-fatal path test).
- Line 278: TC-PERF-01..05 → k6 + staging (§14.1).
- Line 279: TC-REL-01..03 → chaos + restore drills (§14.2).
- Line 280: Total indexed cases: ~75; automation target ≥ 90%, manual remainder (Excel-open eyeball, print CSS, UAT witness) explicitly tagged.

---

## 23. Tooling inventory to build (test-owned code)

- Line 281: `tools/synthdoc/main.go`: flags `--count --profile(clean|mixed|hostile|long|kz) --out testdata/synth/ --manifest manifest.jsonl`; deterministic seed flag for reproducible CI fixtures.
- Line 282: `tools/anonymize/main.go`: `--in sample.pdf --out anon.pdf` (BIN shuffle with valid checksum, names from dictionary, dates shifted ±30 d, seal kept); writes `anonymize-report.json` for consent file.
- Line 283: `tools/webhook-receiver/main.go`: listens `:8931`, verifies HMAC, stores deliveries `deliveries.jsonl`, exposes `/stats` (counts by event) for integration asserts.
- Line 284: `eval/cmd/evalrunner/main.go`: flags per §11.1; subcommands `run`, `diff <a.json> <b.json>`, `curve` (threshold sweep plot data as CSV).
- Line 285: `scripts/check-isolation.sh`: per-container `getent hosts`, `curl -m5 https://8.8.8.8`, `curl -m5 http://example.com` — exit 1 if any succeeds; `--allow-registry` build-phase exception flag.
- Line 286: `scripts/secret-scan.sh`: ripgrep patterns over log globs + `test/secret-allowlist.txt`; exit 1 on unallowlisted hit; used in CI + installer.
- Line 287: `test/load/k6/{operators.js,search.js,export.js,soak.js}` with shared `test/load/k6/lib/auth.js` (service-account login, token refresh mid-run).
- Line 288: `test/e2e/helpers/{auth.ts,seed.ts,sse.ts,download.ts}` — login state per role, batch factory, SSE waiter, presigned-downloadasserter.
- Line 289: All tools carry `--help` in Russian + `README` one-pager; tools are tested themselves (synthdoc manifest validates against golden label schema).

---

## 24. CI workflow definitions (concrete)

- Line 290: `pr-fast.yml` (on pull_request): checkout → Go setup 1.26 → `task check` (lint+unit) → testcontainers integration → contract validator → frontend (npm ci, tsc, eslint, vitest) → schemathesis-20 → trivy-fs → upload junit/coverage.
- Line 291: `eval-smoke.yml` (on pull_request paths prompt/model/schema/ocr/llm): self-hosted `eval` label → 50-doc smoke → comment PR with delta table (bot posts Markdown, blocks on >1 п.п. drop).
- Line 292: `nightly.yml` (schedule 02:00 Asia/Almaty): full eval 200 → E2E 15 (staging) → ZAP baseline → contour script → k6 smoke 5 min → push Grafana trend + channel report.
- Line 293: `release.yml` (manual dispatch `version`): build images → trivy/syft gates → bundle build → air-gap Vagrant install → full regression + PERF + chaos → assemble `reports/release-<v>.md` → require manual `go/no-go` approval job.
- Line 294: Secrets: `STAGING_URL`, `STAGING_TOKEN` (short-lived service key), `EVAL_LLM_URL` in runner env (self-hosted, never logged); PRs from forks run fast-only (no staging secrets).
- Line 295: Caching: Go modules, npm store, Docker layers, golden slice tarball (keyed by `golden/vN` hash) — target PR median < 25 min.
- Line 296: Required checks (branch protection): `pr-fast` + `eval-smoke(if-triggered)` + `contract-coverage-100%` + `codegen-check` (frontend types in sync).

---

## 25. Metrics and dashboard for quality itself

- Line 297: Track weekly: unit coverage %, integration pass %, contract route coverage %, E2E pass %, eval key-accuracy trend, hallucination trend, flake rate %, PR median minutes.
- Line 298: Grafana board `Quality` (staging Prometheus + CI push): accuracy-over-time (per model tag), threshold curve latest, load p95 trends, open defects by severity.
- Line 299: Alert: eval key-accuracy drop > 1 п.п. nightly → page model owner; flake rate > 2% → page tests owner; E2E fail → page on-call.
- Line 300: Review ritual: Monday 15-min quality standup reads the board; red items become same-day todos (spec: nightly red = first task).

---

*End of tests plan. Depends on: backend routes + seed, frontend flows, infra envs, integration fixtures. Gates every other track.*
