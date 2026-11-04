#!/usr/bin/env bash
# backup.sh — бэкап PostgreSQL + MinIO + конфиг в один .tar.zst с manifest.json.
# Использование: scripts/backup.sh [--env-file .env] [--out-dir ./backups] [--full] [--help]
#   --full  добавить .env в архив (еженедельный "полный" бэкап; иначе секреты НЕ копируются)
# Режимы (BACKUP_MODE):
#   host    (по умолчанию) — запуск на хосте: pg_dump и mc внутри контейнеров через docker compose exec.
#   direct  — запуск внутри контейнера backup (compose / K8s CronJob): pg_dump и mc ходят в
#             postgres и minio по сети; настройки берутся из окружения контейнера.
# Расписание: compose-сервис backup (scripts/backup-loop.sh, интервал BACKUP_INTERVAL_HOURS),
#             Helm CronJob (templates/jobs/backup-cronjob.yaml), на хосте — cron 0 2 * * *.
# Retention: BACKUP_KEEP=N — после успешного бэкапа удаляются самые старые архивы сверх N новых.
#            0 (по умолчанию) — ничего не удалять, только предупреждение (старое поведение).
# Маркер последнего успеха: $OUT_DIR/LAST_SUCCESS (UTC-метка TS архива).
set -euo pipefail

ENV_FILE=".env"
OUT_DIR="./backups"
FULL=0
MODE="${BACKUP_MODE:-host}"

usage() {
  cat <<'EOF'
Использование: backup.sh [--env-file ПУТЬ] [--out-dir ДИР] [--full]

  --env-file ПУТЬ  файл окружения (по умолчанию .env; в режиме direct необязателен)
  --out-dir ДИР    каталог бэкапов (по умолчанию ./backups)
  --full           включить .env в архив (еженедельно; иначе секреты исключены)
  --help           эта справка

Переменные: BACKUP_MODE=host|direct (по умолчанию host), BACKUP_KEEP=N (0 = не удалять),
            S3_ENDPOINT, S3_ACCESS_KEY, S3_SECRET_KEY, S3_USE_SSL, S3_BUCKET, DATABASE_URL.
            В режиме direct нужны S3_ACCESS_KEY и S3_SECRET_KEY из окружения.

Состав архива docarchive-YYYYMMDDTHHMMSSZ.tar.zst:
  manifest.json   (tool, created_at, pg_format, minio_buckets, includes_env, hostname)
  postgres.dump   (pg_dump, custom format)
  minio/          (mc mirror --overwrite постранично: raw/, pages/, imports/, exports/)
  env/            (DATABASE_URL без пароля + .env только при --full)

Метрики и Sentry — только если настроены (BACKUP_METRICS_URL / SENTRY_DSN).
Код возврата: 0 — ок, 1 — ошибка (cron алертит по non-zero).
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --full) FULL=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

case "$MODE" in
  host|direct) ;;
  *) echo "ОШИБКА: BACKUP_MODE должен быть host или direct (сейчас: $MODE)" >&2; exit 2 ;;
esac

if [[ -f "$ENV_FILE" ]]; then
  # shellcheck disable=SC1090
  set -a; source "$ENV_FILE"; set +a
elif [[ "$MODE" == "host" ]]; then
  echo "ОШИБКА: $ENV_FILE не найден" >&2
  exit 1
fi

TS="$(date -u +%Y%m%dT%H%M%SZ)"
WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT
D="$WORKDIR/docarchive-$TS"
mkdir -p "$D/minio" "$D/env" "$OUT_DIR"

fail() { echo "ОШИБКА backup: $1" >&2; exit 1; }

# Источник env для env/ и --full: файл, если он есть; иначе живое окружение контейнера.
ENV_SRC="$ENV_FILE"
if [[ ! -f "$ENV_SRC" ]]; then
  ENV_SRC="$WORKDIR/env.live"
  printenv | sort > "$ENV_SRC"
fi

echo "=== Шаг 1/4. PostgreSQL (pg_dump custom, режим $MODE) ==="
if [[ -n "${DATABASE_URL:-}" ]]; then
  PGURL="$DATABASE_URL"
else
  PGURL="postgres://docarchive:docarchive@postgres:5432/docarchive?sslmode=disable"
fi
if [[ "$MODE" == "direct" ]]; then
  pg_dump --format=custom --file="$D/postgres.dump" "$PGURL" \
    || fail "pg_dump завершился с ошибкой"
else
  docker compose exec -T postgres pg_dump --format=custom --file=/tmp/backup.dump "$PGURL" \
    || fail "pg_dump завершился с ошибкой"
  docker compose cp postgres:/tmp/backup.dump "$D/postgres.dump" \
    || fail "не удалось забрать дамп из контейнера"
fi

echo "=== Шаг 2/4. MinIO (mc mirror) ==="
if [[ -z "${S3_BUCKET:-}" ]]; then S3_BUCKET="docarchive"; fi
if [[ "$MODE" == "direct" ]]; then
  if [[ -z "${S3_ACCESS_KEY:-}" || -z "${S3_SECRET_KEY:-}" ]]; then
    fail "в режиме direct нужны S3_ACCESS_KEY и S3_SECRET_KEY"
  fi
  S3_PROTO="http"
  if [[ "${S3_USE_SSL:-false}" == "true" ]]; then S3_PROTO="https"; fi
  export MC_CONFIG_DIR="$WORKDIR/mc"   # конфиг mc (с ключами) живёт только в WORKDIR и удаляется trap'ом
  mc alias set local "$S3_PROTO://${S3_ENDPOINT:-minio:9000}" "$S3_ACCESS_KEY" "$S3_SECRET_KEY" >/dev/null \
    || fail "mc alias set (проверьте S3_ENDPOINT и ключи)"
  mc mirror --overwrite "local/$S3_BUCKET/" "$D/minio/" \
    || echo "ВНИМАНИЕ: mc mirror завершился с ошибкой — проверьте alias local" >&2
else
  docker compose exec -T minio mc mirror --overwrite "local/$S3_BUCKET/" "/tmp/backup-minio/" \
    || echo "ВНИМАНИЕ: mc mirror завершился с ошибкой — проверьте alias local" >&2
  docker compose cp minio:/tmp/backup-minio/ "$D/minio/" 2>/dev/null || {
    echo "ВНИМАНИЕ: minio/ пуст или недоступен — архив будет без объектных данных" >&2
    rmdir "$D/minio" 2>/dev/null || true
  }
fi

echo "=== Шаг 3/4. Конфиг + manifest ==="
# DATABASE_URL без пароля — всегда; полный .env — только при --full.
{
  echo "# redacted copy, $(date -u +%FT%TZ)"
  grep -v -E '^(POSTGRES_PASSWORD|S3_SECRET_KEY|JWT_|LDAP_BIND_PASSWORD|API_KEY|SENTRY_DSN)=' "$ENV_SRC" \
    | sed -E 's#^(DATABASE_URL=[^:]*://[^:/@]*):[^@]*@#\1:REDACTED@#' || true
} > "$D/env/env.redacted"
if [[ "$FULL" == "1" ]]; then
  cp "$ENV_SRC" "$D/env/dotenv"
  chmod 600 "$D/env/dotenv"
fi
cat > "$D/manifest.json" <<EOF
{"tool": "docarchive-backup", "created_at": "$TS", "pg_format": "custom",
 "minio_buckets": ["$S3_BUCKET"], "includes_env": $([[ "$FULL" == "1" ]] && echo true || echo false),
 "hostname": "$(hostname)"}
EOF

ARCHIVE="$OUT_DIR/docarchive-$TS.tar.zst"
tar --zstd -cf "$ARCHIVE" -C "$WORKDIR" "docarchive-$TS" || fail "упаковка архива"
chmod 600 "$ARCHIVE"
printf '%s\n' "$TS" > "$OUT_DIR/LAST_SUCCESS"

echo "=== Шаг 4/4. Retention ==="
KEEP="${BACKUP_KEEP:-0}"
if [[ "$KEEP" =~ ^[0-9]+$ ]] && (( KEEP > 0 )); then
  OLD_LIST="$(ls -1t "$OUT_DIR"/docarchive-*.tar.zst 2>/dev/null | tail -n +"$((KEEP + 1))" || true)"
  while IFS= read -r old; do
    [[ -n "$old" ]] || continue
    rm -f -- "$old"
    echo "Удалён архив сверх BACKUP_KEEP=$KEEP: $old"
  done <<< "$OLD_LIST"
fi
DAILY=$(find "$OUT_DIR" -maxdepth 1 -name 'docarchive-*.tar.zst' | wc -l)
echo "Архивов в $OUT_DIR: $DAILY (держите 14 ежедневных + 4 --full; BACKUP_KEEP=$KEEP; старые удаляйте вручную ПОСЛЕ проверки restore, если BACKUP_KEEP=0)"
if [[ "$DAILY" -gt 18 ]]; then
  echo "ВНИМАНИЕ: архивов больше 18 — проверьте последний restore и почистите вручную" >&2
fi

SIZE=$(du -h "$ARCHIVE" | cut -f1)
echo "БЭКАП ГОТОВ: $ARCHIVE ($SIZE)"
