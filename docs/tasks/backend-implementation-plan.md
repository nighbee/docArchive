# Backend Implementation Plan — DocArchive AI

> Status: historical draft (written before most of the code existed). Its "current state" sections are stale. Current gaps and progress live in "leftover tasks/2026-11-04_plan.md" at the repo root.
> Source of truth: `docs/DocArchive_AI_full_spec.md` (PRD §1, SAD §2, API §3, Tests §4),
> contract: `api/openapi.yaml`, schema: `migrations/00001_init.sql`
> Repo snapshot: Go 1.26, Fiber v2, pgx v5, MinIO, goose, single binary `cmd/docarchive`
> Goal: complete, production-ready Go backend implementing 100% of `api/openapi.yaml`
> with async pipeline `preprocess → ocr → classify → extract → link_case → indexed`.

---

## Table of contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Current state inventory (live evidence)](#2-current-state-inventory-live-evidence)
3. [Target architecture](#3-target-architecture)
4. [Cross-cutting foundations](#4-cross-cutting-foundations)
5. [Module plan: identity (auth, users, API keys, LDAP)](#5-module-plan-identity-auth-users-api-keys-ldap)
6. [Module plan: ingest (batches, uploads, registry import)](#6-module-plan-ingest-batches-uploads-registry-import)
7. [Module plan: pipeline + queue + scheduler](#7-module-plan-pipeline--queue--scheduler)
8. [Module plan: OCR worker](#8-module-plan-ocr-worker)
9. [Module plan: extraction worker (classify + extract + validation)](#9-module-plan-extraction-worker-classify--extract--validation)
10. [Module plan: review queue](#10-module-plan-review-queue)
11. [Module plan: registry, cases, search, stats, exports](#11-module-plan-registry-cases-search-stats-exports)
12. [Module plan: schema versioning](#12-module-plan-schema-versioning)
13. [Module plan: audit, events (SSE), webhooks](#13-module-plan-audit-events-sse-webhooks)
14. [Database, migrations, sqlc, storage](#14-database-migrations-sqlc-storage)
15. [Observability, security, performance](#15-observability-security-performance)
16. [Phased delivery plan](#16-phased-delivery-plan)
17. [Task checklists per phase](#17-task-checklists-per-phase)
18. [Risks and mitigations](#18-risks-and-mitigations)
19. [Definition of done](#19-definition-of-done)
20. [Appendix: endpoint-to-module matrix](#20-appendix-endpoint-to-module-matrix)

---

## 1. Goals and non-goals

### 1.1 Goals

- Line 1: Implement every endpoint in `api/openapi.yaml` with exact status codes and error `code` values.
- Line 2: Implement all 9 domain modules with clean boundaries (`internal/modules/*`).
- Line 3: Implement async pipeline with PostgreSQL queue (`SKIP LOCKED`), idempotent jobs, retries, dead-letter.
- Line 4: Implement worker-ocr (preprocess + OCR) and worker-llm (classify + extract + link_case) against real HTTP engines.
- Line 5: Implement review queue with claim/lease semantics, ETag concurrency, audit of every correction.
- Line 6: Implement search (Russian morphology + Kazakh simple config), stats aggregations, xlsx/csv exports.
- Line 7: Implement auth: local + LDAP, JWT access (EdDSA, 15 min) + rotating refresh (httpOnly cookie), API keys with scopes + IP allowlist.
- Line 8: Reach ≥ 80% unit coverage in `internal/`, green `golangci-lint`, zero `govulncheck` findings.
- Line 9: p95 read ≤ 300 ms, p95 write ≤ 500 ms under 20 concurrent operators (spec TC-PERF-02).
- Line 10: Archive of 3 000 docs processable within 48 h on one GPU node (throughput, not backend speed alone, but backend must not be the bottleneck).

### 1.2 Non-goals (explicitly out of backend scope)

- Line 11: No frontend code (see frontend plan); backend only serves JSON + SSE + presigned URLs.
- Line 12: No OCR engine training; backend only integrates PaddleOCR + Tesseract over HTTP.
- Line 13: No LLM training; backend only integrates vLLM / Ollama via OpenAI-compatible API.
- Line 14: No SaaS multi-tenancy; one installation = one tenant (ADR-009 deferred).
- Line 15: No handwriting recognition support in MVP.
- Line 16: No SЭД integration beyond generic webhooks + API keys.
- Line 17: No mobile clients; contract is desktop-web oriented.

### 1.3 How to read this plan

- Line 18: Each module section lists files to create, functions to implement, SQL to write, and tests to add.
- Line 19: Checklists in §17 are the executable backlog; each item maps to 0.5–2 days of work.
- Line 20: All names (`BatchProgress`, `Claim`, `dedup_key`) match existing code where it already exists.

---

## 2. Current state inventory (live evidence)

### 2.1 What already exists and works

- Line 21: `cmd/docarchive/main.go` — mode switch `api | worker-ocr | worker-llm | scheduler | migrate | all`.
- Line 22: `internal/app/app.go` — composition root, `Deps{Cfg, Log, Pool, Storage, Queue}`, `runAll` for dev.
- Line 23: `internal/app/api.go` — HTTP server bootstrap, readiness checks for postgres + storage, mounts only `ingest`.
- Line 24: `internal/app/worker.go` — queue runner skeleton; handlers are commented TODOs, no real registration yet.
- Line 25: `internal/app/scheduler.go` — leader loop, `ReclaimStuck` per kind, idempotency purge; complete for current queue shape.
- Line 26: `internal/platform/config/config.go` — env-based config, all sections present (HTTP, Postgres, S3, OCR, LLM, Worker, Review).
- Line 27: `internal/platform/queue/queue.go` — `Enqueue` (dedup via `ON CONFLICT DO NOTHING`), `Claim` (`SKIP LOCKED`), `Complete`, `Fail` (exp backoff), `ReclaimStuck`.
- Line 28: `internal/platform/queue/runner.go` + `leader.go` — worker loop + leader election (verify during implementation).
- Line 29: `internal/platform/httpserver/server.go` + `problem.go` — Fiber bootstrap + RFC 9457 problem writer (verify shape vs spec).
- Line 30: `internal/platform/postgres/postgres.go` + `migrate.go` — pool + goose embed runner.
- Line 31: `internal/platform/storage/storage.go` — MinIO/S3 client (verify presigned PUT/GET methods exist).
- Line 32: `internal/platform/logger/logger.go` — slog wrapper (JSON vs text by `LOG_JSON`).
- Line 33: `internal/modules/ingest/*` — only module with real code: `domain/batch.go`, `application/batches.go`, `infrastructure/batch_repository.go`, `transport/http/batches.go` (POST + GET batch only).
- Line 34: `migrations/00001_init.sql` — full schema: users, refresh_tokens, api_keys, extraction_schemas, batches, cases, documents, pages, extractions, review_tasks, field_corrections, exports, webhooks, idempotency_keys, jobs, audit_log (+ immutable trigger).
- Line 35: `api/openapi.yaml` — complete contract (~1165 lines), source for codegen checks.
- Line 36: `cmd/devmock/main.go` — mock LLM (`/v1/chat/completions`) + mock OCR (`/ocr`), used by local/test envs.
- Line 37: All other 8 modules contain only `transport|infrastructure|application|domain/doc.go` placeholder files.
- Line 38: `deploy/compose/docker-compose.yml` — postgres 16, minio, devmock, app profile, ollama/redis/observability profiles.
- Line 39: `deploy/docker/Dockerfile` — multi-target build (`runtime`, `devmock`), distroless runtime.
- Line 40: `web/` is empty; `seed/` is empty; `configs/extraction-schemas/` is empty; `deploy/k3s/` is empty.

### 2.2 Gap analysis (what is missing)

- Line 41: Ingest HTTP covers 2 of ~7 batch endpoints; missing: list batches, presigned uploads, complete, multipart, registry-import.
- Line 42: No identity module code at all (login, refresh rotation, logout, me, users CRUD, API keys).
- Line 43: No auth middleware, no RBAC scope checker, no rate limiting, no idempotency middleware.
- Line 44: No ETag / `If-Match` handling anywhere.
- Line 45: No document endpoints, no pages endpoint, no extraction endpoint, no reprocess endpoint.
- Line 46: No review endpoints (list, claim, correct, approve, release).
- Line 47: No cases/search/stats/exports endpoints.
- Line 48: No schemas endpoints, no audit endpoint, no events ticket/SSE, no webhooks CRUD.
- Line 49: No worker handlers registered in `runWorker`; queue exists but nothing consumes it end-to-end.
- Line 50: No OCR HTTP client, no LLM OpenAI-compatible client, no prompt builder, no JSON-schema validator for extractions.
- Line 51: No case-linking logic (applicant/bin + contract matching).
- Line 52: No export job (xlsx/csv generation + upload to MinIO).
- Line 53: No webhook dispatcher (HMAC, retries, delivery status).
- Line 54: No SSE hub (fan-out, ticket auth, Last-Event-ID replay).
- Line 55: No LDAP client; config has no LDAP section yet.
- Line 56: `seed/demo.sql` referenced by `task seed` does not exist.
- Line 57: No sqlc setup; repositories are hand-written (acceptable, but must stay consistent).
- Line 58: `extraction_schemas` table lacks `description`, `doc_types`, `confidence_threshold`, `required_fields`, `field_hints` columns that openapi `ExtractionSchemaInput` requires — needs migration `00002`.
- Line 59: `review_tasks.status` in DB is `open|claimed|approved` but API needs `open|claimed|done`; mapping or migration required.
- Line 60: `extractions.status` in DB is `pending_review|approved|superseded` but API needs `pending_review|approved|auto_approved`; mapping required.

---

## 3. Target architecture

### 3.1 Runtime topology (single binary, four roles)

- Line 61: `api` — stateless Fiber server, mounts all HTTP transports, serves `/api/v1/*`, `/healthz`, `/readyz`.
- Line 62: `worker-ocr` — consumes `preprocess` + `ocr` jobs, CPU-scaled, calls OCR engine HTTP.
- Line 63: `worker-llm` — consumes `classify` + `extract` + `link_case` jobs, GPU-bound, calls LLM HTTP.
- Line 64: `scheduler` — single leader: reclaims stuck jobs, purges idempotency keys, cleans temp files, runs nightly reports.
- Line 65: `migrate` — one-shot goose up, used by init containers and CI.
- Line 66: `all` — dev convenience only; never used in production images.

### 3.2 Module dependency rules (enforced by `golangci-lint` layer rules)

- Line 67: `domain` imports nothing except stdlib + `kernel`.
- Line 68: `application` imports `domain` + `kernel` + ports defined in `application/ports.go`.
- Line 69: `infrastructure` implements ports, may import `platform/*` (postgres, storage), never imports `transport`.
- Line 70: `transport/http` and `transport/jobs` depend on `application`, never on `infrastructure` directly.
- Line 71: `app` package is the only place that instantiates infrastructure adapters.
- Line 72: Modules never import each other directly; cross-module calls go through small interfaces wired in `app` (e.g. review needs extraction reader).
- Line 73: Shared primitives live in `internal/kernel` (`errors.go`, `page.go`); extend with `clock.go`, `etag.go`, `idempotency.go` as needed.

### 3.3 Request lifecycle

- Line 74: `request-id` middleware assigns `X-Request-Id` if absent, puts it in logger context.
- Line 75: Logger middleware logs method/path/status/latency; never logs bodies containing PII.
- Line 76: Rate-limit middleware (in-memory single-node; Redis when `REDIS_URL` set) — 600/min per user, 20/min on `/auth/login`.
- Line 77: Auth middleware resolves JWT bearer OR `ApiKey` header; loads user/service account + scopes into context.
- Line 78: RBAC middleware checks required scope per route; `admin` content restriction enforced at service layer.
- Line 79: Idempotency middleware for `POST` with `Idempotency-Key`: lookup `(user_id, key)`, replay stored response on hit.
- Line 80: Handler parses/validates input → calls `application.Service` → maps domain errors to problem+json via centralized mapper.

### 3.4 Job lifecycle

- Line 81: API writes domain rows + `Enqueue` in the same transaction wherever the step transition originates.
- Line 82: Worker `Claim`s one job, runs handler, and in one tx: persists results + `Complete`s current job + `Enqueue`s next step.
- Line 83: On error: `Fail` computes backoff `2^attempts * 30s`; after 5 attempts job → `dead`, document → `failed`.
- Line 84: Scheduler reclaims `running` jobs whose `locked_at` exceeds per-kind timeout (OCR 5 min, LLM 3 min, etc.).
- Line 85: Every state transition emits a domain event consumed by SSE broadcaster + webhook dispatcher.

---

## 4. Cross-cutting foundations

### 4.1 Config additions

- Line 86: Add `Auth` section: `JWT_EDDSA_PRIVATE_KEY_PATH`, `JWT_KID`, `ACCESS_TTL` (default 15m), `REFRESH_TTL` (default 168h).
- Line 87: Add `LDAP` section: `LDAP_ADDR`, `LDAP_BASE_DN`, `LDAP_BIND_DN`, `LDAP_BIND_PASSWORD`, `LDAP_USER_FILTER`, `LDAP_GROUP_ROLE_MAP_JSON`.
- Line 88: Add `S3` presign TTLs: `PRESIGN_PUT_TTL` (default 30m), `PRESIGN_GET_TTL` (default 15m).
- Line 89: Add `Upload` limits: `MAX_FILE_BYTES` (default 200 MiB), `MAX_FILES_PER_REQUEST` (default 500), `ALLOWED_CONTENT_TYPES` allowlist.
- Line 90: Add `RedisURL` optional for rate-limit + SSE fan-out in multi-replica mode.
- Line 91: Add `CORS_ALLOWED_ORIGINS` (empty = same-origin only in prod).
- Line 92: Extend `Worker` with per-kind concurrency knobs (`OCR_CONCURRENCY`, `LLM_CONCURRENCY`).
- Line 93: Document every new variable in `.env.example` with defaults matching compose.
- Line 94: Validate at startup: fail fast if `DATABASE_URL` empty, JWT key missing in prod, S3 bucket unreachable (warn only in dev).

### 4.2 HTTP server hardening

- Line 95: Body limit 1 MiB for JSON routes (Fiber `BodyLimit`), 200 MiB only on multipart import routes with streaming.
- Line 96: Timeouts: read 15 s, write 30 s, idle 60 s (already in config; enforce in `httpserver.New`).
- Line 97: `GET /healthz` (always 200), `GET /readyz` (checks postgres + storage ping; 503 otherwise).
- Line 98: Problem+json shape: `{type, title, status, code, detail, request_id, errors[], details{}}` matching openapi `Problem`.
- Line 99: Central `MapError(err) (status, problem)` covering: validation, not found, conflict, precondition, rate-limited, locked, dependency unavailable.
- Line 100: `X-Request-Id` echoed on every response, including errors.
- Line 101: Security headers: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store` on API.
- Line 102: CORS: allow only configured origins, `Authorization` + `Idempotency-Key` + `If-Match` in `Allow-Headers`.

### 4.3 Pagination, sorting, filtering

- Line 103: Implement `kernel/page.go` cursor as opaque base64url of `(created_at, id)`; handlers never expose raw offsets.
- Line 104: `limit` clamp 1..200, default 50; invalid → `400 bad_request`.
- Line 105: Sort allowlist per endpoint; unknown `sort` → `400`.
- Line 106: Multi-value `status` filter parsed by comma split; unknown value → `400`.
- Line 107: Date filters parsed as `YYYY-MM-DD`; invalid → `422 validation_failed` with field pointer.
- Line 108: All list queries use keyset pagination (`WHERE (created_at, id) < (cursor)`) to avoid drift on concurrent inserts.

### 4.4 ETag / If-Match

- Line 109: Documents carry `version INT`; extractions carry `version INT`; cases derive ETag from `updated_at + version`.
- Line 110: GET returns `ETag: "v<version>"` (quoted per RFC).
- Line 111: PATCH without `If-Match` → `428 precondition_required`.
- Line 112: Mismatch → `412 precondition_failed` with current ETag in response.
- Line 113: Successful PATCH increments version atomically (`UPDATE ... WHERE id=$1 AND version=$2 RETURNING`).

### 4.5 Idempotency

- Line 114: Table `idempotency_keys(user_id, key)` stores `(method, path, status_code, response)` for 24 h.
- Line 115: Middleware runs before handler for `POST /batches`, `POST /exports`, and any route declaring `Idempotency-Key` in spec.
- Line 116: Key must be UUID; malformed → `400 bad_request`.
- Line 117: Replay returns identical status + body + headers (except `Date`) without re-executing business logic.
- Line 118: Scheduler purges rows older than 24 h (already implemented; add test).

### 4.6 AuthN/Z internals

- Line 119: Passwords: argon2id (Go `golang.org/x/crypto`), parameters `m=64MB, t=3, p=2`; never log hashes.
- Line 120: JWT: EdDSA (Ed25519), `kid` header for rotation, claims `sub, role, scopes, iat, exp, jti`.
- Line 121: Refresh tokens: opaque 256-bit, stored as SHA-256 hash, family rotation; reuse of old token revokes whole family (spec TC-SEC-05).
- Line 122: Cookie: `HttpOnly; Secure (prod); SameSite=Strict; Path=/api/v1/auth; Max-Age=604800`.
- Line 123: Brute force: `failed_logins` counter, lock 15 min after 5 fails, `423 account_locked`.
- Line 124: API keys: `dsk_live_<rand>` format, prefix indexed, secret stored as hash, scopes + optional `allowed_ips` CIDR check.
- Line 125: Service accounts are `users` rows with `role='service'`; `ApiKey.user_id` FK.

---

## 5. Module plan: identity (auth, users, API keys, LDAP)

### 5.1 Domain (`internal/modules/identity/domain/`)

- Line 126: `user.go`: `User{ID, Login, DisplayName, Role, Source, Disabled}`, `Role` enum, `Can(scope)` matrix from spec table.
- Line 127: `session.go`: `RefreshFamily{ID, UserID, RevokedAt}`, token hashing helpers (interface, not impl).
- Line 128: `apikey.go`: `APIKey{ID, Prefix, Scopes, ExpiresAt, AllowedIPs}`, CIDR matching pure function.
- Line 129: Errors: `ErrInvalidCredentials, ErrAccountLocked, ErrRefreshInvalid, ErrRefreshReused, ErrForbidden`.
- Line 130: Unit tests: role×scope matrix (table-driven, 9 scopes × 5 roles), CIDR matcher, login normalization.

### 5.2 Application (`application/`)

- Line 131: `ports.go`: `UserStore`, `SessionStore`, `APIKeyStore`, `PasswordHasher`, `TokenIssuer`, `LDAPClient` interfaces.
- Line 132: `auth.go`: `Login(ctx, login, password, provider, ip)` — local verify or LDAP bind, lockout check, issue pair.
- Line 133: `Refresh(ctx, rawToken)` — hash lookup, expiry check, rotation (new family member), reuse detection → revoke family.
- Line 134: `Logout(ctx, rawToken)` — mark used/revoked.
- Line 135: `users.go`: `CreateUser` (temp password returned once), `UpdateUser` (role/status), `ListUsers`.
- Line 136: `apikeys.go`: `CreateKey` (return plaintext once), `RevokeKey`, scope validation against role.
- Line 137: Tests: refresh reuse revokes family; locked account rejects even with correct password; key creation returns plaintext only once.

### 5.3 Infrastructure (`infrastructure/`)

- Line 138: `user_repository.go`: pgx queries for users (by login, by id), failed-login increment with `FOR UPDATE` row lock.
- Line 139: `session_repository.go`: refresh token CRUD by hash, family revocation (`UPDATE ... WHERE family_id`).
- Line 140: `apikey_repository.go`: lookup by prefix then constant-time hash compare; update `last_used_at`.
- Line 141: `ldap_client.go`: stdlib LDAP bind + search; group→role mapping from env JSON; timeouts 5 s; disabled when `LDAP_ADDR` empty.
- Line 142: `password_hasher.go`: argon2id wrapper with random 16-byte salt.
- Line 143: `token_issuer.go`: Ed25519 sign/verify, `kid` support, key load from PEM file path.

### 5.4 Transport (`transport/http/`)

- Line 144: `POST /auth/login` — rate-limited 20/min/IP, sets cookie, returns `TokenResponse`.
- Line 145: `POST /auth/refresh` — reads cookie, rotates, returns new access token.
- Line 146: `POST /auth/logout` — revokes, clears cookie, `204`.
- Line 147: `GET /auth/me` — returns user + scopes + provider + last_login.
- Line 148: `GET/POST /users`, `PATCH /users/{id}` — admin only, `If-Match` on PATCH.
- Line 149: `POST /api-keys`, `DELETE /api-keys/{id}` — key plaintext logged never; only prefix in logs.
- Line 150: Middleware `RequireScope(scope)` + `RequireAnyRole(...)`; BOLA rule: missing scope on object read returns `404`, not `403` (spec TC-SEC-02) — implement via service returning `ErrNotFound` when scope lacks `documents:read`.

---

## 6. Module plan: ingest (batches, uploads, registry import)

### 6.1 Extend domain

- Line 151: `batch.go` exists — add `Close()`, `MarkCompleted(withErrors bool)` transitions + unit tests.
- Line 152: New `document.go`: `Document{ID, BatchID, CaseID, DocType, Status, SHA256, Filename, ContentType, SizeBytes, ObjectKey, PageCount, Version}` + status transition map enforcing spec state machine.
- Line 153: `upload.go`: `UploadTicket{ClientRef, UploadID, ObjectKey, ExpiresAt}`, `CompleteResult{Accepted, Rejected[], DocumentsCreated}`.
- Line 154: `registry_import.go`: `ColumnMapping{Sheet, HeaderRow, Columns}`, validation of required columns.
- Line 155: Transitions allowed: `uploaded→ocr_done→classified→extracted→{approved|in_review}→indexed`; any→`failed` (after 5 attempts); `failed→uploaded` (reprocess).

### 6.2 Application services

- Line 156: Keep `batches.go`; add `ListBatches(ctx, filter)` with cursor pagination.
- Line 157: New `uploads.go`: `RequestUploads(batchID, files[])` — validate size/type/sha format, dedup check by sha256 (`duplicate_of`), mint presigned PUT URLs (30 min TTL), persist pending upload rows (or stateless signed object keys — decide: stateless with HMAC to avoid extra table).
- Line 158: New `complete.go`: `CompleteUploads(batchID, uploadIDs[], closeBatch)` — in tx: HEAD each object in MinIO, verify sha256, create `documents` rows (grouping `one_file_one_doc` vs `by_folder`), `Enqueue(preprocess)` per document with `dedup_key`.
- Line 159: New `multipart.go`: streaming multipart handler (max 200 MiB/file), filename sanitization (`../`, NUL, emoji, 255 chars), content-type sniffing fallback.
- Line 160: New `registry_import.go`: parse xlsx (use `github.com/xuri/excelize`), map columns, upsert `cases` staging rows, report `rows_total`, enqueue `link_case` reconciliation.

### 6.3 Infrastructure

- Line 161: `batch_repository.go` exists — add `List`, `UpdateStatus`, `CountDocumentsByStatus`.
- Line 162: `document_repository.go`: CRUD + `GetBySHA256`, `List` with filters (batch, case, status list, doc_type, confidence range, dates) + keyset pagination.
- Line 163: `page_repository.go`: upsert pages with `ocr_text/lines/confidence`, `GetPage(document, pageNo)`.
- Line 164: Storage keys convention: `raw/{batch_id}/{upload_id}/{filename}`, `pages/{doc_id}/{n}.png`, `exports/{export_id}.xlsx`, `ocr/{doc_id}.json`.

### 6.4 Transport (all spec routes)

- Line 165: `POST /batches` (201 + Location), `GET /batches` (list), `GET /batches/{id}` (with progress).
- Line 166: `POST /batches/{id}/uploads` (200 tickets), `POST /batches/{id}/uploads/complete` (202).
- Line 167: `POST /batches/{id}/files` (multipart 202; 413/415 mapping).
- Line 168: `POST /batches/{id}/registry-import` (multipart xlsx + mapping JSON; 202 `{import_id, rows_total, status}`).
- Line 169: `GET /documents` (filters/sort), `GET /documents/{id}` (ETag), `PATCH /documents/{id}` (If-Match; doc_type change enqueues `extract`).
- Line 170: `GET /documents/{id}/pages/{n}` (image_url presigned GET + OCR lines/bbox).
- Line 171: `GET /documents/{id}/extraction`, `POST /documents/{id}/reprocess` (from_step enum; resets downstream rows; enqueues job).

---

## 7. Module plan: pipeline + queue + scheduler

### 7.1 Queue hardening

- Line 172: Add `priority` support to `Enqueue` signature (manual reprocess = priority 10).
- Line 173: Add `EnqueueTx` already possible via `postgres.Querier`; ensure every enqueue site passes the step's tx.
- Line 174: Add metrics hooks: increment `jobs_queued{kind}` on enqueue, observe in runner.
- Line 175: Add `KindExport` and `KindRegistryImport` handling in scheduler timeouts map.
- Line 176: Add `PurgeIdempotencyKeys` already inline; extract to method with test.
- Line 177: Load-test `Claim` contention: 16 workers × same kind, assert no double-claim (PG `SKIP LOCKED` guarantees; cover with integration test).

### 7.2 Runner

- Line 178: Verify `runner.go`: per-kind goroutine pool, poll interval, graceful shutdown on ctx cancel, panic recovery per job.
- Line 179: Add per-job `trace_id`: propagate from API `X-Request-Id` via job payload; include in all logs of the job.
- Line 180: Add OpenTelemetry spans per step (`pipeline.step{kind, attempt}`), record `step_duration_seconds`.
- Line 181: Add structured error classification: retriable (5xx, timeout) vs fatal (4xx, validation) — fatal goes `dead` immediately with document `failed`.
- Line 182: Add concurrency config per worker mode (OCR high, LLM = vLLM slots, e.g. 2–4).

### 7.3 Scheduler duties (extend existing loop)

- Line 183: Reclaim stuck jobs per kind (exists) + emit metric `jobs_reclaimed_total{kind}`.
- Line 184: Purge `idempotency_keys` older than 24 h (exists) + log count.
- Line 185: Delete orphaned MinIO temp objects older than 7 days (new: list `tmp/` prefix).
- Line 186: Nightly: recompute `cases.search_tsv` is generated — no-op; instead vacuum analyze hint + log table bloat.
- Line 187: Leader election via `leader.go` — verify lease TTL 30 s, add test with two schedulers (only one acts).

---

## 8. Module plan: OCR worker

### 8.1 Steps owned

- Line 188: `preprocess` job: download original from MinIO → detect pages (PDF page count via `pdfinfo`-like lib or `genisoimage`? prefer pure-Go `github.com/ledongthuc/pdf` or shell out to `pdftoppm` — decide in spike) → render PNG 300 DPI → normalize orientation (deskew stub in MVP: rely on engine) → upload `pages/{doc}/{n}.png` → enqueue `ocr`.
- Line 189: `ocr` job: for each page call OCR engine `POST /ocr` (devmock shape) or PaddleOCR HTTP → store `pages.ocr_text, ocr_lines, ocr_confidence, lang` → document status `ocr_done` → enqueue `classify`.

### 8.2 OCR client (`internal/modules/ocr/infrastructure/`)

- Line 190: `ocr_client.go`: interface `Recognize(ctx, imageBytes) (Lines[], Confidence, Lang, error)` with timeout 5 min.
- Line 191: Backends: `paddle` (primary), `tesseract` (fallback when paddle confidence < 0.5 or 5xx), `devmock` (when `OCR_BASE_URL` points to mock).
- Line 192: Request format versioned; store raw engine response JSON in MinIO `ocr/{doc_id}.json` for debugging (not in DB).
- Line 193: Language detection: `rus` vs `kaz` heuristic (presence of қ ғ ң ө ұ ү і) → set `pages.lang`.
- Line 194: Malicious file handling: render in subprocess with memory/time limits; zip-bomb guard (decompressed size cap 2 GiB); polyglot rejection.

### 8.3 Edge cases

- Line 195: 0-page / corrupt PDF → document `failed`, `last_error='unreadable_file'`, no retry beyond attempt 1 (fatal classification).
- Line 196: 300-page doc → stream pages, commit per 20 pages to bound memory; still one `ocr` job but chunked internally.
- Line 197: Empty page (blank) → `ocr_text=''`, confidence 1.0, skipped at extraction but page numbers preserved.
- Line 198: Upside-down scan → attempt EXIF/orientation detection; MVP logs warning, full auto-rotate is v2 (spec EDGE-02 partial).

---

## 9. Module plan: extraction worker (classify + extract + validation)

### 9.1 Classify step

- Line 199: Input: first 2 pages OCR text (truncate 6 000 chars) + active schema `doc_types` hints.
- Line 200: Prompt: fixed system instruction + user data block clearly delimited (prompt-injection guard: data never interpreted as instructions).
- Line 201: Output: `{doc_type, confidence}`; must be one of 5 enum values; else `low_confidence` → still proceeds to extract but flagged.
- Line 202: Persist `documents.doc_type, doc_type_confidence` (needs migration `00003` adding `doc_type_confidence NUMERIC`).

### 9.2 Extract step

- Line 203: Build prompt: system instruction + JSON Schema (active version) + `field_hints` + numbered pages OCR text with overlap (pages joined, 8k token chunks with 500 overlap for long docs).
- Line 204: Call LLM OpenAI-compatible `POST /v1/chat/completions` with `response_format: {type: json_object}` (structured output; `temperature: 0`).
- Line 205: Parse + validate: JSON Schema check (use `github.com/santhosh-tekuri/jsonschema`), BIN regex `^[0-9]{12}$`, ISO dates, enum `outcome`.
- Line 206: Quote grounding: every field with `source.quote` must be substring of concatenated OCR text (normalized: collapse whitespace, unify quotes `«»""`, case-insensitive for names); else `confidence=0`, status `low_confidence`.
- Line 207: Missing required fields → status stays `pending_review`, create `review_tasks` row with `reason` list (`missing_field:<f>`, `low_confidence:<f>`).
- Line 208: All-confident path: status `approved`→ but spec distinguishes `auto_approved` at API layer; store `approved` + `auto=true` flag (or map at read time by `field_corrections` absence — decide: add `auto_approved BOOL` column via migration).
- Line 209: Merge rule for chunked long docs: per-field pick value with max confidence among chunks that has valid quote.
- Line 210: Model + tokens bookkeeping: store `model`, prompt/completion tokens in `extractions` (add columns via migration) for `llm_tokens_total` metric.

### 9.3 Link-case step

- Line 211: Match order: (1) `case_number` exact → attach; (2) `applicant.bin + contract_no` → attach; (3) fuzzy applicant name (pg_trgm similarity > 0.8) → attach with `low_confidence` review flag; (4) else create new `cases` row.
- Line 212: Update denormalized `cases` columns from extraction fields (applicant/counterparty JSONB, contract_no/date/subject, circumstance, outcome, decision_basis, filed_at).
- Line 213: Registry-import reconciliation: if Excel row exists with same case_number but conflicting values → keep both, mark `has_missing_fields`, surface in UI diff (no auto-delete).
- Line 214: Emit `case.indexed` event on success.

### 9.4 LLM client details

- Line 215: `llm_client.go`: OpenAI-compatible, configurable base URL/model/key/timeout (3 min), retry once on truncated JSON, then fail job (retriable).
- Line 216: Cache: key `sha256(prompt)` in-memory LRU (or PG table `llm_cache`) to avoid re-paying for identical pages during reprocess with same schema version.
- Line 217: Token counting: approximate via `len/4` when engine omits usage; expose `llm_tokens_total` counter.
- Line 218: Devmock mode: when `LLM_MODEL=mock`, parse fixture file from `DEVMOCK_LLM_FIXTURE` (already supported by devmock).

---

## 10. Module plan: review queue

### 10.1 Semantics (must match spec exactly)

- Line 219: `GET /review-tasks` filters `status=open|claimed|done`, `assignee=me|<uuid>`, `batch_id`; default sort lowest confidence first; response includes `counts{open, claimed}`.
- Line 220: `POST .../claim` — atomic `UPDATE ... WHERE status='open'`; second claimer gets `409 task_already_claimed` with assignee in details; re-claim by owner extends lease +30 min.
- Line 221: Lease: `claimed_at + 30 min`; `scheduler` or lazy check on read releases expired claims back to `open` (decide: lazy on list/claim + nightly sweep).
- Line 222: `PATCH /extractions/{id}/fields` — requires `If-Match`; validates each value against schema; writes `field_corrections` rows + audit; corrected fields get `confidence=1.0, status=corrected`.
- Line 223: `POST .../approve` — requires claim ownership (`409 task_not_claimed_by_you`); rejects when required fields still `missing` unless listed in `missing_ok` (`422 required_fields_missing`); sets extraction `approved`, document `indexed`, updates case, emits event.
- Line 224: `POST .../release` — owner or admin returns task to `open`, clears assignee.
- Line 225: Every mutation writes `audit_log` with diff.

### 10.2 Files to create

- Line 226: `domain/review_task.go`: states + `Claim(user, now)`, `Release()`, `IsLeaseExpired(now)` pure logic + tests (incl. fake clock).
- Line 227: `application/review.go`: `List`, `Claim`, `CorrectFields`, `Approve`, `Release` with tx boundaries.
- Line 228: `infrastructure/review_repository.go`: all SQL with `FOR UPDATE` on claim path.
- Line 229: `transport/http/review.go`: all 5 routes + ETag handling.
- Line 230: Concurrency test: 50 goroutines claim same task → exactly 1 success (mirrors spec example).

---

## 11. Module plan: registry, cases, search, stats, exports

### 11.1 Cases

- Line 231: `GET /cases` filters: outcome, circumstance, applicant_bin, counterparty_bin, counterparty substring, filed_from/to, has_missing_fields; sort filed_at/case_number.
- Line 232: `GET /cases/{id}` returns fields-with-provenance + documents list; ETag.
- Line 233: `PATCH /cases/{id}` manual correction (If-Match), audited, propagates `completeness` recompute.
- Line 234: `completeness` = filled required fields / total required fields of active schema.

### 11.2 Search

- Line 235: `GET /search?q&scope=cases|pages|all` — `plainto_tsquery('russian', q)` with phrase support (`phraseto_tsquery` when quoted), `ts_rank` scoring, `ts_headline` highlight (`<em>` tags).
- Line 236: Kazakh fallback: parallel query with `simple` config on `pages_fts_simple_idx`; merge by score.
- Line 237: Scope `cases` searches `cases_search_idx`; scope `pages` searches `pages_fts_*`; `all` unions with type tag.
- Line 238: `total_estimate` via `EXPLAIN`-free fast count (use `pg_class` reltuples or capped count 1000) to avoid slow `COUNT(*)`.
- Line 239: SQL-injection proof: all via parameterized `plainto_tsquery`, never string-interpolated.

### 11.3 Stats

- Line 240: `GET /stats/summary?filed_from&filed_to&group_by=month|quarter|year` — single SQL with `date_trunc`, plus top-10 counterparties/circumstances, plus pipeline counts (`in_review`, `failed`).
- Line 241: Cache 60 s in-memory (stats change slowly); invalidate on approve events.

### 11.4 Exports (async via jobs)

- Line 242: `POST /exports` validates format/columns/filters, creates `exports` row `queued`, enqueues `export` job (priority normal), returns 202.
- Line 243: Worker streams `cases` query → builds xlsx (`excelize`) or csv (`encoding/csv`, UTF-8 BOM for Excel) → uploads to MinIO `exports/{id}.*` → marks `done` + presigned GET (TTL 24 h).
- Line 244: Formula-injection guard: prefix any cell starting with `=+-@` with `'` (spec TC-EXP-02).
- Line 245: `GET /exports/{id}` returns status/rows/download_url/expires_at.

---

## 12. Module plan: schema versioning

- Line 246: `GET /schemas` lists all versions (newest first) with `is_active` flag.
- Line 247: `POST /schemas` creates `(name, version = max+1)`, stores `json_schema` (validated as draft 2020-12), `prompt_template`, `field_hints`, `required_fields`, `confidence_threshold`, `description`, `doc_types`.
- Line 248: Old versions immutable: `UPDATE` endpoint does not exist; only create + activate.
- Line 249: `POST /schemas/{id}/activate` sets `is_active` (partial unique index already enforces one active per name) with `reprocess: none|missing_only|all` → enqueues `extract` jobs accordingly (dedup_key includes new schema version so re-runs are not skipped).
- Line 250: Extraction always records `schema_id`; reprocessing a doc on new version inserts new `extractions` row and marks old `superseded`.
- Line 251: Migration `00002` must add missing columns: `description TEXT`, `doc_types TEXT[]`, `confidence_threshold NUMERIC`, `required_fields TEXT[]`, `field_hints JSONB`.

---

## 13. Module plan: audit, events (SSE), webhooks

### 13.1 Audit

- Line 252: `audit_log` append-only enforced by trigger (exists) + `REVOKE UPDATE, DELETE` from app role in production deploy (infra plan).
- Line 253: Write helper `audit.Write(ctx, tx, actor, action, entity, entityID, diff)` called from every mutating service.
- Line 254: `GET /audit-log` filters actor/action/entity/entity_id/from/to + cursor pagination; `audit:read` scope (manager, admin).
- Line 255: Never store document text in audit `diff` — only field names + old/new values (values are registry data, allowed; file bytes never).

### 13.2 SSE

- Line 256: `POST /events/ticket` mints single-use ticket (random 256-bit, Redis or in-memory map with 30 s TTL).
- Line 257: `GET /events?ticket=` upgrades to SSE (`text/event-stream`), validates + burns ticket, supports `Last-Event-ID` replay from in-memory ring buffer (15 min).
- Line 258: Event types: `document.status_changed`, `review_task.created`, `case.indexed`, `batch.progress` (throttled: every 50 docs or 10 s), `batch.completed`, `export.ready`.
- Line 259: Multi-replica fan-out via Redis pub/sub when `REDIS_URL` set; single-node uses in-process hub.
- Line 260: Ticket auth ensures JWT never appears in URL or proxy logs (spec rationale).

### 13.3 Webhooks

- Line 261: CRUD `GET/POST /webhooks`, `DELETE /webhooks/{id}`; validate URL https (allow http only in dev), events subset, secret ≥ 16 chars.
- Line 262: Dispatcher (in scheduler or dedicated goroutine in api): on domain event, `POST` JSON `{id, type, created_at, data}` with `X-Signature: sha256=HMAC(secret, body)`, 10 s timeout, 8 retries exponential.
- Line 263: Record `last_delivery_status`; after 8 failures keep subscription but log error + metric `webhook_delivery_failed_total`.
- Line 264: Internal test endpoint: `test/integration` spins receiver stub asserting HMAC.

---

## 14. Database, migrations, sqlc, storage

- Line 265: Migration `00002_schema_columns`: add `extraction_schemas.description/doc_types/confidence_threshold/required_fields/field_hints`.
- Line 266: Migration `00003_extraction_meta`: add `documents.doc_type_confidence`, `extractions.auto_approved BOOL DEFAULT false`, `extractions.prompt_tokens/completion_tokens INT`, `review_tasks.lease_expires_at` (or compute from claimed_at — prefer explicit column).
- Line 267: Migration `00004_trgm`: `CREATE EXTENSION pg_trgm` + GIN trigram index on applicant/counterparty names for fuzzy link-case.
- Line 268: Decide `review_tasks.status`: either migrate values `approved→done` + check constraint change, or map at API layer; recommendation: migrate to `open|claimed|done` to match spec exactly.
- Line 269: Decide `extractions.status`: add `auto_approved` to check constraint (keep `superseded` for history).
- Line 270: Seed: create `seed/demo.sql` (referenced by `task seed`): 5 users (one per role + service), active `force_majeure` schema v1, 3 batches, ~10 cases/documents/pages for local UI dev.
- Line 271: Repositories: continue hand-written pgx (no sqlc migration midstream) but add `internal/platform/postgres/tx.go` helper `WithTx(ctx, fn)`.
- Line 272: Storage client: verify/extend `PresignPUT(bucket, key, contentType, ttl)`, `PresignGET`, `Head`, `Delete`, `ListPrefix`; all errors mapped to `503 dependency_unavailable` with `details.component='minio'` when unreachable.
- Line 273: Add bucket bootstrap on startup (create `docarchive` bucket if missing; MinIO only — S3 prod pre-created by infra).

---

## 15. Observability, security, performance

### 15.1 Metrics (Prometheus, namespace `docarchive_`)

- Line 274: `jobs_queued{kind}`, `jobs_running{kind}`, `jobs_failed_total{kind}`, `jobs_reclaimed_total{kind}`.
- Line 275: `step_duration_seconds{kind}` histogram (buckets 0.5,1,2,5,10,30,60,180,300).
- Line 276: `extraction_confidence` histogram + `extraction_confidence_avg` gauge per day.
- Line 277: `review_queue_size`, `review_time_seconds` (claim→approve).
- Line 278: `llm_tokens_total{model}`, `gpu_utilization` (scraped from vLLM, not computed here).
- Line 279: `http_requests_total{method,route,status}`, `http_duration_seconds`.
- Line 280: Expose `/metrics` (no `/api/v1` prefix), Prometheus scrapes via compose profile.

### 15.2 Logging / tracing

- Line 281: JSON logs in prod (`LOG_JSON=true`), text in dev; fields `trace_id, mode, kind, job_id, document_id, user_id` where applicable.
- Line 282: OpenTelemetry: trace from `X-Request-Id` → job payload `trace_id` → worker spans; exporter OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` set, else no-op.
- Line 283: Never log: passwords, tokens, API keys, document OCR text, file bytes.

### 15.3 Security checklist (backend-owned)

- Line 284: argon2id passwords, Ed25519 JWT with rotation (`kid`), refresh reuse revokes family.
- Line 285: RBAC matrix enforced + tested; `admin` blocked from document content at service layer.
- Line 286: Multipart guards: type allowlist, size caps, filename sanitization, sandboxed PDF render.
- Line 287: Prompt-injection: fixed system prompt, data delimiters, JSON-schema + quote-grounding validation.
- Line 288: Export CSV/XLSX formula escaping; search XSS via `<em>`-only highlight escaping.
- Line 289: Secrets only via env/K8s secrets, never in images or logs; add `gitleaks`-style CI check (infra plan).

### 15.4 Performance budgets

- Line 290: List endpoints: single indexed query + count-free pagination; target < 100 ms p50 on 100k rows.
- Line 291: `GET /search`: `ts_rank` over GIN indexes; target p95 ≤ 800 ms on 18k pages.
- Line 292: Export 3 000 rows: streaming (no full load in RAM), target ≤ 2 min.
- Line 293: Worker poll: `PollInterval` 1 s default; no busy loop (blocking sleep + jitter).
- Line 294: Connection pool: API 10 default, workers 5 each; verify with `pg_stat_activity` during load test.

---

## 16. Phased delivery plan

### Phase B0 — Foundations (week 1)

- Line 295: Close cross-cutting: problem mapper, request-id, security headers, cursor pagination helper, ETag helper, idempotency middleware, scope middleware.
- Line 296: Config additions (auth/LDAP/S3 TTLs/upload limits) + `.env.example` update.
- Line 297: Migrations 00002–00004 + `seed/demo.sql`.
- Line 298: Exit: `task check` green, new middleware covered by unit tests.

### Phase B1 — Identity + audit (week 2)

- Line 299: Full identity module (domain→infra→transport), JWT + refresh rotation, users, API keys.
- Line 300: Audit writer + `GET /audit-log`.
- Line 301: Role×endpoint matrix test harness (generates from OpenAPI paths).
- Line 302: Exit: login→me→refresh→logout cycle works; TC-SEC-01/04/05/06 green.

### Phase B2 — Ingest + documents (week 3)

- Line 303: Batches list, presigned uploads, complete (both groupings), multipart, registry-import.
- Line 304: Documents/pages/extraction-read/reprocess endpoints.
- Line 305: Dedup, checksum mismatch, 413/415 paths.
- Line 306: Exit: TC-ING-01..06 green; upload 3 PDFs end-to-end via presigned URLs.

### Phase B3 — Workers: preprocess/OCR/classify/extract/link (weeks 4–5)

- Line 307: OCR client (paddle + fallback + devmock), preprocess rendering, pages persistence.
- Line 308: LLM client, prompt builder, validators, quote grounding, chunk merge.
- Line 309: Link-case + case upsert, threshold routing to review queue.
- Line 310: Register handlers in `runWorker`; end-to-end `uploaded→indexed` with devmock.
- Line 311: Exit: TC-PIPE-01..05, TC-EXT-03..07 green with mocks.

### Phase B4 — Review + registry + search + stats + exports (week 6)

- Line 312: Review queue full semantics + race test.
- Line 313: Cases CRUD, search (ru + kz), stats aggregations.
- Line 314: Export jobs + MinIO artifacts + formula escaping.
- Line 315: Exit: TC-REV-01..06, TC-SRCH-01/02, TC-EXP-01/02 green.

### Phase B5 — Schemas, events, webhooks, hardening (week 7)

- Line 316: Schema versioning + reprocess fan-out.
- Line 317: SSE tickets + hub + replay; webhook dispatcher + HMAC + retries.
- Line 318: Rate limits, Redis optional paths, metrics endpoints, OTel spans.
- Line 319: Exit: contract tests 100% endpoints, E2E smoke via devmock, load-test budgets met.

---

## 17. Task checklists per phase

### B0 checklist

- [ ] Line 320: Implement `kernel/apperror.go` typed errors + `httpserver.MapError` to problem+json with spec `code` values.
- [ ] Line 321: Implement request-id + logging + security-headers middleware with tests.
- [ ] Line 322: Implement cursor pagination helpers (`EncodeCursor/DecodeCursor`, keyset SQL fragments).
- [ ] Line 323: Implement ETag helpers (`FormatVersion`, `ParseIfMatch`, 428/412 paths).
- [ ] Line 324: Implement idempotency middleware backed by `idempotency_keys` + purge test.
- [ ] Line 325: Implement `RequireScope` middleware + BOLA 404 mapping.
- [ ] Line 326: Extend `config.go` (Auth/LDAP/S3/Upload/Redis/CORS) + update `.env.example`.
- [ ] Line 327: Write migrations 00002/00003/00004 (up + down verified with `task migrate:up/down`).
- [ ] Line 328: Write `seed/demo.sql` and verify `task seed` on fresh compose stack.
- [ ] Line 329: Add `platform/postgres/tx.go` `WithTx` helper + unit test with rollback path.

### B1 checklist

- [ ] Line 330: Domain: user/role/scope matrix + apikey CIDR matcher + tests.
- [ ] Line 331: App: login (local), refresh rotation + reuse revocation, logout.
- [ ] Line 332: App: users CRUD + apikeys create/revoke.
- [ ] Line 333: Infra: user/session/apikey repositories + argon2id + Ed25519 issuer.
- [ ] Line 334: Infra: LDAP client behind interface + disabled-by-default path.
- [ ] Line 335: HTTP: 4 auth routes + users/apikeys routes + problem mapping.
- [ ] Line 336: Audit writer + `GET /audit-log` with filters.
- [ ] Line 337: Matrix test: every role × every route asserts 200/403/404 per spec table.
- [ ] Line 338: Brute-force lockout test (5 fails → 423) + refresh-reuse test.

### B2 checklist

- [ ] Line 339: `GET /batches` list + `progress.by_status` aggregation query.
- [ ] Line 340: `POST .../uploads` with sha dedup (`duplicate_of`) + presign TTL 30 min.
- [ ] Line 341: `POST .../uploads/complete` tx: HEAD-verify + grouping + document rows + `preprocess` enqueue.
- [ ] Line 342: `POST .../files` multipart streaming + sanitization + 413/415.
- [ ] Line 343: `POST .../registry-import` xlsx parse + mapping + staging + 202.
- [ ] Line 344: Documents list/get/patch + pages + extraction-read + reprocess.
- [ ] Line 345: ETag on documents/extractions/cases; `If-Match` required on PATCH.
- [ ] Line 346: Integration tests with MinIO testcontainer: presign→PUT→complete→jobs present.

### B3 checklist

- [ ] Line 347: Preprocess: PDF→PNG 300 DPI, page assembly, MinIO upload, `ocr` enqueue.
- [ ] Line 348: OCR client interface + paddle primary + tesseract fallback + devmock.
- [ ] Line 349: OCR persistence: `pages` upsert + `ocr_done` transition + raw JSON artifact.
- [ ] Line 350: Classify: 2-page prompt, enum validation, confidence persist.
- [ ] Line 351: Extract: schema-driven prompt, structured output, schema/BIN/date/quote validators.
- [ ] Line 352: Chunked long-doc merge (max-confidence + valid quote).
- [ ] Line 353: Link-case: exact→fuzzy→create + case column updates + `case.indexed` event.
- [ ] Line 354: Threshold routing: ≥ threshold → approved/indexed; else review_task with reasons.
- [ ] Line 355: Register all handlers in `runWorker` with per-kind concurrency.
- [ ] Line 356: Component tests with mock OCR/LLM for every status transition + poison-message paths.

### B4 checklist

- [ ] Line 357: Review list/claim/correct/approve/release with lease + race test (50 parallel).
- [ ] Line 358: Cases list/get/patch + completeness recompute.
- [ ] Line 359: Search ru-morphology + kz simple + highlight + scope union.
- [ ] Line 360: Stats summary SQL + 60 s cache + invalidate on approve.
- [ ] Line 361: Export job: xlsx/csv streaming + formula escape + MinIO + presigned GET.
- [ ] Line 362: Export status endpoint + `export.ready` event.

### B5 checklist

- [ ] Line 363: Schemas CRUD + activate with reprocess fan-out (none/missing_only/all).
- [ ] Line 364: SSE tickets + hub + `Last-Event-ID` replay + Redis fan-out path.
- [ ] Line 365: Webhooks CRUD + HMAC dispatcher + 8-retry + delivery status.
- [ ] Line 366: Rate limiting (600/min user, 20/min login) + Redis/in-memory switch.
- [ ] Line 367: Prometheus metrics + `/metrics` + Grafana-ready names from spec.
- [ ] Line 368: OTel spans API→jobs→workers; verify `trace_id` continuity in logs.
- [ ] Line 369: Full contract suite: every openapi path hit, responses validated with kin-openapi.
- [ ] Line 370: Docs: update `api/openapi.yaml` if any drift; run `task api:lint`.

---

## 18. Risks and mitigations

- Line 371: Risk: PDF rendering needs native deps (poppler) conflicting with distroless runtime → Mitigation: spike in week 1; fallback to pure-Go renderer or sidecar `ocr-preprocess` service.
- Line 372: Risk: PaddleOCR HTTP API shape unknown → Mitigation: hide behind `Recognizer` interface; devmock keeps pipeline green until real engine contract frozen.
- Line 373: Risk: LLM JSON truncation on long docs → Mitigation: chunking + one retry + job retry; track truncation rate metric.
- Line 374: Risk: `review_tasks.status` mismatch (`approved` vs `done`) breaks contract tests → Mitigation: migration 00004 renames to spec values in B0.
- Line 375: Risk: Search relevance poor for Kazakh → Mitigation: dual-config query + golden-set search eval in tests plan.
- Line 376: Risk: Export memory blowup on 3 000 rows with links → Mitigation: streaming writer + row cursor, load-tested in TC-EXP path.
- Line 377: Risk: Scope creep (SЭД, chat, dashboards) → Mitigation: webhooks + API keys are the only integration surface in MVP.
- Line 378: Risk: Single engineer bottleneck → Mitigation: phase order allows frontend to start on B2 contracts via devmock + openapi codegen.

---

## 19. Definition of done

- Line 379: All openapi paths return spec-compliant status + problem `code` on errors.
- Line 380: `task check` (lint + unit) green; `task test:integration` green with testcontainers.
- Line 381: Contract suite: 100% endpoints validated against `api/openapi.yaml`.
- Line 382: Pipeline E2E with devmock: upload → indexed without manual steps for confident docs.
- Line 383: Review race test passes (exactly 1 winner of 50).
- Line 384: No `TODO` without tracking issue in `transport/` or `application/`.
- Line 385: `.env.example` documents every variable; `task setup` works from clean clone on Windows + Linux.
- Line 386: Seed demo loads; `GET /stats/summary` returns non-empty on seeded data.
- Line 387: Metrics endpoint exposes all spec-named series.
- Line 388: Security: matrix test green, lockout green, refresh-reuse green, audit append-only verified.

---

## 20. Appendix: endpoint-to-module matrix

- Line 389: Auth (4) → identity.transport/http.
- Line 390: Batches (7: create, list, get, uploads, complete, files, registry-import) → ingest.transport/http.
- Line 391: Documents (6: list, get, patch, page, extraction, reprocess) → ingest (docs/pages) + extraction (read) transports.
- Line 392: Review (5: list, claim, correct, approve, release) → review.transport/http.
- Line 393: Cases (4: list, get, patch, search) + stats (1) + exports (2) → registry.transport/http (+ export job handler).
- Line 394: Schemas (3: list, create, activate) → schema.transport/http.
- Line 395: Users (3) + api-keys (2) + audit-log (1) → identity + audit transports.
- Line 396: Events (ticket, SSE) + webhooks (3) → audit/events transport + dispatcher.
- Line 397: Health (healthz, readyz) → httpserver.
- Line 398: Total: ~40 routes; current coverage 2/40; remaining 38 tracked in §17 checklists.
- Line 399: Suggested codegen: `oapi-codegen` for Fiber server stubs (optional) + `openapi-typescript` for frontend (frontend plan).
- Line 400: Contract drift policy: any handler change requires `api/openapi.yaml` update + `task api:lint` in same PR.

---

## 21. Work sequencing and staffing notes

- Line 401: One backend engineer executes B0→B5 sequentially; estimated 7 weeks part-time (evenings/weekends per PRD).
- Line 402: Frontend can parallelize from B2 by coding against openapi + devmock (see frontend plan § contract-first).
- Line 403: Infra track parallelizes from B0 (compose exists; k3s/observability in infra plan).
- Line 404: Integration track (OCR/LLM engines) needs B3 interfaces frozen before engine swap.
- Line 405: Tests track runs continuously: unit per PR, integration per merge, eval nightly once B3 lands.
- Line 406: Weekly demo: B1 postman collection, B2 presigned upload demo, B3 devmock pipeline video, B4 review-queue click-through, B5 Grafana + SSE demo.
- Line 407: Code review gates: every PR touches ≤ 1 module + updates openapi or migration explicitly.
- Line 408: Branching: `feat/be-<module>-<slice>`; squash merge; tag `be-b0..b5` at phase exits.
- Line 409: Rollback: migrations always include `Down`; never merge migration without verified `migrate:down/up` cycle.
- Line 410: Documentation: each module `doc.go` updated when its transport gains routes (replace placeholders).

---

## 22. Open questions for product (backend-blocking)

- Line 411: Exact PaddleOCR HTTP response shape (lines/bbox/confidence/lang fields)?
- Line 412: vLLM model choice frozen (Qwen2.5 7B vs 14B vs 32B) and context window for chunk sizing?
- Line 413: LDAP group→role mapping JSON for pilot customer AD?
- Line 414: `admin` content restriction: hide only file bytes or also OCR text + field values?
- Line 415: Export link TTL (spec shows ~24 h) and max rows cap?
- Line 416: Webhook event payload versioning policy (v1 prefix)?
- Line 417: Multi-replica API in pilot (need Redis from day one) or single-node suffices?
- Line 418: Cyrillic filename normalization rules for MinIO keys vs display names?
- Line 419: Retention policy for raw scans vs rendered pages vs OCR artifacts?
- Line 420: Confirm `review_tasks.status` rename `approved→done` acceptable (data migration trivial pre-pilot).

---

*End of backend plan. Next: frontend plan builds against the contracts defined here; infra plan packages the binary built here.*
