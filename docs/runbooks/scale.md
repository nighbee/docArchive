# Масштабирование

## OCR (CPU)

- Сигнал: `jobs_queued{kind="ocr"}` (KEDA target 20 — p95 ожидания < 5 мин).
- `worker-ocr`: 0→8 (prod), 1→2 (пилот-CPU, без KEDA).
- Engine-пул: `replicas(ocr) ≥ ceil(workers/2)`.
- Флаппинг: > 4 scale-событий/час = провал soak (TC-PERF-05), увеличить cooldown до 120 с.

## LLM (GPU)

- НЕ масштабируется KEDA. Масштаб = добавить GPU-ноду или меньшая/квантованная модель.
- Пара: `WORKER_CONCURRENCY` = vLLM `--max-num-seqs` (по умолчанию 4), иначе очередь внутри vLLM.
- OOM vLLM → values на 7B + повтор eval-гейта (tests plan) перед приёмкой потери точности.

## API

- KEDA CPU 70% (1→4) или RPS. При `replicas > 1` обязателен Redis (`redis.enabled=true`, SSE fan-out).

## PG/MinIO

- Вертикально; read-реплика PG — при росте поиска. Диск > 80% warn, > 90% critical (загрузки отклоняются 413).

Финал: `scripts/healthcheck.sh` — все `OK`.
