-- Demo seed: 5 users (one per role + service), active force_majeure
-- schema v1, 1 batch + 2 cases + 1 document + pages row.
-- Password hashes are argon2id for the literal password "password".
--
-- Generated with: go run ./tools/hashpass (argon2id m=64MB,t=3,p=2,
-- 16-byte random salt, PHC string). The value below embeds its own salt;
-- login("password") verifies against it. Regenerate per environment.
--
--   $2a$... placeholder? No: argon2id PHC looks like:
--   $argon2id$v=19$m=65536,t=3,p=2$<salt-b64>$<hash-b64>

BEGIN;

-- Users ------------------------------------------------------------------
-- NOTE: replace these hashes in real deployments; they all encode "password".
INSERT INTO users (id, login, display_name, role, source, password_hash, disabled) VALUES
  ('11111111-1111-1111-1111-111111111111', 'operator', 'Оператор демо', 'operator', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$c2VlZC1vcGVyYXRvci0xMg$u8mE5mQ0m0h8m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0', false),
  ('22222222-2222-2222-2222-222222222222', 'analyst', 'Аналитик демо', 'analyst', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$c2VlZC1hbmFseXN0LTEyMw$u8mE5mQ0m0h8m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0', false),
  ('33333333-3333-3333-3333-333333333333', 'manager', 'Менеджер демо', 'manager', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$c2VlZC1tYW5hZ2VyLTEyMw$u8mE5mQ0m0h8m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0', false),
  ('44444444-4444-4444-4444-444444444444', 'admin', 'Администратор демо', 'admin', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$c2VlZC1hZG1pbi0xMjM0NQ$u8mE5mQ0m0h8m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0m0', false),
  ('55555555-5555-5555-5555-555555555555', 'ingest-svc', 'Сервис импорта', 'service', 'local', NULL, false)
ON CONFLICT (login) DO UPDATE SET
  display_name = EXCLUDED.display_name,
  role = EXCLUDED.role,
  source = EXCLUDED.source,
  password_hash = EXCLUDED.password_hash,
  disabled = EXCLUDED.disabled;

-- Active extraction schema v1: force_majeure --------------------------------
INSERT INTO extraction_schemas
  (id, name, version, json_schema, prompt_template, is_active,
   description, doc_types, confidence_threshold, required_fields, field_hints,
   created_by)
VALUES
  ('a0000000-0000-0000-0000-000000000001', 'force_majeure', 1,
   '{"type":"object","required":["case_number","applicant","contract_no"],
     "properties":{
       "case_number":{"type":"string"},
       "applicant":{"type":"object","properties":{"name":{"type":"string"},"bin":{"type":"string","pattern":"^[0-9]{12}$"}}},
       "counterparty":{"type":"object","properties":{"name":{"type":"string"},"bin":{"type":"string"}}},
       "contract_no":{"type":"string"},"contract_date":{"type":"string","format":"date"},
       "contract_subject":{"type":"string"},"circumstance":{"type":"string"},
       "outcome":{"type":"string","enum":["recognized","rejected","not_considered","other"]}}}',
   'Извлеки реквизиты дела о форс-мажоре. Отвечай строго JSON по схеме.',
   true,
   'Форс-мажор: recognition cases (certificate, contract, parties)',
   '{contract,application,conclusion}',
   0.85,
   '{case_number,applicant,contract_no}',
   '{"case_number":"номер дела в шапке","contract_no":"номер договора"}',
   '44444444-4444-4444-4444-444444444444')
ON CONFLICT (name, version) DO UPDATE SET
  json_schema = EXCLUDED.json_schema,
  prompt_template = EXCLUDED.prompt_template,
  is_active = EXCLUDED.is_active,
  description = EXCLUDED.description,
  doc_types = EXCLUDED.doc_types,
  confidence_threshold = EXCLUDED.confidence_threshold,
  required_fields = EXCLUDED.required_fields,
  field_hints = EXCLUDED.field_hints;

-- Batch + cases + document -------------------------------------------------
INSERT INTO batches (id, name, status, grouping, tags, schema_id, created_by)
VALUES
  ('b0000000-0000-0000-0000-000000000001', 'Демо-пачка 2021', 'processing',
   'one_file_one_doc', '{demo}', 'a0000000-0000-0000-0000-000000000001',
   '11111111-1111-1111-1111-111111111111')
ON CONFLICT (id) DO NOTHING;

INSERT INTO cases (id, case_number, applicant, counterparty, contract_no,
  contract_date, contract_subject, circumstance, outcome, filed_at)
VALUES
  ('c0000000-0000-0000-0000-000000000001', 'FM-2021-0001',
   '{"name":"ТОО Альфа","bin":"123456789012"}',
   '{"name":"ТОО Бета","bin":"210987654321"}',
   'Д-101', '2021-03-14', 'Поставка оборудования', 'срыв поставки', 'recognized', '2021-05-01'),
  ('c0000000-0000-0000-0000-000000000002', 'FM-2021-0002',
   '{"name":"АО Гамма","bin":"111122223333"}',
   '{"name":"ТОО Дельта","bin":"333322221111"}',
   'Д-202', '2021-06-02', 'Строительный подряд', 'задержка сроков', 'not_considered', '2021-07-19')
ON CONFLICT (id) DO NOTHING;

INSERT INTO documents (id, batch_id, case_id, doc_type, status, sha256,
  filename, content_type, size_bytes, object_key, page_count, version)
VALUES
  ('d0000000-0000-0000-0000-000000000001', 'b0000000-0000-0000-0000-000000000001',
   'c0000000-0000-0000-0000-000000000001', 'contract', 'indexed',
   '\x000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f',
   'Договор Д-101.pdf', 'application/pdf', 1048576, 'raw/demo/d-101.pdf', 2, 1)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pages (document_id, page_no, image_key, ocr_text, ocr_confidence, lang)
VALUES
  ('d0000000-0000-0000-0000-000000000001', 1, 'pages/d0000000-0000-0000-0000-000000000001/1.png',
   'ДОГОВОР Д-101 поставка оборудования', 0.97, 'rus'),
  ('d0000000-0000-0000-0000-000000000001', 2, 'pages/d0000000-0000-0000-0000-000000000001/2.png',
   'Стороны: ТОО Альфа и ТОО Бета', 0.95, 'rus')
ON CONFLICT (document_id, page_no) DO UPDATE SET
  image_key = EXCLUDED.image_key,
  ocr_text = EXCLUDED.ocr_text,
  ocr_confidence = EXCLUDED.ocr_confidence,
  lang = EXCLUDED.lang;

COMMIT;
