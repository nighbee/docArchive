# Восстановление (PITR)

Цели: RPO ≤ 15 мин (WAL-лаг), RTO ≤ 4 ч (стоп → ready). Дрилль — раз в квартал, лог в релиз-отчёт.

## Порядок (стоп)

воркеры → api → scheduler (обратный — при старте).

## pgBackRest (prod)

```
pgbackrest --stanza=docarchive --target-time="2026-11-03 10:00:00+00" restore
pgbackrest check
```

`archive_command` проверен при установке (`SELECT pg_switch_wal()` → файл в репо).

## pg_dump (pilot-CPU)

Залить дамп из `./backups/` в postgres, затем `readyz`.

## MinIO

Непрерывная репликация: `mc diff local/docarchive remote-backup/docarchive` в CronJob; алерт при `DIFF>0` дольше часа.
После restore PG: `mc mirror --overwrite` при необходимости + проверка 10 случайных документов.

## Проверка

`scripts/healthcheck.sh` → все `OK` → открыть 10 документов (originals + pages + extraction).

Тестовый restore — только в namespace `restore-test` с санитизированными секретами (прод PVC не трогать).
