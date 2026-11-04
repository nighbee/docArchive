# Восстановление (бэкапы backup.sh + PITR)

Цели: RPO ≤ 15 мин (WAL-лаг / свежий бэкап), RTO ≤ 4 ч (стоп → ready). Дрилль — раз в квартал, лог в релиз-отчёт.

## Быстрый путь: restore из бэкапа backup.sh

```bash
scripts/restore.sh --from backups/docarchive-20261105T120000Z.tar.zst --env-file .env
```

Порядок (внутри скрипта): распаковка → проверка manifest.json → стоп
(воркеры → api → scheduler) → pg_restore/psql в postgres → mc mirror в MinIO →
readyz → старт (обратный порядок) → финальный healthcheck.

Предупреждение: restore ПЕРЕЗАПИСЫВАЕТ текущие PostgreSQL и MinIO.
Без `--yes` скрипт спрашивает подтверждение.

## pgBackRest (prod, PITR на момент времени)

```
pgbackrest --stanza=docarchive --target-time="2026-11-03 10:00:00+00" restore
pgbackrest check
```

`archive_command` проверен при установке (`SELECT pg_switch_wal()` → файл в репо).

## Плановые бэкапы (pilot-CPU compose и K8s)

**Compose (pilot):** сервис `backup` в `deploy/compose/docker-compose.pilot.yml` запускает
`scripts/backup-loop.sh` → `scripts/backup.sh` (режим `BACKUP_MODE=direct`) сразу при старте и далее
каждые `BACKUP_INTERVAL_HOURS` (по умолчанию 24). Архивы — в томе `pilot-backups` (`/backups` в контейнере).
В воскресенье (`BACKUP_FULL_WEEKDAY=7`) запуск с `--full` (в архив попадает env).
`BACKUP_KEEP` (по умолчанию 18) — после каждого успешного бэкапа удаляются самые старые архивы сверх N.
Образ: `deploy/docker/backup.Dockerfile` (postgres:16-alpine + mc + zstd); собрать:
`docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.pilot.yml build backup`.

**K8s (Helm):** `backup.enabled: true` в values включает два CronJob: `<release>-backup-daily`
(`backup.schedule`, по умолчанию `0 2 * * *`) и `<release>-backup-full` (`backup.fullSchedule`, `0 3 * * 0`).
Архивы — в PVC `<release>-backups` (`backup.persistence`); при `persistence.enabled: false` бэкапы теряются вместе с подом.

**Где посмотреть последний бэкап:**

- Compose: `docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.pilot.yml exec backup cat /backups/LAST_SUCCESS`
  (UTC-метка последнего успешного архива); список архивов: `... exec backup ls -lh /backups`;
  журнал: `... logs backup`. Строка `backup ok` в логе = успех, `ОШИБКА` = неуспех (цикл продолжается).
- K8s: `kubectl -n docarchive get cronjob,job` (колонка LAST SCHEDULE; `kubectl logs job/<job>` для деталей).
  Метрика для алерта — `kube_cronjob_status_last_successful_time` (нужен kube-state-metrics).
- Prometheus: отдельной метрики логических бэкапов НЕТ. Правило `BackupStale` в
  `deploy/compose/prometheus-rules.yml` и `templates/monitoring/prometheus-rules.yaml` ссылается на
  `pgbackrest_last_backup_timestamp`, которую никто не экспортирует (pgBackRest не подключён) — то есть
  оно не сработает на pg_dump-бэкапы. До подключения PITR ориентируйтесь на `LAST_SUCCESS` и логи.

Restore из запланированного архива — тот же путь: `scripts/restore.sh --from <архив>`
(архив берётся из тома `pilot-backups` или PVC; скопируйте его на хост через `docker compose cp`).

## Вручную из pg_dump (pilot-CPU, без backup.sh)

Залить дамп из `./backups/` в postgres, затем `readyz`.

## MinIO

При restore из backup.sh: `mc mirror --overwrite` выполняется скриптом
(шаг 4/6) из распакованного `minio/` бэкапа. Непрерывная репликация между
restore: `mc diff local/docarchive remote-backup/docarchive` в CronJob;
алерт при `DIFF>0` дольше часа. После restore: проверка 10 случайных документов.

## Проверка

`scripts/healthcheck.sh` → все `OK` → открыть 10 документов (originals + pages + extraction).

Тестовый restore — только в namespace `restore-test` с санитизированными секретами (прод PVC не трогать).
