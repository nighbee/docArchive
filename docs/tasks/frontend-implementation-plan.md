# Frontend Implementation Plan — DocArchive AI

> Status: historical draft (written before most of the code existed). Its "current state" sections are stale. Current gaps and progress live in "leftover tasks/2026-11-04_plan.md" at the repo root.
> Source of truth: `docs/DocArchive_AI_full_spec.md` PRD §1 (roles, MVP scope), API §3 (all JSON shapes),
> SAD §2 (Web UI responsibilities). Backend contract: `api/openapi.yaml`.
> Repo snapshot: `web/` is EMPTY — greenfield React + TypeScript + Vite SPA.
> Goal: operator-grade bilingual (RU/KZ) SPA covering upload → review → registry → search → export → admin.

---

## Table of contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Current state and constraints](#2-current-state-and-constraints)
3. [Product surfaces by role](#3-product-surfaces-by-role)
4. [Information architecture and routes](#4-information-architecture-and-routes)
5. [Technical stack and project scaffolding](#5-technical-stack-and-project-scaffolding)
6. [Contract-first API layer](#6-contract-first-api-layer)
7. [Design system and bilingual UI](#7-design-system-and-bilingual-ui)
8. [Page plan 1: Auth and app shell](#8-page-plan-1-auth-and-app-shell)
9. [Page plan 2: Batches and upload wizard](#9-page-plan-2-batches-and-upload-wizard)
10. [Page plan 3: Review queue (core operator screen)](#10-page-plan-3-review-queue-core-operator-screen)
11. [Page plan 4: Document viewer with scan + fields](#11-page-plan-4-document-viewer-with-scan--fields)
12. [Page plan 5: Cases registry](#12-page-plan-5-cases-registry)
13. [Page plan 6: Search](#13-page-plan-6-search)
14. [Page plan 7: Dashboard (manager summary)](#14-page-plan-7-dashboard-manager-summary)
15. [Page plan 8: Exports](#15-page-plan-8-exports)
16. [Page plan 9: Admin (schemas, users, keys, audit)](#16-page-plan-9-admin-schemas-users-keys-audit)
17. [Realtime: SSE integration](#17-realtime-sse-integration)
18. [State management, caching, offline tolerance](#18-state-management-caching-offline-tolerance)
19. [Forms, validation, ETag concurrency](#19-forms-validation-etag-concurrency)
20. [Accessibility, i18n, performance](#20-accessibility-i18n-performance)
21. [Phased delivery and checklists](#21-phased-delivery-and-checklists)
22. [Risks and mitigations](#22-risks-and-mitigations)
23. [Definition of done](#23-definition-of-done)
24. [Appendix: component inventory](#24-appendix-component-inventory)

---

## 1. Goals and non-goals

### 1.1 Goals

- Line 1: Deliver a React + TypeScript + Vite SPA served by reverse proxy, talking only to `/api/v1`.
- Line 2: Cover all four roles: operator (upload + review), analyst/lawyer (search + cases), manager (dashboard + audit), admin (schemas + users).
- Line 3: Make the review screen fast enough for 8-hour operator shifts: keyboard-first, < 100 ms field navigation, optimistic updates.
- Line 4: Make every extracted value traceable: one click scrolls the scan to the source page and highlights the source lines.
- Line 5: Support Russian + Kazakh UI strings, Russian morphology search, Kazakh fallback display.
- Line 6: Generate the API client from `api/openapi.yaml` so frontend never drifts from backend.
- Line 7: Work on desktop Chrome/Firefox (MVP); tablet view for scan reading as stretch.
- Line 8: Reach Lighthouse performance ≥ 90, accessibility ≥ 95 on review and registry pages.
- Line 9: Bundle ≤ 350 KB gzipped initial load (code-split per route).
- Line 10: Zero secrets in the bundle; short-lived JWT in memory, refresh in httpOnly cookie (backend-owned).

### 1.2 Non-goals

- Line 11: No mobile-native layouts; responsive down to 1280 px only in MVP.
- Line 12: No offline-first PWA; network loss shows explicit banner and pauses mutations.
- Line 13: No WYSIWYG schema builder in MVP (schemas are JSON + hints; UI is view + activate + version list).
- Line 14: No chat-with-archive (v2 candidate per PRD).
- Line 15: No rich analytics dashboards beyond `GET /stats/summary` aggregates.
- Line 16: No handwriting annotation tools.
- Line 17: No email/SMS notifications; realtime via SSE + webhooks only.

### 1.3 Reading guide

- Line 18: §§8–16 are per-page build specs: layout, data needs, interactions, edge states.
- Line 19: §21 checklists are the executable backlog ordered for parallel work with backend phases B2→B5.
- Line 20: Every API shape cited matches `api/openapi.yaml` operationIds (`login`, `listBatches`, `claimReviewTask`, …).

---

## 2. Current state and constraints

### 2.1 Greenfield facts

- Line 21: `web/` directory exists but is empty — no package.json, no Vite config, no components.
- Line 22: No design tokens, no component library, no i18n files exist anywhere in the repo.
- Line 23: Backend serves only 2 ingest routes today; frontend must develop against `api/openapi.yaml` + `devmock` + MSW mocks until backend lands.
- Line 24: `deploy/compose/docker-compose.yml` has no frontend service; production serves SPA via reverse proxy (infra plan adds nginx).
- Line 25: Auth contract is fixed: `POST /auth/login` → access token + `refresh_token` cookie; `GET /auth/me` → role + scopes.
- Line 26: Upload contract is presigned: frontend PUTs bytes directly to MinIO, never through API (large-archive requirement).
- Line 27: SSE contract needs ticket first (`POST /events/ticket` → `GET /events?ticket=`), because EventSource cannot set headers.
- Line 28: Cursor pagination everywhere (`items + next_cursor`); no offset pages.
- Line 29: ETag + `If-Match` on PATCH (documents, extractions, cases); 428 without header, 412 on conflict.
- Line 30: Problem+json errors with machine `code`; UI must branch on `code`, never on message text.

### 2.2 Constraints from spec

- Line 31: On-prem, no external CDNs at runtime — fonts and libs must be bundled/self-hosted.
- Line 32: `admin` role must not see document content — shell must hide those nav items and routes must guard.
- Line 33: Every correction writes audit — UI must always send `comment` affordance and show who changed what.
- Line 34: Excel export must open correctly in Russian Excel — frontend triggers download from presigned URL, no client-side xlsx building.
- Line 35: Search must support quoted phrases and morphology — UI passes `q` verbatim, shows highlight HTML safely (sanitized `<em>` only).
- Line 36: 3 000-document batches — lists must virtualize; progress bars update via SSE, not polling.
- Line 37: Bilingual OCR text (RU + KZ) — viewer must render both scripts without font tofu.
- Line 38: Timezone: API dates UTC, UI displays Asia/Almaty by default with explicit toggle.
- Line 39: File limits: 200 MiB per file, 1 MiB JSON bodies — upload wizard must pre-validate client-side.
- Line 40: Rate limits 600/min/user — client must back off on 429 using `Retry-After`.

---

## 3. Product surfaces by role

### 3.1 Operator (primary user, 80% of effort)

- Line 41: Lands on `/review` (queue) after login; sees counts `open/claimed`, takes tasks, corrects fields beside scan.
- Line 42: Uploads archives via `/batches/new` wizard (folder/ZIP aware), watches `/batches/:id` progress.
- Line 43: Daily loop: claim → verify each low-confidence field against highlighted source → correct or confirm → approve → next (hotkey `J/K` + `Enter`).
- Line 44: Needs: scan zoom/pan, page thumbnails, quote-click-to-scroll, confidence badges, missing-field callouts.
- Line 45: Success metric: review p95 task time < 3 min on 7-page doc (measure in E2E perf).

### 3.2 Analyst / lawyer

- Line 46: Lives in `/cases` and `/search`; opens case cards, compares precedents by counterparty/circumstance.
- Line 47: Needs: rich filters, saved filter presets (localStorage), full-text highlight, case timeline (documents list).
- Line 48: Exports filtered sets to Excel for court filings.

### 3.3 Manager

- Line 49: Lives in `/dashboard` (stats summary) + `/audit` (who changed what).
- Line 50: Needs: period switcher (month/quarter/year), totals, top counterparties/circumstances, pipeline health (`in_review`, `failed`).
- Line 51: No document content access beyond aggregates unless also granted analyst scopes.

### 3.4 Admin

- Line 52: Manages `/admin/schemas` (view versions, create, activate with reprocess mode), `/admin/users`, `/admin/api-keys`, `/audit`.
- Line 53: Must see destructive-action confirmations (activate-with-reprocess, revoke key, block user) with explicit typed confirm where irreversible.

---

## 4. Information architecture and routes

- Line 54: `/login` — public; redirects to `?next=` after success; shows lockout (423) and rate-limit states.
- Line 55: `/` — role-aware redirect: operator→`/review`, analyst→`/cases`, manager→`/dashboard`, admin→`/admin/schemas`.
- Line 56: `/batches` — list with status filter; `/batches/new` — wizard; `/batches/:id` — detail + progress + documents table.
- Line 57: `/review` — queue (open/claimed tabs, mine filter); `/review/:taskId` — work screen (scan + fields + actions).
- Line 58: `/documents/:id` — read-only document card (pipeline timeline, pages, extraction JSON view for debugging).
- Line 59: `/cases` — registry table; `/cases/:id` — case card with provenance + documents.
- Line 60: `/search` — unified search with scope tabs (all/cases/pages).
- Line 61: `/exports` — export list + new-export dialog; download via presigned URL.
- Line 62: `/dashboard` — stats summary.
- Line 63: `/admin/schemas`, `/admin/users`, `/admin/api-keys`, `/audit` — admin surfaces.
- Line 64: `*` — 404 page with back-to-role-home link; 403 page when scope missing (with request-id for support).
- Line 65: Route guards: `RequireAuth` wrapper + `RequireScope(scope)` per route; admin-content routes additionally check `documents:read` absence to hide.
- Line 66: Deep links: `/review/:taskId` and `/cases/:id` must work on hard refresh (SPA fallback in nginx).
- Line 67: URL is state: filters/pagination cursors/sort in query params (shareable links); ETag versions never in URL.

---

## 5. Technical stack and project scaffolding

### 5.1 Stack decisions

- Line 68: React 18 + TypeScript 5 strict + Vite 5 (bundled, no runtime CDN).
- Line 69: Router: `react-router-dom` v6 with lazy route splits.
- Line 70: Data: `@tanstack/react-query` v5 (server cache, retries, dedup) + `ky` or native fetch wrapper with auth refresh.
- Line 71: Forms: `react-hook-form` + `zod` resolvers mirroring backend JSON Schema (BIN regex, date, enum).
- Line 72: UI kit: headless `radix-ui` primitives + project CSS (no MUI/Ant to keep bundle small and styles ownable).
- Line 73: Styling: CSS modules or `tailwindcss` (decide in scaffolding PR; recommendation: Tailwind for speed + design tokens).
- Line 74: i18n: `i18next` + `react-i18next`, namespaces `common, review, cases, admin`, lazy-loaded `ru` default + `kz`.
- Line 75: Scan rendering: `<canvas>`-free MVP — `<img>` with CSS transform zoom/pan + absolutely-positioned bbox overlays from `ocr_lines`.
- Line 76: PDF originals: link-out to presigned URL (browser viewer), not embedded (CSP + tokens).
- Line 77: Charts (dashboard): lightweight `recharts` or pure SVG bars (prefer SVG to save 40 KB).
- Line 78: Testing: Vitest + Testing Library (unit), Playwright (E2E, matches backend TC set).
- Line 79: Lint/format: ESLint + Prettier + `tsc --noEmit` in CI; `knip` for dead exports optional.

### 5.2 Scaffold checklist

- Line 80: `web/package.json` (engines node ≥ 20), `vite.config.ts` (proxy `/api` → `http://localhost:8080` in dev), `tsconfig.json` strict + `noUncheckedIndexedAccess`.
- Line 81: `web/src/app/{router,providers,guards}.tsx`, `web/src/api/__generated__/` (codegen output, git-ignored or committed? decide: committed for audit).
- Line 82: `web/src/i18n/{ru,kz}/common.json` seed with auth + nav strings.
- Line 83: `web/Dockerfile` multi-stage (node build → nginx or distroless static) — infra plan wires it into compose/k3s.
- Line 84: MSW (`msw`) handlers generated from openapi examples for offline dev before backend ready.
- Line 85: Storybook optional (defer; use Playwright + fixtures instead in MVP).

### 5.3 Environments

- Line 86: `.env.development`: `VITE_API_BASE_URL=http://localhost:8080/api/v1`, `VITE_SSE_URL=...`, `VITE_DEFAULT_LOCALE=ru`.
- Line 87: Production: same-origin (`/api/v1`), no env templating at runtime (bake at build; on-prem bundle per client).
- Line 88: Feature flags: `VITE_ENABLE_KZ_UI` (default true), `VITE_ENABLE_WEBHOOKS_UI` (admin only).

---

## 6. Contract-first API layer

### 6.1 Codegen

- Line 89: Generate TS types: `openapi-typescript api/openapi.yaml -o web/src/api/schema.d.ts` on every spec change (npm script `codegen`).
- Line 90: Generate fetch client: `openapi-fetch` typed wrapper with `operationId`-keyed helpers (`login`, `listReviewTasks`, `claimReviewTask`, …).
- Line 91: CI check: `git diff --exit-code web/src/api/schema.d.ts` after regen — fails if spec changed without regen.
- Line 92: Problem type: shared `ApiError{code, status, detail, errors[], request_id}`; UI branches on `code`.
- Line 93: Cursor pagination helper: `useCursorList(queryKey, fetcher)` managing `next_cursor` + infinite scroll / load-more.
- Line 94: ETag helper: response interceptor stores `ETag` per resource URL; PATCH sends `If-Match`, surfaces 412 with refresh prompt.

### 6.2 Auth transport

- Line 95: `login(login, password, provider)` → stores access token in memory (never localStorage), user in React Query cache.
- Line 96: Fetch wrapper: on 401 → single-flight `POST /auth/refresh` (cookie) → retry original once; on `refresh_reused` → force logout + security notice.
- Line 97: `logout()` → `POST /auth/logout` + clear cache + redirect `/login`.
- Line 98: API-key mode (service scripts, not SPA): document in README, no UI input for keys.

### 6.3 Upload transport

- Line 99: `createBatch` → `requestUploads` (≤ 500 files/call, chunk internally) → `PUT` each file to presigned URL with `Content-Type` header → `completeUploads`.
- Line 100: Client pre-checks: size ≤ 200 MiB, type in allowlist, sha256 computed via `crypto.subtle.digest` (stream for large files).
- Line 101: Dedup UX: `duplicate_of` entries shown as "already in archive" with link to existing document.
- Line 102: Multipart fallback (`POST .../files`) for ≤ 20 files or when presign fails; same progress UI.
- Line 103: Progress: per-file bar + aggregate; failures listed with retry (only failed files re-request tickets).

### 6.4 Error mapping (UI copy per code)

- Line 104: `invalid_credentials` → "Неверный логин или пароль"; `account_locked` → lockout timer display.
- Line 105: `task_already_claimed` → show assignee + "take over after lease" hint.
- Line 106: `precondition_failed` → "Данные изменились — обновлено, проверьте и сохраните снова" + auto-refetch.
- Line 107: `required_fields_missing` → scroll to first missing field, list in banner.
- Line 108: `rate_limited` → respect `Retry-After`, disable submit with countdown.
- Line 109: `dependency_unavailable` → maintenance banner with component name.
- Line 110: `validation_failed` → inline field errors from `errors[]` (`field` path → form control).

---

## 7. Design system and bilingual UI

### 7.1 Tokens

- Line 111: Colors: paper `#FFFFFF`, ink `#1A1D21`, muted `#5B6470`, line `#E3E7EC`, accent `#0B5FFF` (actions), success `#12805C`, warn `#B7791F`, danger `#C4320A`, confidence gradient (red→amber→green).
- Line 112: Type: system stack + `Noto Sans` + `Noto Sans Kazakh` self-hosted woff2 (no Google Fonts at runtime).
- Line 113: Spacing 4-pt grid, radius 8 px cards / 6 px inputs, focus ring 2 px accent offset 2 px.
- Line 114: Density: comfortable (review) + compact table mode toggle for registries.
- Line 115: Dark mode: deferred to v2; ensure CSS variables ready.

### 7.2 Components (shared)

- Line 116: `AppShell` (sidebar nav by role + topbar with user, locale switch, network status).
- Line 117: `ConfidenceBadge` (value + color + tooltip with threshold), `FieldStatusChip` (extracted/low_confidence/missing/corrected/confirmed).
- Line 118: `DocTypeChip`, `OutcomeChip` (recognized/rejected/not_considered/other with KZ labels), `StatusDot` (8 pipeline states).
- Line 119: `DataTable` (virtualized rows, sticky header, column prefs), `CursorPager` (load-more + total estimate).
- Line 120: `FilterBar` (per-page filter definitions → query params), `EmptyState`, `ErrorState` (with request-id copy button).
- Line 121: `ConfirmDialog` (destructive), `Drawer` (case quick-view), `Toasts` (success + undo where safe).

### 7.3 i18n rules

- Line 122: All user strings via `t()`; no hardcoded RU in JSX (lint rule `i18next/no-literal-string` on `src/pages`).
- Line 123: KZ translations for nav + review actions first; admin strings RU-only acceptable in MVP with fallback.
- Line 124: Dates: `Intl.DateTimeFormat(locale, {timeZone: 'Asia/Almaty'})`; API stays UTC.
- Line 125: Numbers/BIN: Latin digits, grouping per locale; never reformat BIN with spaces in inputs.

---

## 8. Page plan 1: Auth and app shell

- Line 126: Login form: login, password, provider select (local/LDAP), submit → `login` mutation; lockout countdown on 423; caps-lock hint.
- Line 127: Session bootstrap: `GET /auth/me` on app mount; 401 → login; role drives nav + default route.
- Line 128: Token refresh invisible; on `refresh_reused` show "session revoked, log in again" (possible theft) — do not auto-retry.
- Line 129: Topbar: user chip (login, role), locale toggle RU/KZ, link to audit (manager+), logout.
- Line 130: Sidebar nav filtered by scopes: operator sees Batches/Review/Cases/Search/Exports; analyst sees Cases/Search/Exports; manager adds Dashboard/Audit; admin sees Admin/* only + Dashboard.
- Line 131: Network banner: offline (navigator.onLine) pauses mutations with queued indicator; SSE disconnect shows "live updates paused".
- Line 132: E2E: login success, invalid credentials, lockout after 5 (against seeded user), refresh rotation invisible, logout clears.

---

## 9. Page plan 2: Batches and upload wizard

### 9.1 List (`/batches`)

- Line 133: Table: name, status chip, progress bar (indexed/total), created by/at; filter by status; click → detail.
- Line 134: Progress via SSE `batch.progress` (throttled) + fallback refetch every 10 s while `processing`.

### 9.2 Wizard (`/batches/new`, 3 steps)

- Line 135: Step 1 — meta: name (required ≤ 200), schema select (default active), grouping radio (`one_file_one_doc` vs `by_folder` with explainer + folder example `1245-21/`).
- Line 136: Step 2 — files: drag-drop + folder picker (`webkitdirectory`), file list with size/type/sha status, ZIP support note (MVP: backend groups by folder; ZIP must be unpacked client-side? decision: unpack with JS `fflate` if backend lacks ZIP — confirm; else reject `.zip` with message).
- Line 137: Step 3 — review + upload: presigned flow with per-file progress, dedup list, checksum errors inline, "close batch" toggle.
- Line 138: Completion: redirect to `/batches/:id`, toast with `documents_created`, SSE starts progress.
- Line 139: Registry import (inside batch detail): dialog with xlsx file + column mapping (case_number/applicant/filed_at/counterparty selects A–Z), shows `rows_total` + mismatches report link.

### 9.3 Detail (`/batches/:id`)

- Line 140: Header: name, status, schema version, tags; progress breakdown by 8 statuses (stacked bar).
- Line 141: Documents tab: filterable table (status multi-select, doc_type, confidence range) linking to document/review.
- Line 142: Failed tab: error + `reprocess` action (from_step select + reason) — operator scope.
- Line 143: Danger zone: none in MVP (no batch delete; completed batches immutable).

---

## 10. Page plan 3: Review queue (core operator screen)

### 10.1 Queue (`/review`)

- Line 144: Tabs: Open (default, sorted by confidence asc) / Mine (assignee=me) / Done (recent, read-only).
- Line 145: Row: case_number (if linked), doc title, doc_type chip, confidence bar, reasons chips (`missing_field:outcome`), age, batch link.
- Line 146: Bulk: none in MVP (one-by-one review is the safety model); "Claim next" button for fastest flow.
- Line 147: Counts header (`open/claimed`) via same payload; refresh on SSE `review_task.created`.

### 10.2 Work screen (`/review/:taskId`) — split view

- Line 148: Left (scan): page thumbnails rail, main image with zoom (buttons + wheel + +/-), pan drag, bbox overlay toggle, "click field → scroll to source" both directions (field hover highlights lines).
- Line 149: Right (fields): grouped by schema sections (parties, contract, circumstances, outcome); each field row shows value editor + confidence + status chip + quote snippet + page link.
- Line 150: Editors per type: text, date (calendar, ISO), enum select (outcome), organization (name + BIN with 12-digit mask + checksum hint), period (from/to dates).
- Line 151: Actions bar: Claim (if open) / Release / Save corrections (PATCH, needs ETag) / Approve (with `missing_ok` checkboxes + comment) / keyboard shortcuts (`[`/`]` pages, `Tab` fields, `Ctrl+Enter` approve).
- Line 152: Conflict handling: 412 → banner + refetch + preserve operator's unsaved edits in side-by-side diff (theirs vs mine).
- Line 153: Missing-required guard: approve disabled until each required field filled or explicitly marked `missing_ok` with reason.
- Line 154: After approve: success toast + auto-advance to next open task ("Review next" primary button).
- Line 155: Audit affordance: "history" popover listing `field_corrections` for this extraction (who/when/old→new).

---

## 11. Page plan 4: Document viewer with scan + fields

- Line 156: `/documents/:id`: header (title, doc_type + confidence, status timeline `uploaded→…→indexed`), files list (original download via presigned GET).
- Line 157: Pipeline tab: per-step status + finished_at + error + model (extract step); reprocess button (from_step + reason dialog) → 202 + status reset.
- Line 158: Pages tab: page selector + image + OCR text panel (toggle lines/bbox overlay); low-confidence lines tinted.
- Line 159: Extraction tab: read-only field table with confidence + quote + page jump; "Open in review" when task exists.
- Line 160: Permissions: analyst read-only; operator can PATCH doc_type/case link (with If-Match); admin sees 403 here by design.

---

## 12. Page plan 5: Cases registry

- Line 161: `/cases`: filters (outcome, circumstance, BINs, counterparty substring, filed range, has_missing_fields), sort (filed_at/case_number), virtualized table with completeness bar.
- Line 162: Saved views: localStorage presets ("КТЖ 2021", "Rejected 2022") + shareable URL copy.
- Line 163: `/cases/:id`: header (case_number, outcome chip, filed_at), provenance field list (value + source doc link + page + status), documents grid, manual correction (operator, If-Match) with audit note.
- Line 164: Excel parity: columns selectable in export dialog match table columns (see §15).
- Line 165: Empty registry: onboarding card linking to batch wizard + registry-import.

---

## 13. Page plan 6: Search

- Line 166: Search box with scope tabs (All/Cases/Pages), syntax hint (quotes = phrase, morphology automatic), recent searches (local).
- Line 167: Results: mixed list with type icon, case link, page snippet with `<em>` highlight (DOMPurify, allow only `em`), score-hidden (no raw scores shown).
- Line 168: Filters: same as cases + scope persistence in URL (`?q=&scope=`); pagination via cursor.
- Line 169: Click page hit → document viewer at that page with query terms pre-highlighted (pass `?hl=` client-side only).
- Line 170: No-result state suggests removing quotes / checking Kazakh spelling / widening dates.

---

## 14. Page plan 7: Dashboard (manager summary)

- Line 171: Period picker (from/to + group_by month/quarter/year) driving `GET /stats/summary`.
- Line 172: KPI cards: total cases, recognized/rejected/not_considered/other with share bars.
- Line 173: Trend chart (SVG bars/area) by period; top-10 counterparties + circumstances tables.
- Line 174: Pipeline card: `in_review` (link to queue) + `failed` (link to batch failed tab) — live via SSE.
- Line 175: Print stylesheet: one-page summary for meetings (hide nav, expand charts).

---

## 15. Page plan 8: Exports

- Line 176: `/exports`: table (format, filters summary, rows, status, expires_at) + download button (presigned URL, `download` attr, filename `reestr-YYYYMMDD.xlsx`).
- Line 177: New export dialog: format radio (xlsx/csv), column multi-select (default all), include-source-links toggle, filter snapshot (inherits current cases filters via "Export these results" button).
- Line 178: Async UX: 202 → row appears `queued` → SSE `export.ready` → toast + auto-enable download; failure shows error + retry.
- Line 179: CSV note: UTF-8 with BOM note for Excel; KZ characters spot-checked in E2E.

---

## 16. Page plan 9: Admin (schemas, users, keys, audit)

### 16.1 Schemas

- Line 180: List versions per name with active badge, threshold, required fields count, created_at.
- Line 181: Create dialog: name, description, doc_types multi, threshold slider (0–1), required_fields multi, JSON Schema textarea (validated client-side with ajv before submit), field_hints key-value editor.
- Line 182: Activate dialog: version summary + reprocess radio (none/missing_only/all with impact explainer "N docs will requeue") + confirm; result shows `jobs_queued`.
- Line 183: No edit/delete (immutable history); diff view between versions (JSON pretty diff) as stretch.

### 16.2 Users & API keys

- Line 184: Users table (login, name, role, provider, status, last login); create (temp password shown once with copy + "sent" checkbox); edit role/status with confirm; block flows.
- Line 185: API keys: create (name, scopes multi, expiry, IPs) → secret shown once (copy + download .txt); revoke with confirm; prefix + last_used display.
- Line 186: All admin mutations require re-auth? MVP: no step-up; destructive confirms suffice (note for IБ review).

### 16.3 Audit

- Line 187: Filters (actor, action, entity, dates), table with diff expand (`old → new`), request-id copy, export-to-CSV (client-side from loaded rows, ≤ 200).

---

## 17. Realtime: SSE integration

- Line 188: `useEvents()` hook: `POST /events/ticket` → `EventSource(/events?ticket)` with `Last-Event-ID` resume; backoff reconnect (1s→30s).
- Line 189: Event routing: `document.status_changed` → invalidate document/batch queries; `review_task.created` → prepend queue + counts; `case.indexed` → invalidate case/search; `batch.progress` → progress bars (throttle render to 1/s); `batch.completed` → toast + confetti-free calm banner; `export.ready` → enable download.
- Line 190: Missed-events catch-up: on reconnect with `Last-Event-ID`, server replays 15 min; client also refetches active list once.
- Line 191: Multi-tab: single EventSource per tab acceptable in MVP; document `BroadcastChannel` dedup as stretch.
- Line 192: Tests: mock EventSource in Vitest; Playwright asserts progress bar moves during seeded batch.

---

## 18. State management, caching, offline tolerance

- Line 193: React Query defaults: `staleTime 15s` lists, `30s` stats, `gcTime 5min`; mutations invalidate by key prefixes (`['batches']`, `['review']`, `['cases']`).
- Line 194: Optimistic updates: claim (immediate assignee=me, rollback on 409), field save (rollback on 412/422), approve (navigate only on success — no optimistic navigate).
- Line 195: ETag store: `Map<resourceUrl, etag>` updated on every GET; PATCH pulls current; 412 triggers refetch + `useConflictDialog`.
- Line 196: Offline: `navigator.onLine` false → banner + disable mutations (buttons explain why); queued nothing (no background sync in MVP).
- Line 197: 429 handling: global interceptor reads `Retry-After`, toasts once, disables submit buttons with countdown (per-form, not global lock).
- Line 198: Locale persisted `localStorage('locale')`; filters partially persisted per page (`cases:filters`).

---

## 19. Forms, validation, ETag concurrency

- Line 199: zod schemas mirror backend: `binSchema = /^\d{12}$/`, `dateSchema` ISO, `outcomeEnum`, organization object; backend `errors[]` mapped to fields by `field` path (`fields.applicant.value.bin` → BIN input).
- Line 200: Dirty tracking: "unsaved changes" guard on route leave (review screen); draft autosave to `sessionStorage` per task (restored on reload, cleared on approve).
- Line 201: Concurrent-edit dialog: shows server vs local values per field with per-field "keep mine / take theirs" (MVP: whole-form level; per-field in v2).
- Line 202: Accessibility of forms: every input labelled, errors `aria-describedby`, required marked + announced.
- Line 203: File inputs: accept attr (`application/pdf,image/jpeg,image/png,image/tiff`), size/type errors before sha computation.

---

## 20. Accessibility, i18n, performance

### 20.1 Accessibility (target: WCAG 2.1 AA on review flow)

- Line 204: Full keyboard: tab order scan-controls → fields → actions; visible focus; skip-link to fields.
- Line 205: Scan canvas alternative: OCR text list is screen-reader readable; bbox overlays `aria-hidden`, field quotes are the accessible source.
- Line 206: Color never sole signal: confidence shown as number + label, status as text + dot.
- Line 207: Dialogs: Radix focus trap + Escape + labelled; toasts `role=status`.
- Line 208: Contrast: text ≥ 4.5:1, large ≥ 3:1 (verify in CI with axe on 3 pages).

### 20.2 i18n implementation

- Line 209: Namespaces + plural rules for RU/KZ; fallback chain `kz → ru → en-dev-keys`.
- Line 210: Enum dictionaries: `docType.{contract,…}`, `outcome.*`, `status.*`, `reason.*` in both locales (legal terms reviewed by client, not machine-translated).
- Line 211: RTL: none (both LTR); number/date via Intl only.

### 20.3 Performance budget

- Line 212: Route-split + vendor-split; initial JS ≤ 350 KB gzip; images lazy (thumbnails `loading=lazy`).
- Line 213: Virtualize tables > 100 rows (`@tanstack/virtual`); scan images `decoding=async`, max 2 concurrent page preloads.
- Line 214: SSE render throttle (progress ≤ 1 update/s); search input debounce 300 ms + cancel in-flight.
- Line 215: Playwright perf assertions: review screen interactive < 1.5 s on seeded data (CI, Chromium).

---

## 21. Phased delivery and checklists

### Phase F0 — Scaffold + contract + shell (week 1, parallel with backend B0/B1)

- Line 216: Scaffold Vite+TS project, router, providers, i18n seed, tokens, AppShell, login page against devmock-backed MSW.
- Line 217: Codegen wired (`npm run codegen`), ApiError + fetch wrapper + refresh single-flight.
- Line 218: Exit: `npm run build` clean, login works against local backend (or MSW), Lighthouse ≥ 85 on login.

- [ ] Line 219: Init `web/` (package.json, vite, tsconfig strict, eslint, prettier, vitest, playwright).
- [ ] Line 220: Implement codegen script + generated client git-committed + CI drift check.
- [ ] Line 221: Implement auth transport (login/me/refresh/logout) + `RequireAuth/RequireScope` guards.
- [ ] Line 222: Implement AppShell + sidebar/topbar + locale toggle + network banner.
- [ ] Line 223: Implement tokens + 12 shared components (chips, badges, table, pager, dialogs, toasts).
- [ ] Line 224: Implement i18n RU + KZ skeleton for nav/auth/review actions.
- [ ] Line 225: Add MSW handlers for auth/batches/review/cases from openapi examples.
- [ ] Line 226: Add Vitest smoke (render login, guard redirects) + Playwright login spec.

### Phase F1 — Batches + upload (week 2, parallel with backend B2)

- Line 227: Wizard + detail + registry-import dialog; presigned PUT with sha256 + progress.

- [ ] Line 228: Build `/batches` list + status filter + SSE progress hook (mocked first).
- [ ] Line 229: Build 3-step wizard (meta/files/review) with grouping explainer.
- [ ] Line 230: Implement chunked `requestUploads` (≤500/call) + `crypto.subtle` sha256 + dedup display.
- [ ] Line 231: Implement per-file progress + retry-failed-only + `completeUploads` + redirect.
- [ ] Line 232: Build batch detail (stacked status bar, documents table, failed tab + reprocess dialog).
- [ ] Line 233: Build registry-import dialog (xlsx + column mapping A–Z selects).
- [ ] Line 234: E2E: upload 3 PDFs via devmock/MinIO, batch completes (mirrors TC-ING-01).

### Phase F2 — Review + document viewer (weeks 3–4, parallel with backend B3/B4)

- Line 235: The core loop; highest craft bar.

- [ ] Line 236: Build queue tabs (Open/Mine/Done) + confidence sort + counts + "Claim next".
- [ ] Line 237: Build split work screen layout (thumbnails + zoom/pan + bbox overlays).
- [ ] Line 238: Build field editors (text/date/enum/org/period) with zod + BIN mask.
- [ ] Line 239: Implement quote↔bbox bidirectional highlight (hover/click both ways).
- [ ] Line 240: Implement claim/release/save/approve flows with ETag + missing_ok + comment.
- [ ] Line 241: Implement 412 conflict dialog with refetch + draft preservation.
- [ ] Line 242: Implement keyboard map + autosave draft to sessionStorage.
- [ ] Line 243: Build document viewer (timeline, pages+OCR, extraction read-only, reprocess).
- [ ] Line 244: E2E: claim→correct→approve→indexed (mirrors TC-REV-06) + highlight test (TC-REV-07).

### Phase F3 — Registry + search + dashboard + exports (week 5)

- [ ] Line 245: Build cases table (filters/sort/virtualize/saved views) + case card with provenance.
- [ ] Line 246: Build manual case correction (If-Match) + completeness bar.
- [ ] Line 247: Build search (scope tabs, highlight sanitize, page-hit deep link with `hl`).
- [ ] Line 248: Build dashboard (period picker, KPIs, SVG trend, tops, pipeline card, print CSS).
- [ ] Line 249: Build exports (list + dialog + presigned download + `export.ready` toast).
- [ ] Line 250: E2E: search morphology (TC-SRCH-01), export xlsx download + open check.

### Phase F4 — Admin + hardening (week 6)

- [ ] Line 251: Build schemas (list/create/activate + JSON validation + reprocess impact).
- [ ] Line 252: Build users + api-keys (once-only secret UX) + audit table with diff expand.
- [ ] Line 253: Implement SSE resume (`Last-Event-ID`), reconnect backoff, multi-event routing.
- [ ] Line 254: a11y pass (axe on review/cases/login) + keyboard audit + contrast fixes.
- [ ] Line 255: Perf pass (bundle ≤ 350 KB, virtualize, debounce, throttle) + Lighthouse CI.
- [ ] Line 256: Full Playwright suite (15 scenarios from spec §4) green against staging.

---

## 22. Risks and mitigations

- Line 257: Risk: backend routes land later than UI → Mitigation: MSW mocks from openapi examples let F1/F2 proceed; contract tests catch drift.
- Line 258: Risk: scan images huge (300 DPI PNG) → Mitigation: backend serves downscaled preview + full on zoom; frontend preloads ≤ 2 pages.
- Line 259: Risk: bbox overlay misalignment on zoom → Mitigation: store bboxes in image-native coords, scale by rendered ratio; E2E asserts overlap on known fixture.
- Line 260: Risk: KZ legal terms mistranslated → Mitigation: glossary reviewed by client before F2; fallback to RU with badge.
- Line 261: Risk: ZIP upload expectation → Mitigation: confirm backend ZIP support in B2; else client-side `fflate` unpack with 2 GiB guard.
- Line 262: Risk: EventSource auth confusion → Mitigation: ticket flow implemented once in `useEvents`, reused everywhere; no JWT in URL ever.
- Line 263: Risk: Excel Cyrillic mojibake → Mitigation: download as binary blob (no text decode), E2E opens with `excelize` in CI (tests plan).
- Line 264: Risk: scope creep (schema builder, chat) → Mitigation: explicit non-goals in §1.2; new asks go to v2 backlog.

---

## 23. Definition of done

- Line 265: All routes in §4 implemented with guards; unknown role never sees forbidden nav.
- Line 266: Codegen types committed; `npm run codegen --check` clean in CI.
- Line 267: Review loop completable keyboard-only; draft survives reload; 412 never loses edits.
- Line 268: Every field with source scrolls to and highlights its lines; every highlight click focuses its field.
- Line 269: Search highlights sanitized (`em` only); no `dangerouslySetInnerHTML` with raw API HTML.
- Line 270: Exports download with correct filename + open in Excel (CI verifies via `excelize`).
- Line 271: SSE reconnect + resume verified (kill backend 10 s, events catch up).
- Line 272: `tsc --noEmit`, ESLint, Vitest, Playwright (Chromium+Firefox), Lighthouse budgets all green.
- Line 273: RU + KZ strings complete for operator surfaces; admin may fall back to RU with badge.
- Line 274: Bundle ≤ 350 KB gzip initial; review interactive < 1.5 s seeded.

---

## 24. Appendix: component inventory

- Line 275: Layout: `AppShell, Sidebar, Topbar, NetworkBanner, SseStatus`.
- Line 276: Auth: `LoginForm, ProviderSelect, LockoutTimer`.
- Line 277: Batches: `BatchWizard{MetaStep,FilesStep,ReviewStep}, FileRow, DedupNote, BatchProgressBar, StatusStack, ReprocessDialog, RegistryImportDialog`.
- Line 278: Review: `QueueTabs, TaskRow, ClaimNextButton, ScanPane{Thumbs,ZoomPan,BboxLayer}, FieldRow{editors}, ConfidenceBadge, QuoteSnippet, ConflictDialog, ApproveDialog{missing_ok}, HistoryPopover`.
- Line 279: Documents: `PipelineTimeline, PageViewer{OcrPanel}, ExtractionTable`.
- Line 280: Cases: `CasesTable, CompletenessBar, SavedViews, CaseCard{ProvenanceList,DocsGrid}, CorrectDialog`.
- Line 281: Search: `SearchBox, ScopeTabs, HitList{CaseHit,PageHit}`.
- Line 282: Dashboard: `PeriodPicker, KpiCards, TrendChart, TopsTables, PipelineCard`.
- Line 283: Exports: `ExportDialog{Columns,Filters}, ExportRow, DownloadButton`.
- Line 284: Admin: `SchemaList, SchemaCreate{JsonEditor,HintsEditor}, ActivateDialog{ReprocessRadio}, UserTable, KeyCreate{OnceSecret}, AuditTable{DiffExpand}`.
- Line 285: Shared: `DataTable, CursorPager, FilterBar, EmptyState, ErrorState{RequestId}, ConfirmDialog, Drawer, Toasts`.
- Line 286: Hooks: `useAuth, useCursorList, useEtag, useEvents, useUpload{sha256,presign}, useLocale, useDebouncedValue`.
- Line 287: Estimated total: ~70 components + 9 pages; each gets Vitest for logic + Playwright for flow (tests plan).
- Line 288: File layout: `web/src/{app,api,pages/{auth,batches,review,documents,cases,search,dashboard,exports,admin},components/{ui,review,scan},hooks,i18n,lib}`.

---

*End of frontend plan. Depends on: backend contracts (§6). Feeds into: integration plan (E2E envs) and tests plan (Playwright suite).*
