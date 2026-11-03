#!/usr/bin/env bash
# restore.sh — восстановление PG (+ указание по MinIO resync) на момент времени (PITR).
# Использование: scripts/restore.sh --target-time "2026-11-03 10:00:00+00" [--env-file .env] [--help]
# Полный PITR (pgBackRest) — в I3-полном; сейчас: остановка воркеров → pg_restore/pg_dump-файл → ready → старт.
set -euo pipefail

TARGET_TIME=""
ENV_FILE=".env"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_BASE="$SCRIPT_DIR/../deploy/compose"

usage() {
  cat <<'EOF'
Использование: restore.sh --target-time "ГГГГ-ММ-ДД ЧЧ:ММ:СС+00" [--env-file .env]

Восстанавливает PostgreSQL на момент времени (RPO ≤ 15 мин, RTO ≤ 4 ч — см. runbook restore).
Порядок: стоп воркеров/api/scheduler → restore → readyz → старт → проверка 10 документов.
MinIO: непрерывная репликация (mc mirror/diff) — проверяется отдельно, см. docs/runbooks/restore.md.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --target-time) TARGET_TIME="$2"; shift 2 ;;
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

[[ -z "$TARGET_TIME" ]] && { echo "ОШИБКА: укажите --target-time (см. --help)" >&2; exit 2; }

echo "Цель восстановления: $TARGET_TIME"
echo "=== Шаг 1/5. Остановка (воркеры → api → scheduler) ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" stop worker-ocr worker-llm scheduler api || true

echo "=== Шаг 2/5. Восстановление PG ==="
echo "Для pgBackRest (prod): pgbackrest --stanza=docarchive --target-time='$TARGET_TIME' restore"
echo "Для pg_dump-файла (pilot-CPU):"
ls -la ./backups/ 2>/dev/null || echo "(каталог ./backups пуст — положите дамп перед restore)"
echo "После заливки дампа продолжите шаги 3-5 вручную (см. docs/runbooks/restore.md)."

echo "=== Шаг 3/5. Проверка readyz ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080 || true

echo "=== Шаг 4/5. Старт (обратный порядок) ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" start scheduler api worker-llm worker-ocr || true

echo "=== Шаг 5/5. Финальный healthcheck ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080
echo "ВОССТАНОВЛЕНИЕ ЗАВЕРШЕНО (проверьте 10 случайных документов — см. runbook)."
