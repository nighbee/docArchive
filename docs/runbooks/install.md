# Установка (пилот, Compose, офлайн)

Версия бандла: см. `VERSION` в бандле (шапка каждого релиза обновляет этот файл).

## Префлайт

- ОС: Ubuntu 22.04+ (Astra/RedOS — проверить `os-release`, docker + k3s статически).
- Диск: > 600 ГБ свободно (пилот 100 ГБ MinIO + 100 ГБ PG минимум, см. план S27).
- RAM: 64 ГБ (пилот-CPU, OCR max 2) / 110 ГБ кластер (prod).
- GPU (только pilot-GPU/prod): `nvidia-smi` видит карту 24 ГБ.
- Порты 80/443 свободны (иначе — конфликт с nginx/Traefik клиента, NodePort fallback).
- NTP: расхождение < 1 с (иначе JWT `exp` сломается).

## Шифрование данных на диске (NFR "Безопасность")

PostgreSQL и MinIO не шифруют данные сами (TDE/SSE-KMS требуют внешних
KMS и выходят за рамки пилота). Правило контура: **шифруется том, а не
приложение** — LUKS2 на уровне хоста покрывает и PG-data, и MinIO-data,
и бэкапы `./backups/` одним ключом.

1. Перед `install.sh`: зашифрованный раздел под `/var/lib/docarchive`
   (Docker data-root + compose volumes + backups):
   ```bash
   cryptsetup luksFormat --type luks2 /dev/<disk>   # ключ — в сейф контура
   cryptsetup open /dev/<disk> docarchive-crypt
   mkfs.ext4 /dev/mapper/docarchive-crypt
   mount /dev/mapper/docarchive-crypt /var/lib/docarchive
   ```
2. `scripts/env-check.sh` проверяет: `/var/lib/docarchive` смонтирован с
   `dm-crypt` (`lsblk -o NAME,TYPE,MOUNTPOINT`) — установка прерывается с
   подсказкой, если тома открытые.
3. Ротация ключа LUKS — по регламенту контура (`cryptsetup luksChangeKey`);
   бэкапы `backup.sh` лежат на том же шифрованном томе, `--full` копии
   вывозятся только шифрованными носителями.

MinIO SSE-S3 / внешний KMS (Vault) — опция prod (I3), не пилота: добавляется
без переписывания данных через `mc encrypt set sse-s3`.

## Шаги

1. `scripts/install.sh --bundle dist/docarchive-offline-vX.Y.Z.tar.zst`
2. Ответить на вопросы секретов (пароли НЕ имеют дефолтов, `.env` → 600).
3. Дождаться `healthcheck.sh`: все строки `OK`.
4. Войти в UI, проверить presigned-загрузку одного батча.

## Откат при сбое

Лог `install.sh` показывает упавший шаг. Data-тома не удаляются. Повторный запуск безопасен (идемпотентность).
Полное удаление: `docker compose down` (данные живы) — с флагом `--keep-data` по умолчанию.
Финал каждого шага: `scripts/healthcheck.sh --host https://<host>` (ожидаемый вывод — все `OK`).
