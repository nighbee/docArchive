-- +goose Up
-- B0: trigram indexes power the link_case fuzzy step
-- (applicant/bin + contract_no, applicant name similarity > 0.8).

CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX IF NOT EXISTS cases_applicant_name_trgm_idx
  ON cases USING GIN ((applicant->>'name') gin_trgm_ops);
CREATE INDEX IF NOT EXISTS cases_counterparty_name_trgm_idx
  ON cases USING GIN ((counterparty->>'name') gin_trgm_ops);
CREATE INDEX IF NOT EXISTS cases_case_number_trgm_idx
  ON cases USING GIN (case_number gin_trgm_ops);

-- +goose Down
DROP INDEX IF EXISTS cases_case_number_trgm_idx;
DROP INDEX IF EXISTS cases_counterparty_name_trgm_idx;
DROP INDEX IF EXISTS cases_applicant_name_trgm_idx;
-- Extension intentionally kept: DROP EXTENSION would break other objects
-- if other migrations adopted trgm in the meantime (goose-safe no-op).
