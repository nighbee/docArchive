# Implementation plan — code-doable leftovers (2026-11-04)

Source: `2026-11-04_plan.md` in this folder. Only items that can be finished in code without real hardware, real documents or the customer are included here. Each work package (WP) touches its own files so they can run in parallel.

| WP | Leftover item | Scope | Files touched | Done when |
| --- | --- | --- | --- | --- |
| WP1 | 1.7 integration compile break | Fix `test/integration/review_repo_test.go` (3 call sites) by wrapping the pool in an adapter satisfying `postgres.Beginner`; run `go vet -tags integration ./...`, then run `go test -tags integration ./test/integration/...` (Docker is available) and report failures | `test/integration/**` only | `go vet -tags integration ./...` clean; integration run result recorded |
| WP2 | 2.3 backup scheduling | Compose: `backup` service (profile `pilot`) running `scripts/backup.sh` on a cron-like loop; Helm: `templates/jobs/backup-cronjob.yaml` + `values.yaml` block (schedule, retention, PVC); remove the stale "added in I3" comment; runbook note | `deploy/**`, `docs/runbooks/restore.md` | `helm template` renders (if helm installed) or YAML parses; compose config validates |
| WP3 | 2.10 audit coverage | Table of every mutating endpoint → audit action; add one test per path that asserts an audit row/call is made (review field edit, approve/release, case PATCH, schema create/activate, user create/patch, api-key issue/revoke, reprocess, document PATCH). Where a path does NOT audit, add the audit call | `internal/modules/*/application/*`, tests | `go test ./...` green; table committed in `docs/audit-coverage.md` |
| WP4 | 3.6 frontend tests | Add Vitest + Testing Library tests for review work screen (claim/approve/release, field edit), upload wizard, search page, export page, admin users page (mock API via existing `web/src/mocks`) | `web/src/**/*.test.tsx` only (no production code changes unless a test exposes a bug, then report it) | `npx vitest run` green with ≥ 20 tests; `tsc --noEmit` clean |
| WP5 | 3.7 docs hygiene | Add a "Status: historical draft, see `leftover tasks/`" banner to each `docs/tasks/*-implementation-plan.md` | `docs/tasks/*.md` | banner present in all 5 files |

Out of scope here (need hardware, data or people): real end-to-end run, golden set, threshold tuning, Kazakh native review, real AD test, load/chaos tests, host install matrix, real anonymiser.

## Execution
- Work packages run in parallel on lower-tier models (Haiku); the lead reviews every diff, then runs `go build ./... && go vet ./... && go test ./...` and `cd web && npx tsc --noEmit && npx vitest run`.
- Then update `2026-11-04_plan.md` (ticks + Update log), commit, push `main`.
