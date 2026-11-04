# Integration Implementation Plan — DocArchive AI

> Status: historical draft (written before most of the code existed). Its "current state" sections are stale. Current gaps and progress live in "leftover tasks/2026-11-04_plan.md" at the repo root.
> Source of truth: SAD §2 (LLM за абстракцией, OCR PaddleOCR+Tesseract, MinIO, LDAP/AD, webhooks, SSE),
> API §3 (presigned uploads, webhooks, LDAP login, exports), PRD (on-prem, AD/LDAP желательно, СЭД вне MVP).
> Repo snapshot: `OCR_BASE_URL` + `LLM_BASE_URL` config exists; `cmd/devmock` emulates both;
> no real OCR/LLM/LDAP/SЭД code; `internal/platform/storage` is the only external integration implemented.
> Goal: every external system behind a versioned interface with contract tests, fallbacks,
> and an offline-capable mock — so engines, directories, and customer systems can be swapped without
> touching domain logic.

---

## Table of contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Current state and integration map](#2-current-state-and-integration-map)
3. [Integration principles](#3-integration-principles)
4. [INT-1: OCR engines (PaddleOCR primary, Tesseract fallback)](#4-int-1-ocr-engines-paddleocr-primary-tesseract-fallback)
5. [INT-2: LLM serving (vLLM, Ollama, OpenAI-compatible)](#5-int-2-llm-serving-vllm-ollama-openai-compatible)
6. [INT-3: Prompt pack and schema-driven extraction contracts](#6-int-3-prompt-pack-and-schema-driven-extraction-contracts)
7. [INT-4: Object storage (MinIO S3 API)](#7-int-4-object-storage-minio-s3-api)
8. [INT-5: PostgreSQL extensions and FTS](#8-int-5-postgresql-extensions-and-fts)
9. [INT-6: LDAP/AD authentication](#9-int-6-ldapad-authentication)
10. [INT-7: Webhooks (outbound to customer systems)](#10-int-7-webhooks-outbound-to-customer-systems)
11. [INT-8: Registry import (Excel in) and exports (Excel/CSV out)](#11-int-8-registry-import-excel-in-and-exports-excelcsv-out)
12. [INT-9: Email-free notifications via SSE + audit](#12-int-9-email-free-notifications-via-sse--audit)
13. [INT-10: Observability sinks (Prometheus, Loki, OTel)](#13-int-10-observability-sinks-prometheus-loki-otel)
14. [INT-11: Future SЭД integration seam (out of MVP, designed now)](#14-int-11-future-sэд-integration-seam-out-of-mvp-designed-now)
15. [Interface registry and versioning](#15-interface-registry-and-versioning)
16. [Failure modes and fallback matrix](#16-failure-modes-and-fallback-matrix)
17. [Security across boundaries](#17-security-across-boundaries)
18. [Phased delivery and checklists](#18-phased-delivery-and-checklists)
19. [Risks and mitigations](#19-risks-and-mitigations)
20. [Definition of done](#20-definition-of-done)
21. [Appendix: contract test matrix](#21-appendix-contract-test-matrix)

---

## 1. Goals and non-goals

### 1.1 Goals

- Line 1: Freeze HTTP contracts for OCR and LLM so PaddleOCR/vLLM can be replaced (Ollama today, KazLLM tomorrow) by config only.
- Line 2: Deliver prompt pack v1 for `force_majeure` (classify + extract) with injection guards, quote grounding, and eval-gated changes.
- Line 3: Harden MinIO usage (presigned flows, layouts, quotas) so 3 000-doc archives never transit the API.
- Line 4: Integrate LDAP/AD login with group→role mapping behind the same `POST /auth/login` (provider switch).
- Line 5: Ship outbound webhooks with HMAC + retries as the single MVP integration surface for СЭД/BI.
- Line 6: Make Excel in/out byte-compatible with Russian Excel (import mapping + export escaping).
- Line 7: Keep every integration testable offline: devmock + testcontainers + recorded fixtures (no internet in CI).
- Line 8: Document the future SЭД seam (inbound API-key + outbound webhook schemas) without building it.
- Line 9: Bound latency/throughput per integration with SLOs and fallback paths in the matrix (§16).
- Line 10: All secrets/URLs via env; zero hardcoded endpoints; `devmock` remains the default for dev/test.

### 1.2 Non-goals

- Line 11: No training or fine-tuning of OCR/LLM models in this plan (eval selects among existing weights).
- Line 12: No bidirectional SЭД sync in MVP (registry-import is file-based; webhooks are event-based).
- Line 13: No ЭЦП (digital signature) integration — explicitly out of MVP scope.
- Line 14: No cloud OCR/LLM APIs (would violate closed-contour requirement ADR-003).
- Line 15: No SMTP/IMAP/SMS gateways (notifications are SSE + audit + webhooks only).
- Line 16: No Keycloak/SSO broker in MVP (LDAP direct bind; SSO is a documented follow-up).
- Line 17: No multi-model ensemble (one active model + one fallback profile).

---

## 2. Current state and integration map

- Line 18: `config.OCR{BaseURL, Timeout 5m}` and `config.LLM{BaseURL, Model, APIKey, Timeout 3m}` — env wiring exists, no clients yet.
- Line 19: `cmd/devmock`: `POST /v1/chat/completions` (OpenAI shape, fixture override via `DEVMOCK_LLM_FIXTURE`), `GET /v1/models`, `POST /ocr` (lines+bbox+confidence) — the standing contract double.
- Line 20: `internal/platform/storage/storage.go` — MinIO client (verify presign methods during INT-4).
- Line 21: `internal/platform/postgres/*` — pool + goose embed; FTS indexes already in `00001_init.sql` (russian + simple).
- Line 22: Identity module: no LDAP client; `users.source local|ldap` column ready; login route not yet implemented.
- Line 23: `configs/extraction-schemas/` empty — prompt pack has no home yet.
- Line 24: `seed/` empty — no import fixtures; `test/testdata/` exists (inspect during INT-8).
- Line 25: Compose: `devmock:8090` wired as `OCR_BASE_URL` + `LLM_BASE_URL` for app profile; `ollama` profile stub exists, no vLLM, no PaddleOCR service.
- Line 26: No webhook dispatcher, no SSE hub, no export renderer, no Excel parser in `go.mod` (add `xuri/excelize`, `santhosh-tekuri/jsonschema` when needed).
- Line 27: Integration boundary count: 8 external systems (OCR×2, LLM, S3, PG-ext, LDAP, webhooks, Excel) + 3 sinks (metrics/logs/traces).
- Line 28: All integrations must pass closed-contour test: block egress, everything still works (TC-SEC-10).

---

## 3. Integration principles

- Line 29: Port-and-adapter: domain defines `Recognizer`, `ChatCompleter`, `BlobStore`, `Directory`, `EventSink` interfaces; `infrastructure/` holds exactly one adapter per backend.
- Line 30: Config-driven selection: `OCR_BACKEND=paddle|tesseract|mock`, `LLM_BACKEND=vllm|ollama|mock` (all OpenAI-compatible HTTP; no SDK lock-in).
- Line 31: Timeouts + budgets per call (OCR 5 min/job, LLM 3 min/job, LDAP 5 s, webhook 10 s) with one idempotent retry where safe.
- Line 32: Record/replay: every adapter gets `testdata/fixtures/<integration>/*.json` request/response pairs; CI runs adapters against replays, nightly runs against real services in staging.
- Line 33: No domain import of adapter packages; `app` wires adapters; integration tests target adapters + service flows.
- Line 34: Structured errors: each adapter maps transport failures to `ErrDependencyUnavailable{component}` (→ API 503 with `details.component`) vs `ErrValidation` (→ 422, no retry).
- Line 35: PII discipline: document text crosses only OCR/LLM/MinIO/PG boundaries inside the contour; never in webhook payloads beyond IDs + outcome enums unless allowlisted.
- Line 36: Version pin: every external image/model/dataset pinned by digest + recorded in bundle manifest (infra plan).
- Line 37: Prompt/config as code: prompts, JSON Schemas, field hints, and eval thresholds live in git (`configs/extraction-schemas/force_majeure/vN/`), reviewed like code.

---

## 4. INT-1: OCR engines (PaddleOCR primary, Tesseract fallback)

### 4.1 Service contract (backend ↔ engine)

- Line 38: Transport: HTTP POST `http://ocr:8866/predict` (Paddle custom) normalized by adapter; Tesseract runs as sidecar `POST http://tesseract:8888/ocr` or in-process fallback — decide in spike (recommendation: sidecar keeps worker image distroless).
- Line 39: Request: `{image_b64 | image_url_presigned, lang_hint: "ru"|"kk"|"auto", dpi: 300, options: {deskew: true, denoise: true}}`.
- Line 40: Response (normalized): `{pages: [{page_no, width, height, lines: [{text, bbox:[x,y,w,h], confidence}], confidence, lang}], engine: "paddle-3.1", model_rev}`.
- Line 41: Error mapping: 4xx (bad image) → fatal (document `failed/unreadable_file`); 5xx/timeout → retriable job; low mean confidence (< 0.5) → auto-fallback to Tesseract once.
- Line 42: Language: `rus` default; Kazakh detection heuristic (қ ғ ң ө ұ ү і һ) → mark `lang=kaz`, route KZ-heavy pages to `kaz` model on retry.

### 4.2 Preprocessing inputs

- Line 43: Worker renders PDF → PNG 300 DPI (backend plan); engine must also accept JPEG/PNG/TIFF directly for single-image docs.
- Line 44: Deskew/denoise/binarize: engine-side when available, else worker-side OpenCV step (decision logged in ADR-010 to be written).
- Line 45: Stamp-heavy pages: adapter requests `remove_seal_background: true` flag where engine supports it; else passes through (accuracy risk tracked in eval slice).

### 4.3 Acceptance

- Line 46: Golden OCR slice: line-level CER ≤ 5% on clean scans, ≤ 12% on poor scans (measured by eval, tests plan).
- Line 47: Fallback trigger verified: paddle 500 → tesseract result persisted with `engine` recorded.
- Line 48: Malicious inputs (zip-bomb, polyglot, 0-page PDF) rejected before engine call (worker) + engine timeout contained (no worker goroutine leak).

### 4.4 Files and tasks

- Line 49: New `internal/modules/ocr/infrastructure/{recognizer.go,paddle.go,tesseract.go,mock.go}` + `testdata/fixtures/ocr/*.json` (clean/stamp/kz/corrupt).
- Line 50: Compose service `ocr` (infra plan) exposes `/predict` + `/health`; worker `OCR_BASE_URL` points there in pilot, devmock in dev.
- Line 51: Contract test: adapter × {paddle stub, tesseract stub, devmock} asserting normalized shape + bbox ranges + confidence bounds.

---

## 5. INT-2: LLM serving (vLLM, Ollama, OpenAI-compatible)

### 5.1 Serving contract

- Line 52: Transport: OpenAI-compatible `POST {LLM_BASE_URL}/chat/completions` with `model`, `messages[{role,content}]`, `temperature: 0`, `response_format: {type: "json_object"}`.
- Line 53: Backends: vLLM (GPU, default `Qwen2.5-14B-Instruct`), Ollama (CPU pilot, `qwen2.5:7b-instruct`), devmock (dev/CI unit paths).
- Line 54: Timeouts: 3 min per call (config `LLM_TIMEOUT`); one retry on truncated JSON (`finish_reason=length` or parse error) with `max_tokens` bump; then job retry (retriable).
- Line 55: Token accounting: record `prompt_tokens/completion_tokens` when present; estimate `len/4` otherwise; expose `llm_tokens_total{model}`.
- Line 56: Concurrency: worker-llm slots = vLLM `--max-num-seqs` (default 4); never exceed or tail latency explodes.

### 5.2 Model selection and eval gate

- Line 57: Candidates: Qwen2.5 7B/14B/32B Instruct, Llama 3.x, KazLLM (KZ slice); decision ADR-008 resolved by eval on 50 docs (spec gate ≥ 85% before MVP build-out).
- Line 58: Every model swap or quantization change requires full `evalrunner` on golden set (tests plan); regression > 1 п.п. on any key field blocks promotion.
- Line 59: Weights vendored in offline bundle with SHA256; loader verifies before vLLM start (infra plan).

### 5.3 Structured output discipline

- Line 60: System prompt fixed (versioned file); user content = schema + hints + numbered OCR pages, wrapped in explicit `<DOCUMENT_DATA>` delimiters.
- Line 61: Model must return ONLY JSON matching active `json_schema`; extra keys ignored with warning metric `llm_schema_extra_keys_total`.
- Line 62: Missing field → explicit `null` (never invented); invented values caught by quote-grounding (backend plan) and counted as hallucinations (eval).
- Line 63: Injection corpus: `eval/security/injection/*.txt` ("ignore instructions…", fake outcome, prompt exfiltration) must not alter outputs (TC-SEC-07).

---

## 6. INT-3: Prompt pack and schema-driven extraction contracts

### 6.1 Layout (`configs/extraction-schemas/force_majeure/vN/`)

- Line 64: `schema.json` (draft 2020-12, mirrors openapi `ExtractionSchemaInput.json_schema` for v1).
- Line 65: `prompts/classify.system.txt`, `prompts/classify.user.tmpl` (Go template: `{{.Pages}}`, `{{.DocTypes}}`).
- Line 66: `prompts/extract.system.txt`, `prompts/extract.user.tmpl` (`{{.Schema}}`, `{{.Hints}}`, `{{.Pages}}`, `{{.Lang}}`).
- Line 67: `field_hints.yaml` (per-field guidance, e.g. outcome cue phrases «признать форс-мажорными»).
- Line 68: `thresholds.yaml` (`confidence_threshold: 0.85`, per-field overrides, e.g. outcome 0.9).
- Line 69: `README.md` (field catalog in RU, closed vocabularies for outcome/circumstance with KZ labels).

### 6.2 Change control

- Line 70: Prompt/schema/hint edits are PRs with `eval` label; CODEOWNERS requires eval report artifact.
- Line 71: Version bump = new directory `vN+1` + DB `extraction_schemas` row; old versions immutable and re-runnable for regression.
- Line 72: Activation with `reprocess` mode fans out jobs (backend plan); integration plan owns the prompt diff + expected metric delta note in PR template.

---

## 7. INT-4: Object storage (MinIO S3 API)

### 7.1 Buckets and keys

- Line 73: Single bucket `docarchive`; keys: `raw/{batch}/{upload}/{safe_filename}`, `pages/{doc}/{page:04d}.png`, `ocr/{doc}.json`, `exports/{export_id}.{xlsx,csv}`, `tmp/{date}/{rand}`.
- Line 74: Filename sanitization shared lib (`internal/platform/storage/keys.go`): strip `../`, NUL, control chars; truncate 200 chars; preserve extension allowlist; Cyrillic/emoji preserved in metadata, ASCII-folded in key suffix.

### 7.2 Presigned flows

- Line 75: PUT tickets: 30 min TTL, `Content-Type` enforced, `Content-Length` range 1 B–200 MiB; frontend PUTs directly (backend never proxies bytes).
- Line 76: GET tickets: pages 15 min, exports 24 h, originals 15 min; `response-content-disposition` set for downloads.
- Line 77: Complete-path verification: backend `HEAD` + size/sha check before creating `documents` rows (checksum mismatch → `rejected` entry, TC-ING-03).

### 7.3 Resilience

- Line 78: Health: `storage.Ping` (list buckets) backs `/readyz`; outage → 503 `dependency_unavailable{component: minio}`, jobs wait (no busy fail).
- Line 79: Quotas: 80% warn alert, 95% reject new PUTs with 413 + banner (backend maps `NoSpace`).
- Line 80: Multipart large files: S3 multipart for > 64 MiB (frontend or backend worker; decide: frontend single-PUT ≤ 200 MiB suffices in MVP, multipart deferred).

---

## 8. INT-5: PostgreSQL extensions and FTS

- Line 81: Extensions: `pg_trgm` (migration 00004) for fuzzy org-name matching in link-case; `unaccent` optional for search normalization (evaluate: Kazakh chars must survive — test before enabling).
- Line 82: FTS configs: `russian` (cases + pages-ru index) and `simple` (pages-kz fallback); query planner uses both, merges by rank.
- Line 83: Dictionary check: verify `to_tsvector('russian', …)` handles Kazakh text without error (stores, lower rank) — covered by integration test with KZ fixture.
- Line 84: Migrations run via goose embed on api start + `migrate` Job pre-upgrade in K3s (no manual psql in customer hands).
- Line 85: Connection discipline: adapters share the pool; no per-integration superuser; app role least-privilege (infra plan §18).

---

## 9. INT-6: LDAP/AD authentication

### 9.1 Flow

- Line 86: `POST /auth/login {login, password, provider: "ldap"}` → adapter binds service account → searches `(sAMAccountName={login})` → rebinds as user to verify → reads groups → maps to role → issues same JWT/refresh pair with `provider: ldap`.
- Line 87: Mapping: `LDAP_GROUP_ROLE_MAP_JSON` e.g. `{"DocAI-Operators": "operator", "DocAI-Admins": "admin"}`; no match → deny with `forbidden` + audit event.
- Line 88: Local fallback: users with `source=ldap` cannot log in via `provider=local` (prevents bypass when AD down — or allow with cached hash? decide: deny, show "use VPN/AD" message; document).

### 9.2 Resilience and security

- Line 89: Timeouts 5 s connect / 5 s search; AD unreachable → 503 `dependency_unavailable{component: ldap}` (not 401, to distinguish).
- Line 90: TLS: LDAPS 636 required in prod; StartTLS optional flag; cert verification on (no `InsecureSkipVerify` even in dev compose — use test LDAP with valid test cert).
- Line 91: No password logging; bind DN/key in K8s secret; test AD via `test/integration` OpenLDAP container (not customer DC).
- Line 92: Lockout still applies (5 fails → 423) to slow enumeration; identical timing for unknown vs bad-password (no oracle).

---

## 10. INT-7: Webhooks (outbound to customer systems)

### 10.1 Contract

- Line 93: `POST /webhooks {url, events[], secret}` (admin); delivery `POST url {id, type, created_at, data}` + `X-Signature: sha256=HMAC(secret, body)`.
- Line 94: Events: `document.status_changed`, `review_task.created`, `case.indexed`, `batch.completed`, `export.ready` (payloads versioned `v1`, additive only).
- Line 95: Customer verification snippet (Go + Python + 1C/HTTP-connector pseudo) published in `docs/integrations/webhooks.md` (new file, RU).

### 10.2 Delivery semantics

- Line 96: At-least-once, 8 retries exponential (10 s → ~6 h span), 10 s timeout; `last_delivery_status` recorded; poison endpoints alert but never block pipeline.
- Line 97: Ordering: per-entity best-effort (no global ordering guarantee; consumers key on `(entity_id, updated_at)`).
- Line 98: Allowlist: http allowed only in dev; prod requires https (or http to RFC1918 with explicit flag for on-prem СЭД without TLS — logged decision).
- Line 99: Test double: `tools/webhook-receiver/` tiny Go server asserting HMAC (used in integration tests + customer onboarding).

### 10.3 Payload minimization

- Line 100: Default payload: IDs + enums + timestamps + links (presigned where needed); full OCR text NEVER in webhooks.
- Line 101: `case.indexed` includes filled key fields (registry data the customer already owns) — allowlisted in `docs/integrations/data-sharing.md` with IБ sign-off line.

---

## 11. INT-8: Registry import (Excel in) and exports (Excel/CSV out)

### 11.1 Import (`POST .../registry-import`)

- Line 102: Parse `.xlsx` (excelize): sheet select, header row, column-letter mapping (`{case_number: B, applicant: C, …}`), 50k-row cap, streaming read.
- Line 103: Validation: per-row BIN/date/outcome checks; error report xlsx returned (`import-errors-{id}.xlsx` with row + reason) — new endpoint artifact, link in batch detail.
- Line 104: Matching: exact `case_number` → stage for link-case reconciliation; no auto-delete of anything; mismatches surfaced in UI diff (frontend plan).
- Line 105: Encoding: never assume cp1251; `.csv` import out of MVP (xlsx only) to avoid delimiter hell.

### 11.2 Export (`POST /exports` → job → MinIO)

- Line 106: Columns selectable; `include_source_links` appends presigned page URLs (TTL = export TTL).
- Line 107: xlsx via excelize streaming: header freeze, auto-filter, date/number formats (`DD.MM.YYYY`, BIN as text to preserve leading zeros), column widths, print titles.
- Line 108: Formula-guard: prefix `= + - @` cells with `'` (TC-EXP-02); CSV: UTF-8 BOM + `;` delimiter option for RU Excel (config `EXPORT_CSV_DELIMITER`, default `,` with docs).
- Line 109: 3 000-row SLO ≤ 2 min (streaming cursor, no full-matrix in RAM); progress via job → SSE `export.ready`.

---

## 12. INT-9: Email-free notifications via SSE + audit

- Line 110: All user-facing events flow through SSE (`document.status_changed`, `batch.progress`, `export.ready`) — no SMTP integration to deploy or secure.
- Line 111: `Last-Event-ID` replay (15 min ring) covers refresh/reconnect; webhook path covers system-to-system.
- Line 112: Audit log is the non-repudiation trail for every cross-boundary mutation (field correction, approve, export, key issue) — integrator queries via `GET /audit-log`.
- Line 113: Clock discipline: all events UTC RFC3339; frontend renders Asia/Almaty (frontend plan).

---

## 13. INT-10: Observability sinks (Prometheus, Loki, OTel)

- Line 114: Prometheus pull: backend exposes `/metrics` (spec series); engines expose their own (`vllm:/metrics`, paddle `/metrics` if available else blackbox probe).
- Line 115: Loki push: stdout JSON logs via Promtail; label set `{app, mode, kind}` only (no per-document labels — cardinality!).
- Line 116: OTel: optional OTLP exporter; trace context injected into job payloads (`trace_id`) so OCR/LLM spans join the pipeline trace.
- Line 117: Engine health SLOs surfaced as `engine_up{component}` (1/0) feeding `/readyz` and `dependency_unavailable` mapping.

---

## 14. INT-11: Future SЭД integration seam (out of MVP, designed now)

- Line 118: Inbound: service-account API keys with `documents:write/cases:read` scopes + IP allowlist; integrator polls `GET /cases?sort=-updated` or subscribes webhooks (no SЭД-specific endpoints in MVP).
- Line 119: Outbound: webhook `case.indexed` payload includes stable `case_number` + `document_ids` so СЭД can link back via `GET /cases/{id}`.
- Line 120: Mapping guide stub `docs/integrations/sed-seam.md` (RU): auth, idempotency-key usage, ETag discipline, rate limits, support contacts — 2 pages, no code.
- Line 121: Explicit deferral log: ЭЦП signing, SЭД-native attachments, and duplex sync are v2; MVP file-exchange via Excel remains.

---

## 15. Interface registry and versioning

- Line 122: Registry file `internal/platform/contracts/doc.go` (new): lists every external interface, owner module, version, fixture dir, SLO.
- Line 123: Table:

| ID | Interface | Adapters | Version | Fixtures | SLO |
|----|-----------|----------|---------|----------|-----|
| Line 124: OCR-1 | `ocr.Recognizer` | paddle, tesseract, mock | v1 | `testdata/fixtures/ocr/` | p95 < 2 s/page, CER §4.3 |
| Line 125: LLM-1 | `llm.ChatCompleter` | vllm, ollama, mock | v1 (OpenAI chat) | `testdata/fixtures/llm/` | p95 < 30 s/extract, JSON-valid ≥ 99% |
| Line 126: S3-1 | `storage.BlobStore` | minio, (aws-s3 compat) | S3 SigV4 | minio testcontainer | presign < 50 ms, PUT 200 MiB ok |
| Line 127: PG-1 | SQL via pgx | postgres:16 | SQL | migrations + testcontainer | list p95 < 100 ms |
| Line 128: LDAP-1 | `identity.Directory` | ad/ldap, stub | LDAPv3 | openldap container | bind p95 < 500 ms |
| Line 129: WH-1 | webhook dispatch | http+HMAC | payload v1 | receiver stub | delivery ≥ 99% at 2xx endpoints |
| Line 130: XLSX-1 | excelize in/out | — | — | `test/testdata/xlsx/` | 3k rows ≤ 2 min |
- Line 131: Breaking change rule: new adapter version → new fixture dir + dual-run in staging for one release before cutover.

---

## 16. Failure modes and fallback matrix

- Line 132: OCR primary 5xx/timeout → retry job (backoff) → after 1 low-confidence pass → Tesseract fallback → still failing after 5 → `dead` + `failed` doc + alert.
- Line 133: OCR 4xx (bad image) → fatal immediately (`unreadable_file`), no retry burn.
- Line 134: LLM 5xx/timeout → retry; truncated JSON → one inline retry with bigger `max_tokens` → then job retry.
- Line 135: LLM 4xx (bad prompt/schema) → `dead` + alert (prompt bug, not transient) — never infinite-retry a deterministic 422.
- Line 136: MinIO down → API presign 503, workers park jobs (run_after bump, no attempt burn? decide: burn attempt but long backoff — document).
- Line 137: PG down → readiness fails, workers reconnect with backoff, no job loss (jobs are rows).
- Line 138: LDAP down → login 503 `ldap`, local users unaffected, running sessions unaffected.
- Line 139: Webhook endpoint down → retries 8×, then alert; pipeline unaffected.
- Line 140: vLLM OOM → runbook: drop to 7B profile, re-eval, record accuracy delta; infra autogrant no new GPU without sign-off.
- Line 141: Clock skew (> 30 s vs NTP) → installer blocks; runtime emits `clock_skew` warning metric (JWT failures spike otherwise).

---

## 17. Security across boundaries

- Line 142: OCR/LLM traffic: mTLS or cluster-internal plain HTTP behind NetworkPolicy (no internet route); API keys for engines rotated via env (no baked creds).
- Line 143: MinIO: app-scoped credentials, SSE-S3, presigned URLs short-lived; never log full URLs (log key prefix only).
- Line 144: LDAP: LDAPS verify-on, service bind DN least-privilege (read users/groups only), no password caching.
- Line 145: Webhooks: HMAC-SHA256, secret ≥ 16 chars, TLS in prod, payload minimization (§10.3), consumer IP allowlist optional.
- Line 146: Excel: billion-laughs guard (row/col caps, shared-string cap), macro strip (xlsx has none, but reject `.xlsm`), formula-escape on export.
- Line 147: Prompt boundary: engine never receives secrets; JWT/API keys never in prompts; OCR text never in logs/metrics labels.
- Line 148: Supply chain: engine images + weights pinned + scanned (Trivy) + SBOM in bundle (infra plan).

---

## 18. Phased delivery and checklists

### Phase N0 — Contracts + doubles (week 1, parallel backend B0)

- Line 149: Interfaces frozen before any real engine is procured; devmock is the reference.

- [ ] Line 150: Write `internal/platform/contracts/doc.go` registry + adapter selection via `OCR_BACKEND/LLM_BACKEND` env.
- [ ] Line 151: Define `ocr.Recognizer` + `llm.ChatCompleter` interfaces with typed errors (`Unavailable` vs `Invalid`).
- [ ] Line 152: Extend devmock: `/predict` alias for `/ocr`, error-injection flags (`DEVMOCK_FAIL=ocr500|llm_truncate|slow`), latency knob.
- [ ] Line 153: Create fixture dirs + 5 OCR fixtures (clean/poor/stamp/kz/corrupt) + 6 LLM fixtures (ok/missing-quote/truncated/bad-enum/kz/injection).
- [ ] Line 154: Scaffold `configs/extraction-schemas/force_majeure/v1/` (schema+hints+thresholds+2 prompts+README).
- [ ] Line 155: Add `excelize` + `jsonschema` deps (pin, `go mod tidy`, vuln check).

### Phase N1 — OCR + storage hardening (week 2, parallel backend B3-ocr)

- [ ] Line 156: Implement `paddle` adapter (request/response map, timeout, engine label) + contract test vs stub.
- [ ] Line 157: Implement `tesseract` sidecar adapter + fallback trigger (confidence < 0.5 or paddle 5xx once).
- [ ] Line 158: Implement storage `keys.go` sanitizer + presign TTLs + HEAD-verify path + unit tests (emoji/255-char/`../`).
- [ ] Line 159: Compose `ocr` service (infra assists) + `OCR_BACKEND` switch verified dev↔staging.
- [ ] Line 160: Record real-engine fixtures in staging (10 pages) into `testdata/fixtures/ocr/real/` (git-lfs? decide: keep < 5 MiB in git).

### Phase N2 — LLM + prompts + eval gate (weeks 3–4, parallel backend B3-llm)

- [ ] Line 161: Implement OpenAI-compatible client (retries, truncation bump, token accounting) + vLLM/ollama profiles.
- [ ] Line 162: Finalize classify + extract prompts (RU, with KZ cue coverage) + `field_hints.yaml` from client glossary.
- [ ] Line 163: Implement quote-grounding normalizer shared by backend + eval (`quotes.go`: whitespace/quotes/case fold).
- [ ] Line 164: Run 50-doc model shootout (7B vs 14B) → record ADR-008 decision + thresholds per field.
- [ ] Line 165: Build injection corpus (10 docs) + assert no instruction-following (TC-SEC-07 green).

### Phase N3 — Directory + webhooks + Excel (week 5, parallel backend B4/B5)

- [ ] Line 166: Implement LDAP adapter (bind/search/map) + OpenLDAP testcontainer + group-map test.
- [ ] Line 167: Implement webhook dispatcher (HMAC, retries, status) + `tools/webhook-receiver` stub.
- [ ] Line 168: Write `docs/integrations/webhooks.md` (RU, verify snippets) + `data-sharing.md` allowlist.
- [ ] Line 169: Implement xlsx import (mapping, caps, error-report xlsx) + export (streaming, formula-guard, `;`-option).
- [ ] Line 170: Write `docs/integrations/sed-seam.md` stub (2 pages, no code).

### Phase N4 — Staging proof + closed-contour (week 6)

- [ ] Line 171: Deploy all adapters to staging (real Paddle + vLLM + MinIO + OpenLDAP) — nightly eval green.
- [ ] Line 172: Run egress-deny script (TC-SEC-10) with real engines — all green, no external calls (packet capture note).
- [ ] Line 173: Chaos: kill OCR mid-batch, kill vLLM mid-extract, expire MinIO creds — matrix §16 paths observed + logged.
- [ ] Line 174: Rotate engine API keys + LDAP bind pw on staging without restart-loss (doc steps).
- [ ] Line 175: Freeze interface versions v1 + tag `int-v1`; open v2 notes (SЭД duplex, ЭЦП).

---

## 19. Risks and mitigations

- Line 176: Risk: PaddleOCR KZ accuracy poor → Mitigation: Tesseract `kaz` fallback + eval KZ slice gates release; KazLLM later.
- Line 177: Risk: vLLM VRAM exceeds customer GPU → Mitigation: 7B-Ollama pilot profile + quantized options matrix in runbook.
- Line 178: Risk: OpenAI API drift in self-hosted servers → Mitigation: pin server versions; contract tests assert `choices[0].message.content` shape.
- Line 179: Risk: Excel files from client are `.xls`/cp1251 → Mitigation: detect + convert-or-reject with clear message; import dialog states xlsx-only.
- Line 180: Risk: AD schema differs (fields/groups) → Mitigation: mapping fully config-driven + staging bind test before pilot.
- Line 181: Risk: webhook consumer expects SOAP → Mitigation: payload is plain JSON over HTTPS; SOAP adapter is integrator's scope, documented.
- Line 182: Risk: engine latency blows 48 h SLO → Mitigation: throughput math in tests plan (pages/s × docs) re-run per engine; scale OCR horizontally (CPU-cheap).

---

## 20. Definition of done

- Line 183: Every interface in §15 has 2+ adapters (real + mock/stub) selectable by env, with fixtures.
- Line 184: OCR fallback demonstrated (forced paddle-500 → tesseract result recorded).
- Line 185: LLM truncation-retry demonstrated (fixture) without job failure.
- Line 186: LDAP login works against OpenLDAP container with group mapping; local unaffected when LDAP down.
- Line 187: Webhook HMAC verified by stub receiver; 8-retry path observed in test (compressed timers).
- Line 188: xlsx round-trip: import mapping + export open in Excel (CI `excelize` read-back) with formula-guard test.
- Line 189: Closed-contour run green: all integrations operate with egress denied.
- Line 190: Prompt pack v1 tagged; eval gate wired (any prompt/model change runs golden set in CI).
- Line 191: `docs/integrations/{webhooks,data-sharing,sed-seam}.md` written in Russian and reviewed.

---

## 21. Appendix: contract test matrix

- Line 192: OCR adapter × {clean, poor, stamp, kz, corrupt, empty} → asserts normalized lines/bbox/confidence/lang/engine label.
- Line 193: LLM client × {ok, missing-quote, truncated, bad-enum, bad-bin, kz, injection} → asserts parse/validate/retry/grounding outcomes.
- Line 194: Storage × {put/get/head/presign-expiry/quota-simulated} → asserts TTLs + sanitization + 503 mapping.
- Line 195: LDAP × {bind-ok, bad-pw, unknown-user, no-group-match, server-down} → asserts 200/401/403/503 mapping + audit events.
- Line 196: Webhook × {2xx, 500×8, timeout, bad-secret-at-receiver} → asserts retries + HMAC + status recording.
- Line 197: XLSX import × {valid, missing-cols, bad-bin-row, 50k-cap, xlsm-reject} → asserts staged rows + error-report artifact.
- Line 198: XLSX export × {3k rows, formula-cells, kz-text, `;`-delimiter} → asserts open + values + timing.
- Line 199: FTS × {ru-morphology, quoted-phrase, kz-query, mixed} → asserts hit + highlight + scope union.
- Line 200: SSE+webhook jointly: one `case.indexed` event appears in both SSE stream and webhook receiver exactly once (dedupe note).
- Line 201: Total: ~45 contract cases; each < 2 s with doubles, nightly against real services in staging.

---

## 22. Local development wiring (compose + env)

- Line 202: Dev default: `OCR_BASE_URL=http://devmock:8090`, `LLM_BASE_URL=http://devmock:8090/v1`, `LLM_MODEL=mock`, `OCR_BACKEND=mock`, `LLM_BACKEND=mock` — zero GPU, full pipeline green.
- Line 203: Real-OCR dev: `task infra:up:ocr` (new profile) swaps `OCR_BASE_URL=http://ocr:8866` + `OCR_BACKEND=paddle`; devmock still serves LLM.
- Line 204: Real-LLM dev: `task infra:up:llm` swaps `LLM_BASE_URL=http://localhost:11434/v1`, `LLM_MODEL=qwen2.5:7b-instruct`, `LLM_BACKEND=ollama` — needs 8 GiB RAM free.
- Line 205: Both-real dev: compose profiles `ocr,llm` together; `DEVMOCK_*` overrides disabled; eval-smoke (5 docs) runnable on laptop CPU in ~10 min.
- Line 206: Switching backends never requires code change — only env + container restart; adapter selection logged at worker startup (`ocr.backend=paddle`, `llm.backend=ollama`).
- Line 207: Frontend dev (`web/`, Vite proxy) talks to same `localhost:8080` api regardless of engine backends — engine swap invisible to UI.
- Line 208: Troubleshooting: `curl localhost:8090/healthz` (devmock), `curl localhost:8866/health` (paddle), `curl localhost:11434/api/tags` (ollama), `curl localhost:8000/health` (vllm).
- Line 209: Windows note: Docker Desktop WSL2 backend required for Linux engine images; `task dev` (air) runs Go natively on Windows while engines stay in Linux containers.

---

## 23. Staging validation checklist (pre-pilot)

- Line 210: All adapters `real` (paddle, vllm, minio-distributed?, openldap): `OCR_BACKEND=paddle`, `LLM_BACKEND=vllm`, LDAP enabled against test DS with prod-like schema.
- Line 211: Golden 200-doc eval green at frozen thresholds; threshold curve re-plotted and 0.85 confirmed (or change proposal with operator-capacity math).
- Line 212: Injection corpus 10/10 ignored; truncation-retry rate < 2%; schema-extra-keys rate < 0.5%.
- Line 213: Webhook receiver stub gets `case.indexed` for every indexed doc within 60 s (p95); HMAC verify 100%.
- Line 214: xlsx import of 3 000-row client-shaped registry file ≤ 5 min with error report; export 3 000 rows ≤ 2 min.
- Line 215: Egress-deny drill: `tcpdump` on staging gateway shows zero non-RFC1918 SYNs during full 200-doc run (evidence pcap hash stored).
- Line 216: Key rotation rehearsal: rotate MinIO creds + LDAP bind pw + JWT kid without pipeline loss (jobs drain, no `dead` spike).
- Line 217: Sign-off: integration owner + IБ reviewer sign `docs/integrations/staging-signoff.md` (versions pinned: engine digests, model rev, prompts hash, schema vN).

---

## 24. Customer onboarding integration guide (for integrator)

- Line 218: Week-1 inputs checklist: AD host/baseDN/group names, TLS cert + key, S3-compatible backup target (or NAS path), SMTP-free notification preference confirm, Excel registry sample (5 rows, anonymized ok).
- Line 219: Network form: customer fills `ldap.allowedCIDRs`, backup target, NTP host, proxy (if any — note: product needs direct internal routes, no upstream proxy at runtime).
- Line 220: Data-sharing sign-off: which webhook fields leave the box (default IDs+enums only; registry values need IБ signature per `data-sharing.md`).
- Line 221: UAT script (20 docs, Russian): operator times per doc, injection-spot check (1 hostile doc must route to review, not auto-approve), export open in customer Excel build.
- Line 222: Handover pack: bundle VERSION, SBOM, eval summary (accuracy on customer-shaped sample if consented), runbooks printed, support contacts + SLA.
- Line 223: Post-pilot: collect missed-field samples (consented) → golden candidates for vN+1 → eval gate before next upgrade.

---

## 25. Error taxonomy and retry policy (normative)

- Line 224: Every adapter returns one of: `OK`, `Invalid` (deterministic 4xx-class: bad image, bad schema, bad mapping — no retry, job `dead` + alert), `Transient` (5xx/timeout — retry with backoff, burn attempt), `Down` (connection refused/DNS — park job with long backoff, no attempt burn? decision recorded in code comment).
- Line 225: OCR `Invalid`: 0-page PDF, encrypted PDF without password, TIFF with unknown compression, image > 100 MP (decompression-bomb guard) → document `failed/unreadable_file`.
- Line 226: OCR `Transient`: engine 500/502/503/504, timeout > 5 min, truncated JSON lines → job retry; after 5 → `dead`.
- Line 227: LLM `Invalid`: prompt exceeds `max-model-len` even after chunking (doc > 300 pages — split into two extractions? decision: `failed/too_large` with operator note), schema compiles but model returns non-object 3× → `dead` + prompt-bug alert.
- Line 228: LLM `Transient`: 429/5xx/timeout, `finish_reason=length` (one inline bump then retry), connection reset → job retry.
- Line 229: S3 `Invalid`: key not found on complete (client never PUT) → `rejected` entry, no retry; `Transient`: 503 SlowDown → backoff retry with jitter.
- Line 230: LDAP `Invalid`: bad credentials (count toward lockout), no group match (403, no retry); `Transient`: timeout/unreachable (503 `ldap`, retry once then surface).
- Line 231: Webhook `Invalid`: bad URL, unknown event (config bug — fail fast at CRUD validation, never at delivery); `Transient`: non-2xx/timeout → 8 retries then `last_delivery_status` recorded.
- Line 232: Policy test: each class has a fixture + unit test asserting the mapping; chaos suite (§N4) observes each in staging logs with `component` + `retryable` fields.
- Line 233: Dashboards: `integration_errors_total{integration,class}` counter feeds the fallback-matrix review (monthly: which transient dominates → fix or re-SLO).

---

## 26. Data contracts and PII handling across boundaries

- Line 234: Classification: `public` (IDs, enums, timestamps), `internal` (field values of registry — customer-owned), `restricted` (file bytes, OCR full text, passwords, tokens) — restricted never crosses webhook/log/metric boundaries.
- Line 235: OCR request carries page images (restricted) over cluster-internal HTTP; engine must not persist (contract clause + staging audit: engine disk inspected post-run for leaked pages).
- Line 236: LLM request carries OCR text (restricted) + schema; response carries field values (internal); prompts carry no secrets (CI grep blocks `sk-`, `dsk_live_`, `BEGIN` in `configs/`).
- Line 237: MinIO presigned URLs are bearer tokens: TTLs minimal (§7.2), single-use where possible (`complete` HEAD-verifies then URL discarded), never logged.
- Line 238: Webhook payloads: `public` by default + `internal` field values only for `case.indexed` behind IБ sign-off; `restricted` never.
- Line 239: Audit `diff` stores `internal` old/new values (needed for review history) but never file bytes or OCR text; export of audit redacts BINs to last-4 in UI display (full in DB for matching).
- Line 240: Anonymized fixtures: synth-first; any real sample passes `tools/anonymize` + human sign before entering `testdata/` or `golden/` (tests plan §5.3).
- Line 241: Retention: engine temp files purged per-request; MinIO `tmp/` 7-day lifecycle; eval prompts/responses retained 90 d for regression forensics (staging only).
- Line 242: Customer evidence: `data-sharing.md` table (field × boundary × allowed) signed per installation; deviations require new signature.

---

## 27. Glossary of integration payloads (examples)

- Line 243: OCR predict request: `{image_b64: "<png, ≤10 MiB>", lang_hint: "ru", dpi: 300, options: {deskew: true, denoise: true, remove_seal_background: true}}`.
- Line 244: OCR predict response: `{pages: [{page_no: 1, width: 2480, height: 3508, lines: [{text: "Обращение № 1245/21", bbox: [120,80,400,32], confidence: 0.98}], confidence: 0.95, lang: "ru"}], engine: "paddle-3.1", model_rev: "ru-2026.04"}`.
- Line 245: LLM chat request: `{model: "qwen2.5-14b-instruct", temperature: 0, response_format: {type: "json_object"}, messages: [{role: "system", content: "<frozen instruction v1>"}, {role: "user", content: "<schema + hints + <DOCUMENT_DATA>pages</DOCUMENT_DATA>>"}]}`.
- Line 246: LLM chat response content (stringified JSON): `{"case_number": {"value": "1245/21", "confidence": 0.97, "page_no": 1, "quote": "Обращение № 1245/21"}, "outcome": {"value": "recognized", "confidence": 0.9, "page_no": 3, "quote": "признать обстоятельства форс-мажорными"}}`.
- Line 247: Webhook delivery: `{id: "evt_...", type: "case.indexed", created_at: "2026-11-03T07:07:22Z", data: {case_id: "e8c3...", case_number: "1245/21", outcome: "recognized", documents: 4}}` + `X-Signature: sha256=<hmac>`.
- Line 248: LDAP search filter: `(&(objectClass=user)(sAMAccountName={login}))` requesting `{dn, memberOf, displayName}`; group DN compared against map values (exact DN match, case-insensitive).
- Line 249: Registry-import mapping: `{sheet: "Реестр", header_row: 1, columns: {case_number: "B", applicant: "C", filed_at: "D", counterparty: "F"}}` with letter→index validation (A..XFD).
- Line 250: Export job payload: `{export_id: "exp_...", format: "xlsx", filters: {outcome: "recognized"}, columns: ["case_number","filed_at","applicant","counterparty","outcome"], include_source_links: true}`.
- Line 251: All examples mirrored as fixtures: `testdata/fixtures/{ocr,llm}/example-v1.json` + webhook `sample-payloads/case.indexed.json` (contract tests load these verbatim).
- Line 252: Version note: payload examples tagged `v1`; additive fields allowed, renames/removals require major version + dual-run (§15).
- Line 253: Fixture freshness: re-record `example-v1.json` whenever engine minor version bumps; diff reviewed in PR (no silent shape drift).
- Line 254: Local replay: `go test ./internal/modules/ocr/... -run TestPaddleContract` runs fully offline from fixtures (no compose needed).
- Line 255: Staging parity: same tests with `-tags=live -args -engine-url=http://ocr:8866` run against real engines nightly.

---

*End of integration plan. Depends on: backend ports (§3), infra services (engines, LDAP test DS, MinIO). Feeds into: tests plan (contract + eval + chaos suites).*
