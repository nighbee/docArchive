#!/usr/bin/env bash
# restore.sh — восстановление PG + MinIO из бэкапа scripts/backup.sh.
# Использование:
#   scripts/restore.sh --from backups/docarchive-YYYYMMDDTHHMMSSZ.tar.zst [--env-file .env] [--yes] [--help]
#   scripts/restore.sh --target-time "..."   # legacy: только печатает указания (pgBackRest/pg_dump вручную)
# Полный PITR (pgBackRest) — в I3-полном; сейчас: стоп → распаковка бэкапа →
# pg_restore + mc mirror → readyz → старт. Бэкап должен быть из backup.sh
# (manifest.json с pg_format: custom|plain).
set -euo pipefail

TARGET_TIME=""
FROM=""
YES=0
ENV_FILE=".env"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_BASE="$SCRIPT_DIR/../deploy/compose"

usage() {
  cat <<'EOF'
Использование:
  restore.sh --from БЭКАП [--env-file .env] [--yes]

  --from ПУТЬ      .tar.zst из scripts/backup.sh — обязателен (новый режим)
  --target-time ВР legacy-режим: только печатает указания (pgBackRest/pg_dump вручную)
  --env-file ПУТЬ  файл окружения (по умолчанию .env)
  --yes            не спрашивать подтверждение
  --help           эта справка

Порядок: стоп воркеров/api/scheduler → распаковка → pg_restore в postgres →
mc mirror в minio → readyz → старт → проверка 10 документов.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --from) FROM="$2"; shift 2 ;;
    --target-time) TARGET_TIME="$2"; shift 2 ;;
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --yes) YES=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

# --- legacy-режим: только указания, как раньше ---
if [[ -z "$FROM" ]]; then
  [[ -z "$TARGET_TIME" ]] && { echo "ОШИБКА: укажите --from БЭКАП (см. --help)" >&2; exit 2; }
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
exit 0
fi

# --- новый режим: восстановление из бэкапа backup.sh ---
[[ -f "$FROM" ]] || { echo "ОШИБКА: бэкап не найден: $FROM" >&2; exit 1; }
[[ -f "$ENV_FILE" ]] || { echo "ОШИБКА: $ENV_FILE не найден" >&2; exit 1; }
if [[ "$YES" != "1" ]]; then
  echo "ВНИМАНИЕ: restore ПЕРЕЗАПИШЕТ PostgreSQL и MinIO из $FROM"
  read -r -p "Продолжить? [y/N] " ans
  [[ "$ans" == "y" || "$ans" == "Y" ]] || { echo "Отменено."; exit 1; }
fi
# shellcheck disable=SC1090
set -a; source "$ENV_FILE"; set +a

WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT
echo "=== Шаг 1/6. Распаковка $FROM ==="
tar --zstd -xf "$FROM" -C "$WORKDIR"
D="$(find "$WORKDIR" -maxdepth 1 -mindepth 1 -type d | head -1)"
[[ -n "$D" && -f "$D/manifest.json" ]] || { echo "ОШИБКА: в архиве нет manifest.json (не бэкап backup.sh?)" >&2; exit 1; }
grep -q '"tool": "docarchive-backup"' "$D/manifest.json" || { echo "ОШИБКА: manifest не от backup.sh" >&2; exit 1; }
PG_FORMAT="$(grep -o '"pg_format": *"[^"]*"' "$D/manifest.json" | cut -d'"' -f4)"
echo "Формат PG-дампа: $PG_FORMAT"

dc() { docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" "$@"; }

echo "=== Шаг 2/6. Остановка (воркеры → api → scheduler) ==="
dc stop worker-ocr worker-llm scheduler api || true

echo "=== Шаг 3/6. Восстановление PostgreSQL ==="
if [[ -n "${DATABASE_URL:-}" ]]; then
  PGURL="$DATABASE_URL"
else
  PGURL="postgres://docarchive:docarchive@postgres:5432/docarchive?sslmode=disable"
fi
# Чистая заливка поверх текущей БД: custom → pg_restore --clean, plain → psql.
if [[ "$PG_FORMAT" == "custom" ]]; then
  dc exec -T postgres pg_restore --clean --if-exists --no-owner --dbname="$PGURL" < "$D/postgres.dump" \
    || dc exec -T postgres pg_restore --clean --if-exists --no-owner -U docarchive -d docarchive < "$D/postgres.dump"
else
  dc exec -T postgres psql "$PGURL" -v ON_ERROR_STOP=1 < "$D/postgres.dump"
fi

echo "=== Шаг 4/6. Восстановление MinIO (mc mirror из бэкапа) ==="
dc exec -T minio sh -c "mc alias set local http://localhost:9000 \"\$MINIO_ROOT_USER\" \"\$MINIO_ROOT_PASSWORD\" >/dev/null 2>&1 || true" || true
dc cp "$D/minio/" minio:/tmp/restore-data/ >/dev/null 2>&1 || {
  echo "ВНИМАНИЕ: docker cp в minio не удался — залейте minio/ из $FROM вручную:"
  echo "  mc mirror --overwrite $D/minio/ local/docarchive/"
}
dc exec -T minio mc mirror --overwrite /tmp/restore-data/ local/docarchive/ || {
  echo "ВНИМАНИЕ: mc mirror не удался — сверьте mc alias и залейте вручную (см. docs/runbooks/restore.md)."
}

echo "=== Шаг 5/6. readyz + старт (обратный порядок) ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080 || true
dc start scheduler api worker-llm worker-ocr || true

echo "=== Шаг 6/6. Финальный healthcheck ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080
echo "ВОССТАНОВЛЕНИЕ ЗАВЕРШЕНО (проверьте 10 случайных документов — см. docs/runbooks/restore.md)."
