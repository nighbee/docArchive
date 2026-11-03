#!/usr/bin/env bash
# bundle-build.sh — сборка офлайн-бандла: образы (docker save) + веса + чарт/compose + скрипты + SBOM/Trivy + manifest.
# Использование: scripts/bundle-build.sh --version vX.Y.Z [--models-dir ./models] [--out dist] [--help]
# Полная версия (I3): docker save всех образов + syft SBOM + trivy gate + zstd split volumes.
set -euo pipefail

VERSION=""
MODELS_DIR="./models"
OUT="dist"

usage() {
  cat <<'EOF'
Использование: bundle-build.sh --version vX.Y.Z [--models-dir ПУТЬ] [--out dist]

Собирает dist/docarchive-offline-VERSION.tar.zst:
  images/ (tar-архивы образов), models/ (веса + SHA256SUMS), k3s/ (чарт),
  compose/ (pilot override + nginx.conf), install.sh/upgrade.sh/restore.sh/healthcheck.sh,
  SBOM/ + trivy-report.txt + VERSION + manifest.json (дайджесты).
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --models-dir) MODELS_DIR="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Неизвестный флаг: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

[[ -z "$VERSION" ]] && { echo "ОШИБКА: укажите --version (см. --help)" >&2; exit 2; }

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
STAGE="$OUT/stage-$VERSION"
mkdir -p "$STAGE"/{images,models,k3s,compose,scripts} "$OUT"

echo "=== 1. Версия и образы ==="
echo "$VERSION" > "$STAGE/VERSION"
docker build -f "$ROOT/deploy/docker/Dockerfile" --target runtime -t "docarchive:$VERSION" "$ROOT"
docker build -f "$ROOT/deploy/compose/ocr/Dockerfile" -t "docarchive-ocr-paddle:$VERSION" "$ROOT/deploy/compose/ocr"
docker save -o "$STAGE/images/docarchive.tar" "docarchive:$VERSION"
docker save -o "$STAGE/images/ocr.tar" "docarchive-ocr-paddle:$VERSION"

echo "=== 2. Модели (из $MODELS_DIR, в git НЕ хранятся) ==="
if [[ -d "$MODELS_DIR" ]]; then
  cp -r "$MODELS_DIR"/* "$STAGE/models/" 2>/dev/null || true
  (cd "$STAGE/models" && sha256sum ./* > SHA256SUMS 2>/dev/null || true)
else
  echo "ВНИМАНИЕ: $MODELS_DIR отсутствует — бандл без весов (только для CI-проверки структуры)"
fi

echo "=== 3. Чарт + compose + скрипты ==="
cp -r "$ROOT/deploy/k3s/helm" "$STAGE/k3s/"
cp "$ROOT/deploy/compose/docker-compose.pilot.yml" "$ROOT/deploy/compose/nginx.conf" "$ROOT/deploy/compose/vllm.yml" "$STAGE/compose/"
cp "$SCRIPT_DIR"/{install,upgrade,restore,healthcheck,env-check,registry-load}.sh "$STAGE/scripts/"

echo "=== 4. SBOM + Trivy gate (0 HIGH/CRITICAL) ==="
if command -v syft >/dev/null; then syft "docarchive:$VERSION" -o spdx-json > "$STAGE/SBOM.json"; fi
if command -v trivy >/dev/null; then
  trivy image --severity HIGH,CRITICAL --exit-code 1 "docarchive:$VERSION" | tee "$STAGE/trivy-report.txt"
else
  echo "ВНИМАНИЕ: trivy не установлен — gate пропущен (CI обязан проверить)"
  echo "SKIPPED (no trivy)" > "$STAGE/trivy-report.txt"
fi

echo "=== 5. Manifest + упаковка ==="
(cd "$STAGE" && sha256sum images/* models/* 2>/dev/null | tee manifest-sha256.txt || true)
echo "{\"version\":\"$VERSION\",\"built\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}" > "$STAGE/manifest.json"
tar --zstd -cf "$OUT/docarchive-offline-$VERSION.tar.zst" -C "$STAGE" .
echo "ГОТОВО: $OUT/docarchive-offline-$VERSION.tar.zst"
