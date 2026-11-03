# Вебхуки (интеграция)

Исходящие уведомления о событиях конвейера во внешние системы заказчика.

## CRUD

- `POST /webhooks {url, events[], secret}` — подписка (admin). Секрет ≥ 16 символов, хранится только на сервере.
- `GET /webhooks` — список подписок.
- `DELETE /webhooks/{id}` — удаление.

События: `document.status_changed`, `review_task.created`, `case.indexed`,
`batch.completed`, `export.ready`.

## Форма доставки

`POST {url}` с JSON:

```json
{"id": "evt_...", "type": "case.indexed", "created_at": "2026-11-03T07:07:22Z",
 "data": {"case_id": "e8c3...", "case_number": "1245/21", "outcome": "recognized", "documents": 4}}
```

Заголовок `X-Signature: sha256=<HMAC-SHA256(secret, body)>`, hex в нижнем регистре.

## Проверка HMAC

Go:

```go
mac := hmac.New(sha256.New, []byte(secret))
mac.Write(body)
want := hex.EncodeToString(mac.Sum(nil))
ok := hmac.Equal([]byte(got), []byte(want))
```

Python:

```python
import hmac, hashlib
want = hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()
ok = hmac.compare_digest(got, want)
```

## Семантика

- At-least-once: 8 попыток, экспоненциальный бэкофф, таймаут 10 с.
- `last_delivery_status` фиксируется; пайплайн не блокируется.
- http разрешён только вне prod; в prod — только https.
- Минимизация: по умолчанию только ID + enum + метки времени; полный OCR-текст НИКОГДА не уходит в вебхуки.
