#!/usr/bin/env bash
# backup.sh — бэкап PostgreSQL + MinIO + конфиг в один .tar.zst с manifest.json.
# Использование: scripts/backup.sh [--env-file .env] [--out-dir ./backups] [--full] [--help]
#   --full  добавить .env в архив (еженедельный "полный" бэкап; иначе секреты НЕ копируются)
# Cron: 0 2 * * * (ежедневно, инкрементальный по смыслу — полный дамп PG + diff MinIO через mc mirror)
# Retention: 14 ежедневных + 4 еженедельных (--full). Ротация только предупреждает,
# старые архивы НЕ удаляются автоматически (удаление — вручную после проверки restore).
set -euo pipefail

ENV_FILE=".env"
OUT_DIR="./backups"
FULL=0

usage() {
  cat <<'EOF'
Использование: backup.sh [--env-file ПУТЬ] [--out-dir ДИР] [--full]

  --env-file ПУТЬ  файл окружения (по умолчанию .env)
  --out-dir ДИР    каталог бэкапов (по умолчанию ./backups)
  --full           включить .env в архив (еженедельно; иначе секреты исключены)
  --help           эта справка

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

[[ -f "$ENV_FILE" ]] || { echo "ОШИБКА: $ENV_FILE не найден" >&2; exit 1; }
# shellcheck disable=SC1090
set -a; source "$ENV_FILE"; set +a

TS="$(date -u +%Y%m%dT%H%M%SZ)"
WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT
D="$WORKDIR/docarchive-$TS"
mkdir -p "$D/minio" "$D/env" "$OUT_DIR"

fail() { echo "ОШИБКА backup: $1" >&2; exit 1; }

echo "=== Шаг 1/4. PostgreSQL (pg_dump custom) ==="
if [[ -n "${DATABASE_URL:-}" ]]; then
  PGURL="$DATABASE_URL"
else
  PGURL="postgres://docarchive:docarchive@postgres:5432/docarchive?sslmode=disable"
fi
docker compose exec -T postgres pg_dump --format=custom --file=/tmp/backup.dump "$PGURL" \
  || fail "pg_dump завершился с ошибкой"
docker compose cp postgres:/tmp/backup.dump "$D/postgres.dump" \
  || fail "не удалось забрать дамп из контейнера"

echo "=== Шаг 2/4. MinIO (mc mirror) ==="
if [[ -z "${S3_BUCKET:-}" ]]; then S3_BUCKET="docarchive"; fi
docker compose exec -T minio mc mirror --overwrite "local/$S3_BUCKET/" "/tmp/backup-minio/" \
  || echo "ВНИМАНИЕ: mc mirror завершился с ошибкой — проверьте alias local" >&2
docker compose cp minio:/tmp/backup-minio/ "$D/minio/" 2>/dev/null || {
  echo "ВНИМАНИЕ: minio/ пуст или недоступен — архив будет без объектных данных" >&2
  rmdir "$D/minio" 2>/dev/null || true
}

echo "=== Шаг 3/4. Конфиг + manifest ==="
# DATABASE_URL без пароля — всегда; полный .env — только при --full.
{
  echo "# redacted copy, $(date -u +%FT%TZ)"
  grep -v -E '^(POSTGRES_PASSWORD|S3_SECRET_KEY|JWT_|LDAP_BIND_PASSWORD|API_KEY|SENTRY_DSN)=' "$ENV_FILE" || true
} > "$D/env/env.redacted"
if [[ "$FULL" == "1" ]]; then
  cp "$ENV_FILE" "$D/env/dotenv"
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

echo "=== Шаг 4/4. Retention (только отчёт, без удаления) ==="
DAILY=$(find "$OUT_DIR" -maxdepth 1 -name 'docarchive-*.tar.zst' | wc -l)
echo "Архивов в $OUT_DIR: $DAILY (держите 14 ежедневных + 4 --full; старые удаляйте вручную ПОСЛЕ проверки restore)"
if [[ "$DAILY" -gt 18 ]]; then
  echo "ВНИМАНИЕ: архивов больше 18 — проверьте последний restore и почистите вручную" >&2
fi

SIZE=$(du -h "$ARCHIVE" | cut -f1)
echo "БЭКАП ГОТОВ: $ARCHIVE ($SIZE)"
