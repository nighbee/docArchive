-- +goose Up
-- B0: columns required by api/openapi.yaml ExtractionSchemaInput that
-- 00001_init.sql did not carry.

ALTER TABLE extraction_schemas
  ADD COLUMN IF NOT EXISTS description TEXT,
  ADD COLUMN IF NOT EXISTS doc_types TEXT[] NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS confidence_threshold NUMERIC NOT NULL DEFAULT 0.85,
  ADD COLUMN IF NOT EXISTS required_fields TEXT[] NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS field_hints JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE extraction_schemas
  DROP COLUMN IF EXISTS field_hints,
  DROP COLUMN IF EXISTS required_fields,
  DROP COLUMN IF EXISTS confidence_threshold,
  DROP COLUMN IF EXISTS doc_types,
  DROP COLUMN IF EXISTS description;
