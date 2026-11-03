#!/usr/bin/env bash
# upgrade.sh — обновление пилота из нового бандла: бэкап → образы → миграции → smoke → (откат при сбое).
# Использование: scripts/upgrade.sh --bundle docarchive-offline-VERSION.tar.zst [--env-file .env] [--help]
set -euo pipefail

BUNDLE=""
ENV_FILE=".env"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_BASE="$SCRIPT_DIR/../deploy/compose"

usage() {
  cat <<'EOF'
Использование: upgrade.sh --bundle БАНДЛ [--env-file .env]

  --bundle ПУТЬ     новый офлайн-бандл (.tar.zst) — обязателен
  --env-file ПУТЬ   файл окружения (по умолчанию .env)
  --help            эта справка

Порядок: бэкап PG+MinIO → загрузка образов → compose up → миграции → healthcheck.
При сбое: скрипт останавливается ДО удаления старых данных; откат — предыдущий бандл + restore.sh.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bundle) BUNDLE="$2"; shift 2 ;;
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

[[ -z "$BUNDLE" ]] && { echo "ОШИБКА: укажите --bundle (см. --help)" >&2; exit 2; }
[[ -f "$BUNDLE" ]] || { echo "ОШИБКА: бандл не найден: $BUNDLE" >&2; exit 1; }
[[ -f "$ENV_FILE" ]] || { echo "ОШИБКА: $ENV_FILE не найден" >&2; exit 1; }

echo "=== Шаг 1/5. Бэкап перед обновлением ==="
bash "$SCRIPT_DIR/backup.sh" --env-file "$ENV_FILE" 2>/dev/null || {
  echo "ВНИМАНИЕ: scripts/backup.sh отсутствует (I3-полный) — делаю pg_dump вручную"
  # shellcheck disable=SC1090
  set -a; source "$ENV_FILE"; set +a
  mkdir -p ./backups
  docker compose -f "$COMPOSE_BASE/docker-compose.yml" exec -T postgres \
    pg_dump -U docarchive docarchive > "./backups/pre-upgrade-$(date -u +%Y%m%dT%H%M%SZ).sql"
}

echo "=== Шаг 2/5. Загрузка образов ==="
WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT
tar --zstd -xf "$BUNDLE" -C "$WORKDIR"
for img in "$WORKDIR"/images/*.tar; do
  [[ -f "$img" ]] || continue
  docker load -i "$img"
done

echo "=== Шаг 3/5. Перезапуск compose ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" up -d --wait

echo "=== Шаг 4/5. Миграции ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" exec -T api docarchive migrate || {
  echo "ОШИБКА миграций. ОТКАТ: предыдущий бандл + scripts/restore.sh (см. docs/runbooks/upgrade.md)" >&2
  exit 1
}

echo "=== Шаг 5/5. Smoke ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host https://localhost || bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080
echo "ОБНОВЛЕНИЕ ЗАВЕРШЕНО."
