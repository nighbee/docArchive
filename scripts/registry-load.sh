#!/usr/bin/env bash
# registry-load.sh — загрузка образов бандла в registry клиента или containerd K3s (air-gap).
# Использование: scripts/registry-load.sh --dir ./images [--registry АДРЕС] [--k3s] [--help]
set -euo pipefail

DIR="./images"
REGISTRY=""
K3S=false

usage() {
  cat <<'EOF'
Использование: registry-load.sh --dir ПУТЬ [--registry АДРЕС] [--k3s]

  --dir ПУТЬ      каталог с *.tar бандла (по умолчанию ./images)
  --registry АДР  запушить в registry клиента (иначе docker load локально)
  --k3s           импорт в containerd K3s (ctr -n k8s.io images import)
  --help          эта справка
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dir) DIR="$2"; shift 2 ;;
    --registry) REGISTRY="$2"; shift 2 ;;
    --k3s) K3S=true; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

[[ -d "$DIR" ]] || { echo "ОШИБКА: каталог не найден: $DIR" >&2; exit 1; }

for img in "$DIR"/*.tar; do
  [[ -f "$img" ]] || continue
  echo "--- $img"
  if [[ "$K3S" == true ]]; then
    sudo ctr -n k8s.io images import "$img"
  elif [[ -n "$REGISTRY" ]]; then
    base="$(basename "$img" .tar)"
    docker load -i "$img"
    # Тег для registry клиента определяется по manifest.json бандла (упрощённо: тот же тег).
    echo "PUSH: $REGISTRY/$base (docker tag + push выполните по manifest — см. runbook install)"
  else
    docker load -i "$img"
  fi
done
echo "ЗАГРУЗКА ОБРАЗОВ ЗАВЕРШЕНА."
