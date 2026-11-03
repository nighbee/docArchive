# Обновление

1. Бэкап PG + метка MinIO (автоматически в `upgrade.sh`, шаг 1).
2. `scripts/upgrade.sh --bundle dist/docarchive-offline-vNEW.tar.zst`
3. Миграции применяются Job `migrate` (K3s: pre-upgrade hook; Compose: `exec api docarchive migrate`).
4. Smoke: login → прогресс батча → поиск → экспорт (см. `healthcheck.sh` + ручной чек-лист).
5. При сбое: скрипт стопается ДО удаления данных; откат — `helm rollback docarchive <rev>` (K3s)
   или предыдущий бандл + `scripts/restore.sh` (Compose). Миграции обратно совместимы ≥ 1 релиз.

Финал: `scripts/healthcheck.sh --host https://<host>` — все `OK`.
