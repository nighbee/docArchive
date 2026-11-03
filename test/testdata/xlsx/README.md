# test/testdata/xlsx — бинарные XLSX отложены

Эталонные `.xlsx` (экспорт реестра, TC-EXPORT-*) бинарны и в git не хранятся.

Что лежит рядом:
- `../webhook/case.indexed.json` — пример webhook-payload `case.indexed`.
- OCR/LLM фикстуры: `../ocr/*.json`, `../llm/*.json` (формат = ответы devmock
  `POST /predict` и `POST /v1/chat/completions`).

Как сгенерировать эталон локально:
1. `task stack:up` (api + minio).
2. Импортировать реестр из 3000 строк через `POST /batches/{id}/registry-import`.
3. `POST /api/v1/exports` → скачать `export-<id>.xlsx` → положить в
   `test/testdata/xlsx/export-3k.xlsx` (gitignored, только для ручной сверки).

CI сверяет экспорт по контракту (статус/шапка/число строк через API),
а не побайтово — бинарь для этого не нужен.
