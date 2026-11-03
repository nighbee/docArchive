# Ротация секретов (без даунтайма)

## JWT (`kid`)

1. Смонтировать новый ключ рядом со старым (Secret `docarchive-jwt`: `private-key-pem-2`).
2. Переключить `JWT_KID` на новый (`helm upgrade` / `.env` + рестарт api).
3. Наблюдать 15 мин (старые access-токены живут 15 мин).
4. Удалить старый ключ.

## DB / S3 (dual-credential окно)

1. Создать вторую пару (PG роль / MinIO access key) с теми же правами.
2. Добавить в Secret, рестарт воркеров по одному (rolling).
3. Проверить `readyz` + одну загрузку.
4. Удалить первую пару.

## LDAP bind / webhook secret

- LDAP bind pw: смена в AD → Secret `docarchive-ldap` → рестарт api (5 мин окно read-only допустимо).
- Webhook secret: двойное окно — принимать оба HMAC 24 ч, затем удалить старый (без потери доставок).

Проверка ротации на staging обязательна перед продом.

Финал: `scripts/healthcheck.sh` — все `OK`.
