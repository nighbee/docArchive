# CLAUDE.md — how to work in this repository

Instructions for Claude Code and any contributor. Read this first; the rest of the project is described in `README.md`.

## What this project is

On-prem system that turns archives of scanned documents into a structured registry: upload → OCR → classify → LLM field extraction (with page + verbatim quote per field) → validation → review queue for doubtful cases → registry + search + export. Go modular monolith, React web UI, PostgreSQL + MinIO, local OCR/LLM. Spec: `docs/DocArchive_AI_full_spec.md`. The product name is not final; `docArchive` is the repo name only.

**Honesty baseline.** Accuracy on real documents has never been measured (the golden set `eval/golden/v1` is empty) and no run with real OCR/LLM has happened. Never state or imply otherwise; never write a number that was not produced by a command.

## The live journal (most important process rule)

The folder `live journal/` is the project's working memory. **Every meaningful change updates it, in the same commit as the code.**

- `live journal/JOURNAL.md` — append-only log, newest first. Add an entry per meaningful change (format below).
- `live journal/2026-11-04_plan.md` — canonical open-items tracker with `[ ]` / `[~]` / `[x]` boxes. Tick the box (with date and a one-line note) when you finish an item; add new items for anything you discover; never delete finished items.
- `live journal/2026-11-04_improvement_plan.md` — speed/accuracy backlog; record measured numbers next to the item they confirm or refute.
- New multi-step efforts get a new dated plan file (`YYYY-MM-DD_<topic>.md`) in the same folder and a line in `live journal/README.md`.

**Entry format** (`JOURNAL.md`):

```
## YYYY-MM-DD — short title
- What changed (files/areas, behaviour change).
- Bugs/findings discovered (even if not fixed) — also add a plan item.
- Evidence: the exact commands run and their result.
- Not verified: what was not run or cannot be checked here.
- Plan items: links/ids. Commit: <hash> (fill in after committing, or "uncommitted").
```

Rules: evidence or it did not happen ("passes" only for commands you ran); unverified things go under *Not verified*; correct old entries with a new entry, do not rewrite history; keep entries short and factual. If the journal and the code disagree, the code wins — fix the journal.

When to write an entry: new/changed behaviour, a bug found or fixed, a decision (why X not Y), a verification result (tests, benchmark, eval), a dependency or config change. Not needed for typo fixes and pure formatting.

## Repository map

```
cmd/            entry points and tools (docarchive, devmock, bench, calibrate, synthdoc, hashpass, webhook-receiver, anonymize[stub])
internal/app    composition root, runtime modes
internal/kernel errors, ETag, pagination, actor context
internal/platform  config, logger, postgres, queue, storage, httpserver, pipemetrics, auditlog
internal/modules   identity, ingest, ocr, extraction, review, registry, schema, audit, events, webhooks, pipeline
migrations/     goose SQL migrations (embedded)
api/openapi.yaml  API contract
configs/        extraction schemas, prompts, thresholds
web/            React + TypeScript UI
deploy/         docker, compose, k3s/helm, env examples
scripts/        install/upgrade/backup/restore/health scripts
eval/           golden set + evalrunner; test/  integration, contract, e2e, load
docs/           spec, runbooks, integrations, historical plans (docs/tasks are stale drafts)
live journal/   journal and plans (see above)
```

## Architecture rules (enforced by `.golangci.yml` depguard)

- Each module has `domain` → `application` → `infrastructure` / `transport`. Dependencies point inward only.
- `domain`: pure logic, no Fiber, pgx, MinIO, `internal/platform` or `internal/app`.
- `application`: declares ports (interfaces) and use cases; **must not import `github.com/jackc` or MinIO** — use `postgres.Tx` / `postgres.Querier` from `internal/platform/postgres` and queue ports (`queue.Commit`, `queue.Complete`).
- `infrastructure` implements ports (PostgreSQL, HTTP clients for OCR/LLM); `transport` holds Fiber handlers and queue job handlers.
- Wiring happens only in `internal/app`. Do not reach across modules; go through a port declared by the consumer (see `internal/app/*adapters*.go` for the pattern).
- Pipeline steps are queue jobs: idempotent (dedup keys), results + status change + next job enqueue in **one transaction** (the `queue.Commit` returned by a handler). Slow work (OCR/LLM calls) happens outside the transaction.
- Errors: `internal/kernel` typed errors → RFC 9457 problem+json. Mutating endpoints write an audit row (`docs/audit-coverage.md`).
- Extraction invariants: every field needs a quote found in the OCR text of the page; ungrounded or invalid fields get confidence 0 and go to review. Do not weaken this to make a test or metric pass.

## Commands

Task runner is `task` (no make). Use the Taskfile targets when they exist:

| Goal | Command |
| --- | --- |
| First setup | `task setup` |
| Infra (PostgreSQL, MinIO, devmock) | `task infra:up` |
| Run everything with reload | `task dev` (API on :8080); one mode: `task run -- worker-ocr` |
| Web UI | `cd web && npm ci && npm run dev` |
| Demo data | `task seed` |
| New migration | `task migrate:new -- <name>` |
| Everything CI runs | `task ci` / `task check` |
| Accuracy gate / benchmark | `task eval:gate` / `task bench` |

Verification before you call something done (run what applies, report what you ran):

```bash
gofmt -l internal cmd test eval          # must print nothing
go build ./... && go vet ./...
go vet -tags integration ./...
go test -count=1 ./...
cd web && npx tsc --noEmit && npx vitest run
```

Other test levels: integration `go test -tags integration ./test/integration/...` (needs `DATABASE_URL`, optional `TEST_MINIO_ENDPOINT`; database must be named `docarchive`; tests skip silently without env), contract `-tags contract`, E2E `cd web && npx playwright test`, load `test/load/k6`. `golangci-lint run ./...` enforces layer rules. Python OCR service tests: `python -m pytest deploy/compose/ocr/tests`.

Environment notes: on Windows `go test -race` needs a working gcc (WinLibs worked, the old MinGW did not); `go test ./...` is slow, run it in the background for big changes. Shell commands should run from the repo root.

## Coding conventions

- Go: `gofmt` clean, table-driven tests next to the code, fakes via the ports (no DB in unit tests), `errors.Is/As`, wrap with context. New behaviour needs a test; a bug fix needs a regression test.
- Config via environment variables defined in `internal/platform/config/config.go`; add every new variable to `.env.example` **and** `deploy/envs/*.env.example`, and document it in `README.md` if user-facing.
- Schema changes: new goose migration, never edit an applied one. Keep `api/openapi.yaml` and `web/src/api/schema.d.ts` (`npm run codegen`) in sync with API changes.
- Web: strings live in `web/src/i18n/{ru,kz}/*.json`; **ru and kz keys must stay in parity** (a test enforces it). Test with Vitest + MSW helpers in `web/src/test`.
- Scripts must pass `bash -n`; do not put secrets in the repo, compose files or env examples (use placeholders).
- Never use `cmd/anonymize` on real customer data — it is a stub that scrubs nothing.

## Working method

- Prefer small, verifiable steps; read the code before changing it; match existing patterns.
- For larger efforts write a short plan in `live journal/`, split into work packages with **disjoint file ownership** so they can run in parallel; do cross-package wiring as a separate step after the pieces land. Review every delegated diff and run the full verification yourself — an agent's report is not proof.
- Use lighter models for mechanical or well-bounded work (formatting, CI files, boilerplate, tests with a clear spec) and stronger models for cross-layer or accuracy-affecting work (OCR pipeline, extraction logic, concurrency).
- Do not weaken validators, thresholds, lint rules or tests to get green. If something cannot be verified here (real OCR/LLM, Docker image builds, Helm render, GitHub CI), say so in the journal under *Not verified*.
- Report honestly: failing tests with their output, skipped steps as skipped.

## Git

- Commit and push only when the user asks. Do not commit unrelated or generated noise; check `git status` first.
- Commit messages: imperative subject, short body explaining what and why; end with the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`. PR descriptions end with `🤖 Generated with [Claude Code](https://claude.com/claude-code)`.
- The journal update belongs in the same commit as the change; fill in the commit hash in a follow-up entry only if useful (not required).
- Never force-push `main`; never skip hooks.

## Quick pointers

- Open work and status: `live journal/2026-11-04_plan.md`; what happened: `live journal/JOURNAL.md`.
- Runbooks: `docs/runbooks/`. Evaluation: `eval/README.md`, `eval/GATE.md`. Audit coverage: `docs/audit-coverage.md`.
