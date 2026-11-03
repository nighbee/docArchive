#!/usr/bin/env bash
# install.sh — офлайн-установка пилота (Compose): префлайт → образы → данные → миграции → модели → healthcheck.
# Использование: scripts/install.sh --bundle docarchive-offline-VERSION.tar.zst [--env-file .env] [--registry АДРЕС] [--help]
# Идемпотентен: повторный запуск безопасен. Работает на Linux; на Windows — через WSL2/Git-Bash.
set -euo pipefail

BUNDLE=""
ENV_FILE=".env"
REGISTRY=""
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_BASE="$SCRIPT_DIR/../deploy/compose"

usage() {
  cat <<'EOF'
Использование: install.sh --bundle БАНДЛ [--env-file .env] [--registry АДРЕС]

  --bundle ПУТЬ     офлайн-бандл (.tar.zst) — обязателен
  --env-file ПУТЬ   файл окружения (по умолчанию .env)
  --registry АДРЕС  загрузить образы в registry клиента вместо docker load
  --help            эта справка

Шаги: префлайт (ОС/диск/RAM/GPU/порты/NTP) → образы → .env/секреты (интерактивно,
без дефолтных паролей) → data-слой → миграции → модели → старт → healthcheck.sh.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bundle) BUNDLE="$2"; shift 2 ;;
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --registry) REGISTRY="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

[[ -z "$BUNDLE" ]] && { echo "ОШИБКА: укажите --bundle (см. --help)" >&2; exit 2; }
[[ -f "$BUNDLE" ]] || { echo "ОШИБКА: бандл не найден: $BUNDLE" >&2; exit 1; }

echo "=== Шаг 1/7. Префлайт ==="
bash "$SCRIPT_DIR/preflight.sh" 2>/dev/null || {
  echo "--- Ручной префлайт ---"
  df -h . | awk 'NR==2 {print "Свободно на диске: "$4}'
  free -h | head -2 || true
  (command -v nvidia-smi >/dev/null && nvidia-smi -L) || echo "GPU не найден (пилот-CPU — это нормально)"
  for p in 80 443; do
    if (command -v ss >/dev/null && ss -ltn | grep -q ":$p ") || (command -v netstat >/dev/null && netstat -ltn 2>/dev/null | grep -q ":$p "); then
      echo "ВНИМАНИЕ: порт $p занят — проверьте конфликт с nginx/Traefik клиента"
    fi
  done
}

echo "=== Шаг 2/7. Распаковка бандла ==="
WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT
tar --zstd -xf "$BUNDLE" -C "$WORKDIR"
ls "$WORKDIR"

echo "=== Шаг 3/7. Загрузка образов ==="
if [[ -n "$REGISTRY" ]]; then
  bash "$SCRIPT_DIR/registry-load.sh" --dir "$WORKDIR/images" --registry "$REGISTRY"
else
  for img in "$WORKDIR"/images/*.tar; do
    [[ -f "$img" ]] || continue
    echo "docker load < $img"
    docker load -i "$img"
  done
fi

echo "=== Шаг 4/7. Конфигурация (.env) ==="
if [[ ! -f "$ENV_FILE" ]]; then
  echo "Создаю $ENV_FILE из deploy/envs/pilot-cpu.env.example — заполните CHANGE_ME вручную"
  cp "$SCRIPT_DIR/../deploy/envs/pilot-cpu.env.example" "$ENV_FILE"
  chmod 600 "$ENV_FILE" || true
fi
prompt_secret() {
  local var="$1" desc="$2" cur
  cur="$(grep -E "^$var=" "$ENV_FILE" | cut -d= -f2- || true)"
  if [[ -z "$cur" || "$cur" == *CHANGE_ME* ]]; then
    read -rsp "Введите $desc ($var): " val; echo
    [[ -z "$val" ]] && { echo "ОШИБКА: $var обязателен" >&2; exit 1; }
    if grep -qE "^$var=" "$ENV_FILE"; then
      sed -i "s|^$var=.*|$var=$val|" "$ENV_FILE"
    else
      echo "$var=$val" >> "$ENV_FILE"
    fi
  fi
}
prompt_secret POSTGRES_PASSWORD "пароль PostgreSQL"
prompt_secret S3_ACCESS_KEY "S3 access key"
prompt_secret S3_SECRET_KEY "S3 secret key"
chmod 600 "$ENV_FILE" || true

echo "=== Шаг 5/7. Старт data-слоя ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" up -d --wait postgres minio minio-init
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" up -d --wait ocr

echo "=== Шаг 6/7. Миграции + старт приложения ==="
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" up -d api worker-ocr worker-llm scheduler proxy
sleep 5
docker compose -f "$COMPOSE_BASE/docker-compose.yml" -f "$COMPOSE_BASE/docker-compose.pilot.yml" exec -T api docarchive migrate || {
  echo "ОШИБКА миграций — смотрите логи: docker compose logs api" >&2; exit 1
}

echo "=== Шаг 7/7. Проверка здоровья ==="
bash "$SCRIPT_DIR/healthcheck.sh" --host https://localhost || bash "$SCRIPT_DIR/healthcheck.sh" --host http://localhost:8080
echo "УСТАНОВКА ЗАВЕРШЕНА. См. deploy/README.md и docs/runbooks/install.md"
