-- +goose Up
-- B0/I4: least-privilege roles. The trigger in 00001 already blocks
-- UPDATE/DELETE on audit_log for every role. This migration:
-- 1) revokes write privileges from PUBLIC (idempotent, safe to re-run);
-- 2) creates docarchive_migrate (owner/DDL, used by the migrate Job only),
--    docarchive_app (DML, no DDL, no audit UPDATE/DELETE), and
--    docarchive_ro (SELECT-only BI reader, future use).
-- Roles are created only when absent so existing installs keep working.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'audit_log') THEN
    REVOKE UPDATE, DELETE ON audit_log FROM PUBLIC;
    REVOKE TRUNCATE ON audit_log FROM PUBLIC;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'docarchive_migrate') THEN
    CREATE ROLE docarchive_migrate WITH LOGIN;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'docarchive_app') THEN
    CREATE ROLE docarchive_app WITH LOGIN;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'docarchive_ro') THEN
    CREATE ROLE docarchive_ro WITH LOGIN;
  END IF;
END $$;
-- +goose StatementEnd

-- Ownership stays with the migration executor (table owner); app role gets
-- DML on business tables, SELECT on schemas for reads, and sequence usage.
-- Wrapped in a second DO block so a missing table (partial 00001 apply)
-- fails loudly instead of silently skipping grants.
-- +goose StatementBegin
DO $$
BEGIN
  GRANT CONNECT ON DATABASE docarchive TO docarchive_app, docarchive_ro;
END $$;
-- +goose StatementEnd
GRANT USAGE ON SCHEMA public TO docarchive_app, docarchive_ro;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO docarchive_migrate;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  batches, documents, pages, extractions, review_tasks, field_corrections,
  cases, jobs, exports, webhooks, idempotency_keys, refresh_tokens, api_keys, users
  TO docarchive_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO docarchive_app;
REVOKE UPDATE, DELETE ON audit_log FROM docarchive_app;
GRANT INSERT, SELECT ON audit_log TO docarchive_app;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO docarchive_ro;
ALTER DEFAULT PRIVILEGES FOR ROLE docarchive_migrate IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO docarchive_app;
ALTER DEFAULT PRIVILEGES FOR ROLE docarchive_migrate IN SCHEMA public
  GRANT SELECT ON TABLES TO docarchive_ro;

-- +goose Down
-- Re-grant is a deliberate no-op: append-only must survive a down-migration.
-- The trigger still enforces immutability; this keeps goose up/down symmetric.
-- Roles are intentionally kept (dropping them could strand the app).
SELECT 1;
