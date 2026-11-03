# Шов СЭД (проект, вне MVP — 2 страницы, RU)

## Стр. 1. Входящие (СЭД → DocArchive)

- Сервисные API-ключи: `POST /api-keys {name, scopes, allowed_ips}`; скоупы `documents:write`, `cases:read`.
- Интегратор опрашивает `GET /cases?sort=-updated` либо подписывается на вебхуки.
- Идемпотентность: заголовок `Idempotency-Key` (uuid) на `POST /batches`, `POST /exports`.
- ETag: `If-Match` на `PATCH /documents/{id}`, `PATCH /extractions/{id}/fields`.
- Лимиты: 600/мин на пользователя, 20/мин на `/auth/login`.

## Стр. 2. Исходящие (DocArchive → СЭД)

- Событие `case.indexed`: `{case_id, case_number, outcome, document_ids}` + ссылка `GET /cases/{id}`.
- Версионирование payload v1: только additive-изменения; rename/remove — новая major-версия + dual-run один релиз.
- Поддержка: контакты, SLA и ранбуки — в хендовер-пакете пилота.

## Не-цели v2 (отложено)

ЭЦП-подпись, нативные вложения СЭД, дуплексная синхронизация — v2.
MVP-обмен: файлы (Excel) + события (вебхуки).
