-- +goose Up
-- Initial schema, from "Модель данных" in docs/DocArchive_AI_full_spec.md.

-- Identity --------------------------------------------------------------------

CREATE TABLE users (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  login          TEXT NOT NULL UNIQUE,
  display_name   TEXT NOT NULL DEFAULT '',
  role           TEXT NOT NULL CHECK (role IN ('operator','analyst','manager','admin','service')),
  source         TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local','ldap')),
  password_hash  TEXT,                                  -- argon2id; NULL for ldap/service
  failed_logins  INT NOT NULL DEFAULT 0,
  locked_until   TIMESTAMPTZ,
  disabled       BOOLEAN NOT NULL DEFAULT false,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE refresh_tokens (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  family_id   UUID NOT NULL,                           -- rotation chain; reuse revokes the family
  token_hash  BYTEA NOT NULL UNIQUE,
  expires_at  TIMESTAMPTZ NOT NULL,
  used_at     TIMESTAMPTZ,
  revoked_at  TIMESTAMPTZ,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE api_keys (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,  -- service account
  name        TEXT NOT NULL,
  prefix      TEXT NOT NULL UNIQUE,                    -- shown to the user, used for lookup
  key_hash    BYTEA NOT NULL,
  scopes      TEXT[] NOT NULL DEFAULT '{}',
  last_used_at TIMESTAMPTZ,
  revoked_at  TIMESTAMPTZ,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Extraction schemas ----------------------------------------------------------

CREATE TABLE extraction_schemas (
  id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name             TEXT NOT NULL,
  version          INT NOT NULL,
  json_schema      JSONB NOT NULL,
  prompt_template  TEXT NOT NULL,
  is_active        BOOLEAN NOT NULL DEFAULT false,
  created_by       UUID REFERENCES users(id),
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (name, version)
);
CREATE UNIQUE INDEX extraction_schemas_one_active ON extraction_schemas (name) WHERE is_active;

-- Ingest ----------------------------------------------------------------------

CREATE TABLE batches (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name        TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'open'
              CHECK (status IN ('open','processing','completed','completed_with_errors')),
  grouping    TEXT NOT NULL DEFAULT 'one_file_one_doc' CHECK (grouping IN ('one_file_one_doc','by_folder')),
  tags        TEXT[] NOT NULL DEFAULT '{}',
  schema_id   UUID REFERENCES extraction_schemas(id),
  total_docs  INT NOT NULL DEFAULT 0,
  created_by  UUID REFERENCES users(id),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Registry --------------------------------------------------------------------

CREATE TABLE cases (
  id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  case_number       TEXT UNIQUE,
  applicant         JSONB,                             -- {name, bin}
  counterparty      JSONB,
  contract_no       TEXT,
  contract_date     DATE,
  contract_subject  TEXT,
  circumstance      TEXT,                              -- closed category list
  period_from       DATE,
  period_to         DATE,
  outcome           TEXT CHECK (outcome IN ('recognized','rejected','not_considered','other')),
  decision_basis    TEXT,
  certificate_no    TEXT,
  filed_at          DATE,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  search_tsv        TSVECTOR GENERATED ALWAYS AS (
    to_tsvector('russian',
      coalesce(case_number,'') || ' ' ||
      coalesce(applicant->>'name','') || ' ' ||
      coalesce(counterparty->>'name',''))
  ) STORED
);
CREATE INDEX cases_search_idx ON cases USING GIN (search_tsv);
CREATE INDEX cases_filed_at_idx ON cases (filed_at);
CREATE INDEX cases_outcome_idx ON cases (outcome);

-- Documents -------------------------------------------------------------------

CREATE TABLE documents (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  batch_id      UUID NOT NULL REFERENCES batches(id),
  case_id       UUID REFERENCES cases(id),
  doc_type      TEXT CHECK (doc_type IN ('contract','application','conclusion','correspondence','other')),
  status        TEXT NOT NULL DEFAULT 'uploaded'
                CHECK (status IN ('uploaded','ocr_done','classified','extracted','in_review','approved','indexed','failed')),
  sha256        BYTEA NOT NULL UNIQUE,                 -- dedup of repeated uploads
  filename      TEXT NOT NULL,
  content_type  TEXT NOT NULL,
  size_bytes    BIGINT NOT NULL,
  object_key    TEXT NOT NULL,                         -- original file in MinIO
  page_count    INT,
  version       INT NOT NULL DEFAULT 1,                -- ETag / If-Match
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX documents_batch_status_idx ON documents (batch_id, status);
CREATE INDEX documents_case_idx ON documents (case_id);

CREATE TABLE pages (
  document_id     UUID NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  page_no         INT NOT NULL,
  image_key       TEXT NOT NULL,
  ocr_text        TEXT,
  ocr_lines       JSONB,                               -- [{text, bbox:[x,y,w,h], confidence}]
  ocr_confidence  NUMERIC(4,3),
  lang            TEXT,
  PRIMARY KEY (document_id, page_no)
);
CREATE INDEX pages_fts_ru_idx ON pages USING GIN (to_tsvector('russian', coalesce(ocr_text,'')));
CREATE INDEX pages_fts_simple_idx ON pages USING GIN (to_tsvector('simple', coalesce(ocr_text,''))); -- Kazakh

-- Extraction & review ---------------------------------------------------------

CREATE TABLE extractions (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  document_id         UUID NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  schema_id           UUID NOT NULL REFERENCES extraction_schemas(id),
  fields              JSONB NOT NULL,                  -- {field: {value, confidence, source:{page, bbox, quote}}}
  overall_confidence  NUMERIC(4,3),
  model               TEXT NOT NULL,
  status              TEXT NOT NULL DEFAULT 'pending_review'
                      CHECK (status IN ('pending_review','approved','superseded')),
  version             INT NOT NULL DEFAULT 1,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (document_id, schema_id)
);

CREATE TABLE review_tasks (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  extraction_id  UUID NOT NULL REFERENCES extractions(id) ON DELETE CASCADE,
  reason         TEXT NOT NULL,                        -- low_confidence | missing_required | quote_not_found | ...
  assignee_id    UUID REFERENCES users(id),
  status         TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','claimed','approved')),
  claimed_at     TIMESTAMPTZ,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX review_tasks_open_idx ON review_tasks (status, created_at) WHERE status <> 'approved';

CREATE TABLE field_corrections (
  id             BIGSERIAL PRIMARY KEY,
  extraction_id  UUID NOT NULL REFERENCES extractions(id) ON DELETE CASCADE,
  field          TEXT NOT NULL,
  old_value      JSONB,
  new_value      JSONB,
  user_id        UUID NOT NULL REFERENCES users(id),
  at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Exports, webhooks, idempotency ----------------------------------------------

CREATE TABLE exports (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  format      TEXT NOT NULL CHECK (format IN ('xlsx','csv')),
  filters     JSONB NOT NULL DEFAULT '{}',
  status      TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed')),
  object_key  TEXT,
  created_by  UUID NOT NULL REFERENCES users(id),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  finished_at TIMESTAMPTZ
);

CREATE TABLE webhooks (
  id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  url                   TEXT NOT NULL,
  events                TEXT[] NOT NULL,
  secret                TEXT NOT NULL,
  last_delivery_status  INT,
  created_by            UUID NOT NULL REFERENCES users(id),
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE idempotency_keys (
  key          UUID NOT NULL,
  user_id      UUID NOT NULL,
  method       TEXT NOT NULL,
  path         TEXT NOT NULL,
  status_code  INT NOT NULL,
  response     BYTEA NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),       -- purged after 24h by the scheduler
  PRIMARY KEY (user_id, key)
);

-- Pipeline queue --------------------------------------------------------------

CREATE TABLE jobs (
  id           BIGSERIAL PRIMARY KEY,
  kind         TEXT NOT NULL,                           -- preprocess | ocr | classify | extract | link_case | export
  payload      JSONB NOT NULL,
  status       TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed','dead')),
  priority     SMALLINT NOT NULL DEFAULT 0,
  attempts     INT NOT NULL DEFAULT 0,
  run_after    TIMESTAMPTZ NOT NULL DEFAULT now(),
  locked_by    TEXT,
  locked_at    TIMESTAMPTZ,
  last_error   TEXT,
  dedup_key    TEXT UNIQUE,                             -- kind:document_id:schema_version
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  finished_at  TIMESTAMPTZ
);
CREATE INDEX jobs_pick_idx ON jobs (kind, priority DESC, run_after) WHERE status = 'queued';
CREATE INDEX jobs_running_idx ON jobs (kind, locked_at) WHERE status = 'running';

-- Audit -----------------------------------------------------------------------

CREATE TABLE audit_log (
  id         BIGSERIAL PRIMARY KEY,
  actor_id   UUID,
  action     TEXT NOT NULL,
  entity     TEXT NOT NULL,
  entity_id  TEXT,
  diff       JSONB,
  request_id TEXT,
  at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_entity_idx ON audit_log (entity, entity_id, at);
-- Append-only: production deployments also REVOKE UPDATE, DELETE ON audit_log from the app role.
-- +goose StatementBegin
CREATE FUNCTION audit_log_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'audit_log is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER audit_log_no_update BEFORE UPDATE OR DELETE ON audit_log
  FOR EACH ROW EXECUTE FUNCTION audit_log_immutable();

-- +goose Down
DROP TABLE IF EXISTS audit_log, jobs, idempotency_keys, webhooks, exports, field_corrections,
  review_tasks, extractions, pages, documents, cases, batches, extraction_schemas,
  api_keys, refresh_tokens, users CASCADE;
DROP FUNCTION IF EXISTS audit_log_immutable();
