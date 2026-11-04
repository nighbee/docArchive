#!/usr/bin/env bash
# env-check.sh — проверка обязательных переменных БЕЗ вывода значений.
# Использование: scripts/env-check.sh [--env-file .env] [--profile pilot-cpu] [--help]
# Код возврата: 0 — всё на месте, 1 — есть отсутствующие.
set -euo pipefail

ENV_FILE=".env"
PROFILE="pilot-cpu"

usage() {
  cat <<'EOF'
Использование: env-check.sh [--env-file ПУТЬ] [--profile ПРОФИЛЬ]

Проверяет наличие обязательных переменных окружения, НЕ выводя их значения.
Профили: dev, staging, pilot-cpu, pilot-gpu, prod (см. deploy/envs/).
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --env-file) ENV_FILE="$2"; shift 2 ;;
    --profile) PROFILE="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

if [[ ! -f "$ENV_FILE" ]]; then
  echo "ОШИБКА: файл $ENV_FILE не найден. Скопируйте deploy/envs/$PROFILE.env.example" >&2
  exit 1
fi

# shellcheck disable=SC1090
set -a; source "$ENV_FILE"; set +a

BASE_VARS=(DATABASE_URL S3_ENDPOINT S3_BUCKET OCR_BASE_URL LLM_BASE_URL APP_ENV)
SECRET_VARS=(POSTGRES_PASSWORD S3_ACCESS_KEY S3_SECRET_KEY JWT_PRIVATE_KEY_PATH)
TLS_VARS=(TLS_CERT_PATH TLS_KEY_PATH)

missing=()
check() {
  local v="$1"
  if [[ -z "${!v:-}" ]]; then missing+=("$v"); fi
}

for v in "${BASE_VARS[@]}"; do check "$v"; done
if [[ "$PROFILE" != "dev" ]]; then
  for v in "${SECRET_VARS[@]}" "${TLS_VARS[@]}"; do check "$v"; done
fi

if [[ ${#missing[@]} -gt 0 ]]; then
  echo "ОШИБКА: отсутствуют переменные: ${missing[*]}" >&2
  echo "(значения не показываем специально; заполните $ENV_FILE)" >&2
  exit 1
fi

if [[ "$PROFILE" != "dev" && -f "$ENV_FILE" ]]; then
  # shellcheck disable=SC2012
  perms=$(stat -c %a "$ENV_FILE" 2>/dev/null || stat -f %Lp "$ENV_FILE" 2>/dev/null || echo "?")
  if [[ "$perms" != "600" ]]; then
    echo "ПРЕДУПРЕЖДЕНИЕ: права $ENV_FILE = $perms, ожидается 600. Исправьте: chmod 600 $ENV_FILE" >&2
  fi
fi

# NFR "Безопасность": данные лежат на шифрованном томе (LUKS2, см.
# docs/runbooks/install.md). Предупреждаем, но не прерываем: в dev и на
# готовых хостах контура том может быть зашифрован иначе.
if [[ "$PROFILE" != "dev" ]]; then
  DATA_DIR="/var/lib/docarchive"
  if [[ -d "$DATA_DIR" ]]; then
    crypt_dev=$(df "$DATA_DIR" 2>/dev/null | tail -1 | awk '{print $1}')
    if [[ -n "$crypt_dev" && "$crypt_dev" != /dev/mapper/* ]]; then
      echo "ПРЕДУПРЕЖДЕНИЕ: $DATA_DIR НЕ на dm-crypt ($crypt_dev) — данные на диске не зашифрованы (см. docs/runbooks/install.md § Шифрование)" >&2
    fi
  else
    echo "ПРЕДУПРЕЖДЕНИЕ: каталог $DATA_DIR отсутствует — создайте его на LUKS2-томе до install.sh (см. docs/runbooks/install.md § Шифрование)" >&2
  fi
fi

echo "OK: все обязательные переменные профиля '$PROFILE' на месте."
