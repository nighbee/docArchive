# docArchive — AI-обработка архивных дел (пилот)

Контур: upload → preprocess → OCR → classify → extract → link → review → registry → export.
API: Go (Fiber), воркеры OCR/LLM, PostgreSQL + MinIO, очередь в PG, SSE-стриминг.
Веб: Vite + TS (`web/`). OCR: Paddle + Tesseract-fallback. LLM: любой OpenAI-совместимый (vLLM/Ollama/devmock).

Запуск (dev): `task setup && task infra:up && task dev`. См. `docs/runbooks/install.md`.

## Что реально, а что заглушка

Честный срез на текущую дату (детали — `leftover tasks/2026-11-04_plan.md`):

**Реально работает (код + тесты, без моков):**
- Приём файлов: presigned PUT, multipart (`/files`), ZIP-архивы сканов (`/archive` — Zip-Slip/zip-bomb guards, magic-sniffing), реестр-xlsx (`/registry-import`).
- Пагинация keyset, ETag/If-Match, идемпотентность, rate-limit (in-memory), аудит, вебхуки, SSE.
- Очередь с ретраями/backoff/dead-letter, `ReclaimStuck`, экспорт xlsx/csv с guard-формулами.
- Review: claim/lease/release, approve с обновлением реестра, provenance полей.
- Auth: локальные пользователи + LDAP, JWT (Ed25519) + ротация refresh, API-ключи, RBAC/скоупы, блокировка 423.
- Схемы извлечения с версионированием, `response_format: json_schema` при наличии схемы (`json_object` fallback).
- OCR-контракт: `POST /rasterize` (PDF/TIFF → настоящие PNG по страницам через PyMuPDF/Pillow + текстовый слой PDF) + `POST /predict` (Paddle, одна страница) + `POST /predict-tesseract?lang=` — совпадает с `deploy/compose/ocr/server.py` (полный контракт в его docstring) и `cmd/devmock`; выбор primary — `OCR_BACKEND=paddle|devmock`. Preprocess пишет `pages/<doc>/<n>.png` и `pages/<doc>/manifest.json`; OCR распознаёт страницу n только по её PNG. Страницы PDF с текстовым слоем ≥ `OCR_TEXT_LAYER_MIN_CHARS` (40, `0` — выкл.) берутся без OCR (`engine: "pdf-text"`); DPI рендера — `OCR_RASTER_DPI` (300).
- KZ-интерфейс: все 4 неймспейса переведены, паритет ru/kz проверяет тест.
- Бэкап/restore: `scripts/backup.sh` (PG + MinIO + manifest) + `restore.sh --from`; шифрование — LUKS2 на хосте (runbook).

**Заглушки и упрощения (осознанно):**
- `cmd/devmock` — мок LLM/OCR для CI и локальной разработки (DEVMOCK_FAIL/DEVMOCK_LLM_FIXTURE для инъекций ошибок).
- Реальные Paddle/Tesseract/vLLM гоняются только в compose/k3s (`deploy/`), не в unit-тестах.
- `cmd/anonymize` — заглушка (копирует файл, НЕ обезличивает): не использовать на реальных данных до замены (план §3.4).
- Точность ≥90% / review ≤20% — НЕ измерены: нужен golden set из 20–50 реальных документов (план §1.3–1.4).
- Redis rate-limit, pgBackRest PITR, KEDA-скейл в проде — задокументированы, но не внедрены (I3).

**Не входит в MVP** (по ТЗ): конструктор схем в UI, СЭД/ЭЦП, чат по архиву, дашборды кроме сводки, рукописный ввод.
