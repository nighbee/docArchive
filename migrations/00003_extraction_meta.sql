-- +goose Up
-- B0: extraction/review metadata for classify/extract/link steps.
-- auto_approved distinguishes the confident path at the API layer;
-- prompt/completion token counts feed llm_tokens_total;
-- lease_expires_at is the claim lease deadline (lazy + scheduler reclaim).

ALTER TABLE documents
  ADD COLUMN IF NOT EXISTS doc_type_confidence NUMERIC;

ALTER TABLE extractions
  ADD COLUMN IF NOT EXISTS auto_approved BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS prompt_tokens INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS completion_tokens INT NOT NULL DEFAULT 0;

ALTER TABLE review_tasks
  ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;

-- Migrate legacy 'approved' rows to the spec 'done' value idempotently.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'extractions_status_check_b0'
  ) THEN
    -- already migrated; no-op
    NULL;
  ELSE
    -- Widen the status check to the spec enum (API returns auto_approved).
    ALTER TABLE extractions DROP CONSTRAINT IF EXISTS extractions_status_check;
    ALTER TABLE extractions
      ADD CONSTRAINT extractions_status_check_b0
      CHECK (status IN ('pending_review','approved','auto_approved','superseded'));
  END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'review_tasks_status_check'
      AND pg_get_constraintdef(oid) LIKE '%approved%'
  ) THEN
    UPDATE review_tasks SET status = 'done' WHERE status = 'approved';
    ALTER TABLE review_tasks DROP CONSTRAINT review_tasks_status_check;
    ALTER TABLE review_tasks
      ADD CONSTRAINT review_tasks_status_check CHECK (status IN ('open','claimed','done'));
  END IF;
END $$;
-- +goose StatementEnd

-- Keep the open-task index useful after the rename.
DROP INDEX IF EXISTS review_tasks_open_idx;
CREATE INDEX IF NOT EXISTS review_tasks_open_idx ON review_tasks (status, created_at) WHERE status <> 'done';

-- +goose Down
DROP INDEX IF EXISTS review_tasks_open_idx;
CREATE INDEX IF NOT EXISTS review_tasks_open_idx ON review_tasks (status, created_at) WHERE status <> 'approved';

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'review_tasks_status_check'
  ) THEN
    UPDATE review_tasks SET status = 'approved' WHERE status = 'done';
    ALTER TABLE review_tasks DROP CONSTRAINT review_tasks_status_check;
    ALTER TABLE review_tasks
      ADD CONSTRAINT review_tasks_status_check CHECK (status IN ('open','claimed','approved'));
  END IF;
  IF EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'extractions_status_check_b0'
  ) THEN
    UPDATE extractions SET status = 'approved' WHERE status = 'auto_approved';
    ALTER TABLE extractions DROP CONSTRAINT extractions_status_check_b0;
    ALTER TABLE extractions
      ADD CONSTRAINT extractions_status_check CHECK (status IN ('pending_review','approved','superseded'));
  END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE review_tasks DROP COLUMN IF EXISTS lease_expires_at;
ALTER TABLE extractions
  DROP COLUMN IF EXISTS completion_tokens,
  DROP COLUMN IF EXISTS prompt_tokens,
  DROP COLUMN IF EXISTS auto_approved;
ALTER TABLE documents DROP COLUMN IF EXISTS doc_type_confidence;
