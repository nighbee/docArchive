# Audit coverage

Spec requirement: "журнал всех правок" — every mutating action writes an audit row.
Rows go to `audit_log` through `audit.Service.Write`. Status legend:

- **audited, same tx**: the row is written in the same transaction as the change.
- **audited, own tx**: the row is written in its own short transaction after the change commits (see caveats).
- **existed**: already audited before this pass; a test was added here.
- **not audited**: read-only or session-only; reason given.

Actor comes from the explicit argument where the service takes one, otherwise from
`kernel.ActorFrom(ctx)`, which the auth middleware sets for every resolved request
(`httpserver.SetAuthContext`). Background jobs have no actor (nil).

## Route coverage

| Route | Service method | Audit action | Test | Status |
|---|---|---|---|---|
| POST /api/v1/users | identity `UserService.Create` | `user.create` | `TestUserCreateAuditsActorWithoutPassword` | audited, own tx |
| PATCH /api/v1/users/{user_id} | identity `UserService.Update` | `user.update` (role/status old→new) | `TestUserUpdateAuditsRoleAndStatusChanges` | audited, own tx |
| POST /api/v1/api-keys | identity `APIKeyService.Create` | `apikey.create` (no secret, no hash) | `TestAPIKeyCreateAuditsWithoutSecret` | audited, own tx |
| DELETE /api/v1/api-keys/{key_id} | identity `APIKeyService.Revoke` | `apikey.revoke` | `TestAPIKeyRevokeAudits` | audited, own tx |
| POST /api/v1/auth/login | identity `AuthService.Login` | — | — | not audited: login failures are optional per the task |
| POST /api/v1/auth/refresh | identity `AuthService.Refresh` | — | — | not audited: token rotation, no business data |
| POST /api/v1/auth/logout | identity `AuthService.Logout` | — | — | not audited: session revoke only |
| POST /api/v1/events/ticket | events `TicketStore.Mint` | — | — | not audited: in-memory SSE ticket, no DB write |
| POST /api/v1/batches | ingest `Service.CreateBatch` | `batch.create` | `TestCreateBatchAuditsActor` | audited, own tx |
| POST /api/v1/batches/{id}/uploads | ingest `UploadService.RequestUploads` | — | — | not audited: mints HMAC upload tickets, reads only |
| POST /api/v1/batches/{id}/uploads/complete | ingest `UploadService.CompleteUploads` | `upload.complete` (counts, close_batch) | `TestUploadPathsJournalOneRowEach/complete_writes_upload.complete` | audited, own tx |
| POST /api/v1/batches/{id}/files | ingest `UploadService.StoreMultipart` | `upload.multipart` | `TestUploadPathsJournalOneRowEach/multipart_writes_upload.multipart` | audited, own tx |
| POST /api/v1/batches/{id}/archive | ingest `UploadService.StoreZipArchive` | `upload.archive` (one row per archive) | `TestUploadPathsJournalOneRowEach/zip_writes_one_upload.archive_row,_not_one_per_member` | audited, own tx |
| POST /api/v1/batches/{id}/registry-import | ingest `UploadService.StageRegistryImport` | `registry_import.stage` | `TestUploadPathsJournalOneRowEach/registry_import_stage_writes_registry_import.stage` | audited, own tx (worker row upserts: see GAP 1) |
| PATCH /api/v1/documents/{id} | ingest `Service.PatchDocument` | `document.patch` | `TestPatchDocumentAuditsInSameTx`, `TestPatchDocumentAuditFailureRollsBack` | audited, same tx |
| POST /api/v1/documents/{id}/reprocess | ingest `Service.Reprocess` | `document.reprocess` | `TestReprocessAuditsInSameTx` | audited, same tx |
| POST /api/v1/exports | registry `ExportService.Create` | `export.request` | `TestExportAuditWrites` (registry/transport/jobs) | existed |
| (worker) export run | registry `ExportService.RunExport` | `export.complete` (actorless) | `TestExportAuditWrites` | existed |
| PATCH /api/v1/cases/{case_id} | registry `CaseService.Patch` | `case.correct` | `TestCasePatchWritesAuditRow`, `TestCasePatchAuditFailureDoesNotCommit` | existed, test added |
| POST /api/v1/review-tasks/{id}/claim | review `Service.Claim` | `review_task.claim` | `TestAuditClaimWritesRow` | existed, test added |
| POST /api/v1/review-tasks/{id}/approve | review `Service.Approve` | `review_task.approve` | `TestAuditApproveWritesRow` | existed, test added |
| POST /api/v1/review-tasks/{id}/release | review `Service.Release` | `review_task.release` | `TestAuditReleaseWritesRow` | existed, test added |
| PATCH /api/v1/extractions/{id}/fields | review `Service.CorrectFields` | `extraction.correct` (field old→new, comment) | `TestAuditCorrectFieldsWritesRow` | existed, test added |
| POST /api/v1/schemas | schema `Service.Create` | `schema.create` | `TestSchemaCreateAuditsRow` | audited, own tx |
| POST /api/v1/schemas/{id}/activate | schema `Service.Activate` | `schema.activate` (mode, jobs_queued) | `TestSchemaActivateAuditsModeAndJobs`, `TestSchemaActivateFailureWritesNoRow` | audited, own tx |
| POST /api/v1/webhooks | webhooks `Service.Create` | `webhook.create` (url, events; no secret) | `TestWebhookCreateAuditsWithoutSecret` | audited, own tx |
| DELETE /api/v1/webhooks/{id} | webhooks `Service.Delete` | `webhook.delete` | `TestWebhookDeleteAudits`, `TestWebhookDeleteMissingWritesNoRow` | audited, own tx |

Audit helper tests: `internal/platform/auditlog/auditlog_test.go`,
actor propagation: `internal/platform/httpserver/actor_test.go`,
`internal/kernel/actor_test.go`.

## Wiring

- `internal/platform/auditlog`: `WriteFunc` (matches `audit.Service.Write`) and `Record`.
  `Record` opens a tx, passes the actor from ctx, and commits.
- Services with no transaction of their own (identity users/keys, schema, webhooks, ingest
  batch/upload/registry stage) get `WithAudit(pool, write)` and call `auditlog.Record`.
- Services that already hold a tx (ingest `PatchDocument`, `Reprocess`) write the row with that tx.
- `internal/app/api.go` wires `auditMod.Service.Write` into identity, schema, webhooks and ingest.
- Registry and review keep their existing `Auditor` ports (`registryAudit`, `reviewAudit` adapters).

## GAPs and caveats

1. **GAP (partial): registry-import worker row upserts.** The `registry_import` job
   (`internal/modules/ingest/transport/jobs/registry_import.go`) upserts case rows one by one.
   Only the user's stage request (`registry_import.stage`) is journaled. Reason: the job has no
   auditor, and per-row rows would flood the log. A single summary row at job completion would
   close this; not done in this pass.
2. **Caveat: non-atomic rows for own-tx services.** For users, API keys, schemas, webhooks, batches,
   uploads and registry staging, the repository writes commit first, then the audit row commits in
   a separate transaction. A crash between the two leaves a change without its row, and an audit
   failure returns 500 although the change is committed. Closing this needs those repositories to
   accept a `postgres.Querier` per call, as `ingest.DocumentRepository` already does. Too invasive
   for this pass, so it is listed rather than forced.
3. **GAP (partial): upload failures mid-batch.** `CompleteUploads` and `StoreMultipart` return an
   error when a DB error hits after some documents were already created. Those documents have no
   journal row. The success path always writes one row per request.
4. **Granularity.** Uploads are journaled once per request (with counts), not once per document.
   Schema activation is journaled once; the reprocess jobs it enqueues are not listed individually.
5. **Not journaled by design:** login (including failures), refresh, logout, ticket mint, upload
   ticket minting. None of these changes business data.
