# DocArchive — deploy

Профили и команды. Dev-стек не тронут: `task infra:up` использует только `deploy/compose/docker-compose.yml`.

## Профили

| Профиль | Состав | Команда |
| --- | --- | --- |
| dev (ноутбук) | postgres + minio + devmock (контейнеры), app на хосте (`task dev`) | `task infra:up` затем `task dev`; seed: `task seed` |
| app в контейнерах (smoke/demo) | api + workers + scheduler поверх infra | `task stack:up` |
| llm (Ollama, опционально) | + Ollama | `task infra:up:llm` |
| observability | + Prometheus/Grafana (dev: anonymous admin) | `task infra:up:obs` |
| **pilot-CPU** (1 сервер, закрытый контур) | dev-база + `docker-compose.pilot.yml`: proxy 443/TLS, web, real OCR, hardened (без devmock, без открытых портов БД, limits, restart, log-rotation) | `docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.pilot.yml up -d` |
| **pilot-GPU** | pilot-CPU + `vllm.yml` (vLLM Qwen2.5-14B, `--gpus all` через deploy.reservations) | добавить `-f deploy/compose/vllm.yml`; альтернатива CPU — профиль `llm` (Ollama 7B) |
| **prod** (3 ноды K3s) | Helm-чарт `deploy/k3s/helm/docarchive` + KEDA + NetworkPolicies default-deny | `helm install docarchive ./deploy/k3s/helm/docarchive -f values-customer.yaml` (значения клиента НЕ в git) |

## Файлы

- `compose/docker-compose.yml` — dev-база (не менять поведение `task infra:up`).
- `compose/docker-compose.pilot.yml` — pilot-override (закрытый контур).
- `compose/nginx.conf` — reverse proxy: 443/TLS, SPA-fallback, `/api/` → api:8080, `/storage/` presigned → minio, SSE no-buffer, body-split 1m / 200m (uploads), rate-limits 600/min + 20/min login, security headers.
- `compose/vllm.yml` — GPU-профиль (только при наличии NVIDIA Container Toolkit).
- `compose/ocr/` — PaddleOCR (ru/en) + Tesseract `kaz` fallback, контракт `server.py`.
- `compose/prometheus.pilot.yml` + `prometheus-rules.yml` — все цели (api/workers/ocr/vllm/postgres-exporter/minio/node) + алерты (рус.).
- `compose/loki-config.yml`, `compose/promtail-config.yml`, `compose/grafana/` — логи + дашборды (pipeline/api/db-minio/gpu-llm).
- `k3s/helm/docarchive/` — чарт (staging по умолчанию, `values-pilot-cpu.yaml` без GPU): namespace, configmap, secret-example, postgres/minio StatefulSets, api/workers/scheduler, ocr, vllm, redis, ingress (Traefik), networkpolicies, KEDA ScaledObjects, jobs/migrate (pre-upgrade), NOTES.txt.
- `envs/{dev,staging,pilot-cpu,pilot-gpu,prod}.env.example` — не-секретный тюнинг по окружениям.
- `scripts/*.sh` — `install.sh` (префлайт→образы→.env→data→миграции→healthcheck), `upgrade.sh` (бэкап-first), `restore.sh` (PITR), `healthcheck.sh`, `env-check.sh` (без эха значений), `bundle-build.sh`, `registry-load.sh`. Все с русским UX и `--help`, идемпотентны.

## TLS

Пилот: положить `deploy/compose/tls/fullchain.pem` + `privkey.pem` (600, владелец root) до `install.sh`.
Инсталлер проверяет срок > 30 дней. TLS 1.2+, HSTS. В git ключей нет.

## Быстрый старт пилота (офлайн)

```bash
scripts/install.sh --bundle dist/docarchive-offline-v1.2.3.tar.zst
scripts/healthcheck.sh --host https://<host>
```

Подробно: `docs/runbooks/install.md`, `upgrade.md`, `restore.md`, `scale.md`, `rotate-keys.md`, `offline-faq.md`.
