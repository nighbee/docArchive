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
