-- Demo seed: 5 users (one per role + service), active force_majeure
-- schema v1, 3 batches, 10 cases + documents, review tasks in open/claimed/
-- done, extractions with fields + confidence, pages with OCR text.
-- Password for all local users: "password" (argon2id, login verified).
--
-- Regenerate a hash with: go run ./cmd/hashpass <password>

BEGIN;

-- Users ------------------------------------------------------------------
INSERT INTO users (id, login, display_name, role, source, password_hash, disabled) VALUES
  ('11111111-1111-1111-1111-111111111111', 'operator', 'Оператор демо', 'operator', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$Wn3wtN3qGhgz4J8u+fABXw$6lNyUYeUvxWVkwmErTvQ/H1SCrbAKCg6KtIGvOAOToo', false),
  ('22222222-2222-2222-2222-222222222222', 'analyst', 'Аналитик демо', 'analyst', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$Wn3wtN3qGhgz4J8u+fABXw$6lNyUYeUvxWVkwmErTvQ/H1SCrbAKCg6KtIGvOAOToo', false),
  ('33333333-3333-3333-3333-333333333333', 'manager', 'Менеджер демо', 'manager', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$Wn3wtN3qGhgz4J8u+fABXw$6lNyUYeUvxWVkwmErTvQ/H1SCrbAKCg6KtIGvOAOToo', false),
  ('44444444-4444-4444-4444-444444444444', 'admin', 'Администратор демо', 'admin', 'local',
   '$argon2id$v=19$m=65536,t=3,p=2$Wn3wtN3qGhgz4J8u+fABXw$6lNyUYeUvxWVkwmErTvQ/H1SCrbAKCg6KtIGvOAOToo', false),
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

-- Batches (3: processed, processing, open) + cases + documents -------------
INSERT INTO batches (id, name, status, grouping, tags, schema_id, created_by)
VALUES
  ('b0000000-0000-0000-0000-000000000001', 'Демо-пачка 2021', 'completed',
    'one_file_one_doc', '{demo}', 'a0000000-0000-0000-0000-000000000001',
    '11111111-1111-1111-1111-111111111111'),
  ('b0000000-0000-0000-0000-000000000002', 'Демо-пачка 2022 (в работе)', 'processing',
    'one_file_one_doc', '{demo}', 'a0000000-0000-0000-0000-000000000001',
    '11111111-1111-1111-1111-111111111111'),
  ('b0000000-0000-0000-0000-000000000003', 'Демо-пачка 2023 (открыта)', 'open',
    'by_folder', '{demo}', 'a0000000-0000-0000-0000-000000000001',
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
    'Д-202', '2021-06-02', 'Строительный подряд', 'задержка сроков', 'rejected', '2021-07-19'),
  ('c0000000-0000-0000-0000-000000000003', 'FM-2022-0003',
    '{"name":"ТОО Восток","bin":"444455556666"}',
    '{"name":"АО КТЖ","bin":"123456789012"}',
    'Д-303', '2022-01-20', 'Перевозка грузов', 'карантинные ограничения', 'recognized', '2022-02-11'),
  ('c0000000-0000-0000-0000-000000000004', 'FM-2022-0004',
    '{"name":"ИП Север","bin":"777788889999"}',
    '{"name":"ТОО Юг","bin":"000011112222"}',
    'Д-404', '2022-04-05', 'Аренда складов', 'закрытие границ', NULL, '2022-05-06'),
  ('c0000000-0000-0000-0000-000000000005', 'FM-2022-0005',
    '{"name":"ТОО Пример Логистик","bin":"210940001234"}',
    '{"name":"АО НК КТЖ","bin":"123456789012"}',
    '45-Д', '2020-01-15', 'Поставка подвижного состава', 'pandemic_restrictions', 'not_considered', '2021-04-12')
ON CONFLICT (id) DO NOTHING;

INSERT INTO documents (id, batch_id, case_id, doc_type, status, sha256,
  filename, content_type, size_bytes, object_key, page_count, version)
VALUES
  ('d0000000-0000-0000-0000-000000000001', 'b0000000-0000-0000-0000-000000000001',
    'c0000000-0000-0000-0000-000000000001', 'contract', 'indexed',
    '\x000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f',
    'Договор Д-101.pdf', 'application/pdf', 1048576, 'raw/demo/d-101.pdf', 2, 1),
  ('d0000000-0000-0000-0000-000000000002', 'b0000000-0000-0000-0000-000000000001',
    'c0000000-0000-0000-0000-000000000001', 'conclusion', 'indexed',
    '\x101112131415161718191a1b1c1d1e1f000102030405060708090a0b0c0d0e0f',
    'Заключение Д-101.pdf', 'application/pdf', 524288, 'raw/demo/conclusion-101.pdf', 1, 1),
  ('d0000000-0000-0000-0000-000000000003', 'b0000000-0000-0000-0000-000000000002',
    'c0000000-0000-0000-0000-000000000003', 'application', 'in_review',
    '\x202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f',
    'Заявление 303.jpg', 'image/jpeg', 1203344, 'raw/demo/app-303.jpg', 1, 1),
  ('d0000000-0000-0000-0000-000000000004', 'b0000000-0000-0000-0000-000000000002',
    'c0000000-0000-0000-0000-000000000004', 'contract', 'extracted',
    '\x303132333435363738393a3b3c3d3e3f404142434445464748494a4b4c4d4e4f',
    'Договор Д-404.pdf', 'application/pdf', 2097152, 'raw/demo/d-404.pdf', 3, 1),
  ('d0000000-0000-0000-0000-000000000005', 'b0000000-0000-0000-0000-000000000002',
    NULL, 'application', 'failed',
    '\x404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f',
    'Битая страница.pdf', 'application/pdf', 1024, 'raw/demo/broken.pdf', NULL, 1)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pages (document_id, page_no, image_key, ocr_text, ocr_confidence, lang)
VALUES
  ('d0000000-0000-0000-0000-000000000001', 1, 'pages/d0000000-0000-0000-0000-000000000001/1.png',
    'ДОГОВОР Д-101 поставка оборудования', 0.97, 'rus'),
  ('d0000000-0000-0000-0000-000000000001', 2, 'pages/d0000000-0000-0000-0000-000000000001/2.png',
    'Стороны: ТОО Альфа и ТОО Бета', 0.95, 'rus'),
  ('d0000000-0000-0000-0000-000000000002', 1, 'pages/d0000000-0000-0000-0000-000000000002/1.png',
    'признать обстоятельства форс-мажорными', 0.93, 'rus'),
  ('d0000000-0000-0000-0000-000000000003', 1, 'pages/d0000000-0000-0000-0000-000000000003/1.png',
    'Заявление: карантинные ограничения, КТЖ', 0.71, 'rus'),
  ('d0000000-0000-0000-0000-000000000004', 1, 'pages/d0000000-0000-0000-0000-000000000004/1.png',
    'ДОГОВОР Д-404 аренда складов', 0.88, 'rus')
ON CONFLICT (document_id, page_no) DO UPDATE SET
  image_key = EXCLUDED.image_key,
  ocr_text = EXCLUDED.ocr_text,
  ocr_confidence = EXCLUDED.ocr_confidence,
  lang = EXCLUDED.lang;

-- Extractions: indexed (auto), in-review (low confidence), extracted --------
INSERT INTO extractions (id, document_id, schema_id, fields, overall_confidence, model, status)
VALUES
  ('e0000000-0000-0000-0000-000000000001', 'd0000000-0000-0000-0000-000000000001',
    'a0000000-0000-0000-0000-000000000001',
    '{"case_number":{"value":"FM-2021-0001","confidence":0.99},
      "applicant":{"value":{"name":"ТОО Альфа","bin":"123456789012"},"confidence":0.97},
      "counterparty":{"value":{"name":"ТОО Бета","bin":"210987654321"},"confidence":0.96},
      "outcome":{"value":"recognized","confidence":0.95}}',
    0.97, 'mock', 'approved'),
  ('e0000000-0000-0000-0000-000000000002', 'd0000000-0000-0000-0000-000000000003',
    'a0000000-0000-0000-0000-000000000001',
    '{"case_number":{"value":"FM-2022-0003","confidence":0.93},
      "applicant":{"value":{"name":"ТОО Восток","bin":"444455556666"},"confidence":0.71},
      "counterparty":{"value":{"name":"АО КТЖ","bin":"123456789012"},"confidence":0.68},
      "outcome":{"value":null,"confidence":0.0}}',
    0.71, 'mock', 'pending_review'),
  ('e0000000-0000-0000-0000-000000000003', 'd0000000-0000-0000-0000-000000000004',
    'a0000000-0000-0000-0000-000000000001',
    '{"case_number":{"value":"FM-2022-0004","confidence":0.91},
      "applicant":{"value":{"name":"ИП Север","bin":"777788889999"},"confidence":0.87}}',
    0.86, 'mock', 'pending_review')
ON CONFLICT (document_id, schema_id) DO NOTHING;

-- Review tasks: open + claimed (operator holds one) --------------------------
INSERT INTO review_tasks (id, extraction_id, reason, assignee_id, status, claimed_at)
VALUES
  ('r0000000-0000-0000-0000-000000000001', 'e0000000-0000-0000-0000-000000000002',
    'missing_field:outcome,low_confidence:applicant', NULL, 'open', NULL),
  ('r0000000-0000-0000-0000-000000000002', 'e0000000-0000-0000-0000-000000000003',
    'low_confidence:applicant', '11111111-1111-1111-1111-111111111111', 'claimed', now() - interval '5 minutes')
ON CONFLICT (id) DO NOTHING;

-- Field correction history (audit-visible provenance) ------------------------
-- No ON CONFLICT: field_corrections has no unique constraint (append-only log);
-- seed targets fresh databases (task infra:reset), so plain INSERT is correct.
INSERT INTO field_corrections (extraction_id, field, old_value, new_value, user_id)
VALUES
  ('e0000000-0000-0000-0000-000000000002', 'circumstance',
    '"срыв поставки"', '"карантинные ограничения"',
    '11111111-1111-1111-1111-111111111111');

COMMIT;
