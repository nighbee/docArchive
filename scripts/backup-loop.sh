#!/usr/bin/env bash
# backup-loop.sh — запускает backup.sh по интервалу внутри контейнера backup (compose pilot).
# Env:
#   BACKUP_INTERVAL_HOURS  интервал между бэкапами, часов (по умолчанию 24)
#   BACKUP_FULL_WEEKDAY    день недели для --full, 1=пн … 7=вс; 0 = без --full (по умолчанию 7)
#   OUT_DIR                каталог архивов (по умолчанию /backups)
#   BACKUP_KEEP            передаётся в backup.sh (retention)
#   BACKUP_ONCE=1          выполнить один бэкап и выйти (для проверки)
# Первый бэкап — сразу при старте. Ошибка одного запуска логируется (non-zero в логах),
# цикл продолжается; статус последнего успеха — файл $OUT_DIR/LAST_SUCCESS.
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BACKUP="${BACKUP_SCRIPT:-$HERE/backup.sh}"
INTERVAL_H="${BACKUP_INTERVAL_HOURS:-24}"
FULL_DAY="${BACKUP_FULL_WEEKDAY:-7}"
OUT_DIR="${OUT_DIR:-/backups}"

[[ "$INTERVAL_H" =~ ^[0-9]+$ ]] && (( INTERVAL_H >= 1 )) \
  || { echo "ОШИБКА: BACKUP_INTERVAL_HOURS должно быть целым >= 1 (сейчас: $INTERVAL_H)" >&2; exit 2; }
[[ "$FULL_DAY" =~ ^[0-7]$ ]] \
  || { echo "ОШИБКА: BACKUP_FULL_WEEKDAY должно быть 0..7 (сейчас: $FULL_DAY)" >&2; exit 2; }

# Остановка по SIGTERM/SIGINT (docker stop) без ожидания окончания sleep.
trap 'echo "backup-loop: остановка"; exit 0' TERM INT

while true; do
  args=(--out-dir "$OUT_DIR")
  if [[ "$FULL_DAY" != "0" && "$(date -u +%u)" == "$FULL_DAY" ]]; then
    args+=(--full)
  fi
  echo "[$(date -u +%FT%TZ)] backup start: ${args[*]}"
  BACKUP_MODE=direct bash "$BACKUP" "${args[@]}"
  rc=$?
  if [[ "$rc" -eq 0 ]]; then
    echo "[$(date -u +%FT%TZ)] backup ok"
  else
    echo "[$(date -u +%FT%TZ)] ОШИБКА: backup.sh rc=$rc (см. лог выше)" >&2
  fi

  if [[ "${BACKUP_ONCE:-0}" == "1" ]]; then
    exit "$rc"
  fi
  sleep "$((INTERVAL_H * 3600))" &
  wait $!
done
