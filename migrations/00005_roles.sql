-- +goose Up
-- B0: audit_log is append-only. The trigger in 00001 already blocks
-- UPDATE/DELETE for every role; this migration additionally revokes
-- write privileges from PUBLIC so a least-privilege app role cannot be
-- granted them by accident. Idempotent: safe to re-run.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'audit_log') THEN
    REVOKE UPDATE, DELETE ON audit_log FROM PUBLIC;
    REVOKE TRUNCATE ON audit_log FROM PUBLIC;
  END IF;
END $$;

-- +goose Down
-- Re-grant is a deliberate no-op: append-only must survive a down-migration.
-- The trigger still enforces immutability; this keeps goose up/down symmetric.
SELECT 1;
