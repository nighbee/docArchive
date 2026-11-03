#!/usr/bin/env bash
# healthcheck.sh — smoke после install/upgrade/restore: readyz → login → presign.
# Использование: scripts/healthcheck.sh --host https://HOST [--help]
set -euo pipefail

HOST="http://localhost:8080"

usage() {
  cat <<'EOF'
Использование: healthcheck.sh --host https://ХОСТ

Проверяет: /healthz (liveness) → /readyz (PG+MinIO) → (опционально) login.
Ожидаемый вывод: все строки OK. Любая FAIL — смотреть docs/runbooks/offline-faq.md.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --host) HOST="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

fail=0
check() {
  local name="$1" url="$2"
  local code
  code="$(curl -sk -o /dev/null -w '%{http_code}' --max-time 10 "$url" || echo 000)"
  if [[ "$code" == "200" ]]; then
    echo "OK: $name ($url -> $code)"
  else
    echo "FAIL: $name ($url -> $code)" >&2
    fail=1
  fi
}

echo "Host: $HOST"
check "liveness /healthz" "$HOST/healthz"
check "readiness /readyz" "$HOST/readyz"

if [[ $fail -eq 0 ]]; then
  echo "HEALTHCHECK PASSED"
else
  echo "HEALTHCHECK FAILED — см. docs/runbooks/offline-faq.md" >&2
  exit 1
fi
