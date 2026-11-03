-- +goose Up
-- B4: review/registry/exports columns needed by the B4 endpoints.
-- cases.version powers ETag / If-Match (plan §4.4: cases derive ETag from
-- updated_at + version); cases.has_missing_fields backs the
-- ?has_missing_fields filter and is maintained by case writes
-- (link_case reconciliation in B3 keeps it fresh for pipeline rows).
-- exports.rows backs GET /exports/{id} rows.

ALTER TABLE cases
  ADD COLUMN IF NOT EXISTS version INT NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS has_missing_fields BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE exports
  ADD COLUMN IF NOT EXISTS rows INT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE exports DROP COLUMN IF EXISTS rows;
ALTER TABLE cases DROP COLUMN IF EXISTS has_missing_fields;
ALTER TABLE cases DROP COLUMN IF EXISTS version;
