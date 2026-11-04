# Infrastructure Implementation Plan — DocArchive AI

> Status: historical draft (written before most of the code existed). Its "current state" sections are stale. Current gaps and progress live in "leftover tasks/2026-11-04_plan.md" at the repo root.
> Source of truth: SAD §2 "Инфраструктура" (profiles, offline bundle, envs),
> PRD non-functionals (on-prem, closed contour, backups RPO/RTO).
> Repo snapshot: `deploy/compose/docker-compose.yml` (dev stack) + `deploy/docker/Dockerfile` (runtime/devmock)
> exist; `deploy/k3s/` is EMPTY; no reverse proxy, no TLS, no offline bundle scripts, no backup jobs.
> Goal: one-command dev, reproducible staging, offline on-prem install (Compose + K3s) with TLS,
> backups, observability, and hardened closed-contour networking.

---

## Table of contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Current state inventory](#2-current-state-inventory)
3. [Target topology](#3-target-topology)
4. [Profiles: dev, staging, pilot, production](#4-profiles-dev-staging-pilot-production)
5. [Container images and registry](#5-container-images-and-registry)
6. [Docker Compose tracks](#6-docker-compose-tracks)
7. [K3s + Helm chart](#7-k3s--helm-chart)
8. [Reverse proxy, TLS, ingress](#8-reverse-proxy-tls-ingress)
9. [PostgreSQL: HA, backups, PITR](#9-postgresql-ha-backups-pitr)
10. [MinIO: layout, replication, lifecycle](#10-minio-layout-replication-lifecycle)
11. [OCR and LLM serving](#11-ocr-and-llm-serving)
12. [Redis (optional), SSE fan-out, rate limits](#12-redis-optional-sse-fan-out-rate-limits)
13. [Configuration and secrets](#13-configuration-and-secrets)
14. [Offline bundle and installer](#14-offline-bundle-and-installer)
15. [Networking and firewall (closed contour)](#15-networking-and-firewall-closed-contour)
16. [Observability: metrics, logs, traces, alerts](#16-observability-metrics-logs-traces-alerts)
17. [Autoscaling with KEDA](#17-autoscaling-with-keda)
18. [Security hardening](#18-security-hardening)
19. [Environments and promotion flow](#19-environments-and-promotion-flow)
20. [Phased delivery and checklists](#20-phased-delivery-and-checklists)
21. [Risks and mitigations](#21-risks-and-mitigations)
22. [Definition of done](#22-definition-of-done)
23. [Appendix: file inventory to create](#23-appendix-file-inventory-to-create)

---

## 1. Goals and non-goals

### 1.1 Goals

- Line 1: Reproduce spec profiles: pilot-CPU (Compose, 1 server), pilot-GPU (Compose + GPU), production (3-node K3s).
- Line 2: Dev stays one command (`task infra:up` + `task dev`) on Windows, macOS, Linux.
- Line 3: Staging mirrors production shape (K3s or Compose+GPU) on a rented RK server with anonymized data.
- Line 4: On-prem install works fully offline: images + weights + chart in one bundle, no `docker pull` at install time.
- Line 5: TLS everywhere ingress; mTLS inside K3s; egress deny by default.
- Line 6: Backups: PG full + WAL (PITR, RPO ≤ 15 min) + MinIO replication; quarterly restore drill documented.
- Line 7: Observability offline: Prometheus + Grafana + Loki + OTel, prebuilt dashboards per spec metrics.
- Line 8: Autoscale OCR workers 0→N via KEDA on `jobs_queued{kind="ocr"}`; LLM bound by GPU with explicit runbook.
- Line 9: Secrets never in images; rotation without downtime (JWT `kid`, S3 creds, DB passwords).
- Line 10: Every profile passes the install test plan (offline install, update, backup/restore) before release.

### 1.2 Non-goals

- Line 11: No public-cloud managed services (RDS, S3, managed K8s) — customer contour is private or KZ cloud VMs.
- Line 12: No multi-region / multi-DC active-active in MVP.
- Line 13: No service mesh (Istio/Linkerd) — K3s + NetworkPolicy + mTLS via Traefik suffices.
- Line 14: No GitOps operator (ArgoCD/Flux) on customer side — installer is imperative scripts + Helm.
- Line 15: No Windows containers — Windows is dev host only; runtime is Linux amd64 (+ arm64 best-effort for dev).
- Line 16: No automatic major-version DB upgrades — documented manual path only.
- Line 17: No SaaS control plane; each customer is an independent installation.

---

## 2. Current state inventory

### 2.1 What exists

- Line 18: `deploy/compose/docker-compose.yml` — services postgres:16-alpine, minio, minio-init, devmock, api/worker-ocr/worker-llm/scheduler (profile `app`), ollama (profile `llm`), redis (profile `cache`), prometheus+grafana (profile `observability`).
- Line 19: `deploy/compose/prometheus.yml` — scrape config (verify targets: api `/metrics`, postgres-exporter? workers?).
- Line 20: `deploy/docker/Dockerfile` — `golang:1.26-alpine` build → distroless `runtime` + `devmock` targets; `ENTRYPOINT docarchive`, default `api`.
- Line 21: `Taskfile.yml` tasks: `infra:up/down/reset/logs`, `stack:up`, `infra:up:llm/obs`, `migrate:*`, `seed`, `docker:build`.
- Line 22: `.env.example` — dev values for DB/S3/OCR/LLM/worker/threshold; no TLS, LDAP, Redis, JWT keys.
- Line 23: `migrations/` goose-embedded; `DATABASE_MIGRATE_ON_START=true` default.
- Line 24: `cmd/devmock` image covers local/test without GPU.

### 2.2 Gaps

- Line 25: `deploy/k3s/` empty — no Helm chart, no namespaces, no PVCs, no NetworkPolicies, no KEDA ScaledObjects.
- Line 26: No reverse proxy (nginx/Traefik) config, no TLS termination, no SPA serving.
- Line 27: No frontend service in compose; `web/` has no Dockerfile.
- Line 28: No OCR engine container (PaddleOCR service) — only devmock; no Tesseract fallback wiring.
- Line 29: No vLLM deployment manifests (GPU scheduling, model volume, shm size, tensor parallel).
- Line 30: No backup jobs (pgBackRest or pg_dump cron, MinIO mirror), no restore scripts.
- Line 31: No offline bundle script (`docker save` + weights + chart + installer).
- Line 32: No image registry mirror for closed contour (local registry or tarball load).
- Line 33: No secrets management beyond `.env` (600 perms noted, not enforced by tooling).
- Line 34: No log aggregation (Loki absent; only Prometheus/Grafana profiles exist).
- Line 35: No alerting rules (queue growth, dead-letter %, confidence drop, disk > 80%).
- Line 36: No resource requests/limits tuned from load tests (spec numbers unverified).
- Line 37: No firewall/egress-deny manifests; containers could reach internet in current compose.
- Line 38: No SBOM/scan step in delivery (Trivy mentioned in test plan, not wired to infra).
- Line 39: No `deploy/` README describing profiles; onboarding relies on Taskfile help only.

---

## 3. Target topology

### 3.1 Logical diagram (production K3s)

- Line 40: Users (customer LAN) → HTTPS 443 → Ingress (Traefik) → `api` (×2) → PostgreSQL 16 + MinIO.
- Line 41: `worker-ocr` (KEDA 0→N, CPU) → OCR engine service (PaddleOCR + Tesseract sidecar or separate Deployments).
- Line 42: `worker-llm` (1→N by GPU count) → vLLM Deployment with `nvidia.com/gpu: 1` + model PVC.
- Line 43: `scheduler` (1 replica, leader lock) → PG + MinIO maintenance.
- Line 44: Observability: Prometheus + Grafana + Loki + OTel collector (DaemonSet or sidecar per node).
- Line 45: Backups: pgBackRest repo PVC or S3-compatible bucket + MinIO bucket replication to backup NAS.
- Line 46: Optional: customer AD/LDAP over LDAPS 636 (egress allow-listed to specific DC IPs only).
- Line 47: All other egress denied (NetworkPolicy default-deny + explicit allows to DNS/K8s API only).

### 3.2 Node sizing (starting point, refine after load test)

- Line 48: App node: 8 vCPU / 16 GiB RAM / 100 GiB SSD — ingress, SPA, api ×2, scheduler, worker-ocr pool, OCR engine.
- Line 49: Data node: 8 vCPU / 32 GiB / 1–2 TiB SSD — postgres, minio, prometheus, grafana, loki.
- Line 50: GPU node: 1× 24 GiB GPU (L4/A10/RTX 4090) / 64 GiB RAM — vLLM + worker-llm.
- Line 51: Taint GPU node (`nvidia.com/gpu=true:NoSchedule`) so only vLLM + llm-workers land there.
- Line 52: Anti-affinity: two `api` replicas on different nodes when ≥ 2 app-capable nodes exist.
- Line 53: Storage classes: `fast-ssd` for PG + MinIO (customer provisions; chart parameterizes class name).

### 3.3 Compose mapping (pilot)

- Line 54: Single host runs: postgres, minio, api, worker-ocr (N=2), worker-llm (N=1), scheduler, proxy, OCR engine, ollama-or-vLLM, prometheus/grafana (optional).
- Line 55: Volumes on host SSD; backup to second disk or NAS mount.
- Line 56: GPU passthrough: `--gpus all` for vLLM/ollama service when present; CPU-only pilot uses Ollama Qwen2.5-7B quantized.

---

## 4. Profiles: dev, staging, pilot, production

### 4.1 dev (laptop, `task infra:up` + `task dev`)

- Line 57: Infra in Docker: postgres, minio, devmock; app on host via `air` hot reload.
- Line 58: No TLS, no auth hardening beyond defaults; seed demo data via `task seed`.
- Line 59: Resource footprint < 4 GiB RAM; works on 8 GiB laptops.
- Line 60: Windows note: Docker Desktop with WSL2 backend; Taskfile uses `powershell` branch for `.env` copy.

### 4.2 staging (rented RK GPU server)

- Line 61: Mirrors pilot-GPU compose (or single-node K3s if testing chart): real vLLM + PaddleOCR, anonymized golden data.
- Line 62: Runs nightly eval + E2E + load (tests plan); Prometheus retention 30 d.
- Line 63: Public SSH restricted to team IPs; HTTPS via Let's Encrypt staging or self-signed + VPN.
- Line 64: Refresh cadence: redeploy on every `main` green build (tag `staging-<sha>`).

### 4.3 pilot (customer site, Compose)

- Line 65: Offline bundle installed by `install.sh`; single server (+ optional GPU); operator training same day.
- Line 66: Data stays on customer disks; team gets only logs + eval reports (no document text leaves).
- Line 67: Support: SSH via customer jump host or on-site; runbook in Russian.

### 4.4 production (customer K3s, 3 nodes)

- Line 68: Helm release `docarchive` in namespace `docarchive`; values per customer (`values-customer.yaml` kept by integrator, never in repo).
- Line 69: Upgrades: new bundle → `helm upgrade` → migrations run as pre-upgrade Job (`migrate` mode).
- Line 70: Rollback: `helm rollback` + documented DB downgrade window (migrations backward-compatible for ≥ 1 release).

---

## 5. Container images and registry

- Line 71: Images: `docarchive:{version}` (runtime), `docarchive-devmock:{version}` (dev/test only, never shipped to customer), `ocr-paddle:{version}`, `llm-vllm:{model-version}` (or pinned upstream + model weights separate).
- Line 72: Base discipline: Go build `golang:1.26-alpine` pinned by digest; runtime distroless `nonroot`; OCR image pinned `paddlepaddle/paddleocr` + ru/kz models baked.
- Line 73: Tagging: `git describe --tags` → `v1.2.3`; `latest` never used in manifests (explicit tags + digests in bundle manifest).
- Line 74: Build: `docker buildx build --platform linux/amd64` (arm64 for dev convenience only).
- Line 75: SBOM per image (`syft`), scan (`trivy image --severity HIGH,CRITICAL --exit-code 1`), attestations stored with bundle.
- Line 76: Closed-contour registry: bundle includes `registry-load.sh` that loads tarballs into customer's local registry (or `ctr -n k8s.io images import` for K3s containerd).
- Line 77: Image pull policy `IfNotPresent` in K3s (no runtime pulls); compose uses local images only in pilot.
- Line 78: Frontend image: `docarchive-web:{version}` (nginx-alpine serving static + proxying `/api` — or Traefik-served; decide: nginx sidecar in pilot compose, Traefik in K3s).

---

## 6. Docker Compose tracks

### 6.1 Files to create/extend

- Line 79: Keep `deploy/compose/docker-compose.yml` as dev base; add `docker-compose.pilot.yml` override (proxy + TLS + real OCR/LLM + resource limits + no devmock + no exposed DB ports).
- Line 80: Add `deploy/compose/nginx.conf` (or Caddyfile) — reverse proxy: 443 TLS, SPA static, `/api/` → api:8080, `/storage/` presigned redirects, rate-limit zones, `client_max_body_size 200m` on upload routes only.
- Line 81: Add `deploy/compose/ocr/` service definition (PaddleOCR HTTP on 8866 + Tesseract fallback container or same image second command).
- Line 82: Add `deploy/compose/vllm.yml` profile (GPU): vLLM with `--model Qwen/Qwen2.5-14B-Instruct --dtype auto --gpu-memory-utilization 0.9`, shm 8 GiB, model cache volume.
- Line 83: Extend `prometheus.yml` with api/worker/postgres-exporter/minio targets + alert rules file include.
- Line 84: Add `loki` + `promtail` services to observability profile (or OTel collector → Loki).

### 6.2 Compose hardening deltas (pilot override)

- Line 85: Remove port bindings for postgres/minio internals (only proxy 80/443 + grafana via VPN).
- Line 86: Set `restart: unless-stopped`, `mem_limit`/`cpus` per service from sizing table.
- Line 87: Mount TLS certs read-only; `.env` mode 600 check in `install.sh`.
- Line 88: Healthchecks for api (`/readyz`), workers (process alive + last-claim timestamp file), OCR (`/health`), vLLM (`/health`).
- Line 89: Logging driver `json-file` with rotation (10 MiB × 5) to avoid disk fill.

---

## 7. K3s + Helm chart

### 7.1 Chart layout (`deploy/k3s/helm/docarchive/`)

- Line 90: `Chart.yaml` (name docarchive, version synced to app), `values.yaml` (defaults = staging), `values-pilot-cpu.yaml` (no GPU), `templates/` per component.
- Line 91: Templates: `namespace.yaml`, `configmap-app.yaml`, `secret-example.yaml` (never real secrets), `postgres-statefulset.yaml` (+ service + PVC), `minio-statefulset.yaml`, `api-deployment.yaml` (+ service + HPA or KEDA), `worker-ocr-deployment.yaml` (+ ScaledObject), `worker-llm-deployment.yaml` (nodeSelector GPU), `scheduler-deployment.yaml` (replicas 1), `ocr-deployment.yaml`, `vllm-statefulset.yaml` (GPU, model PVC), `ingress.yaml` (Traefik), `networkpolicies.yaml`, `prometheus/` (kube-prometheus-stack values snippet or plain manifests), `jobs/migrate.yaml` (pre-upgrade hook).
- Line 92: Helpers `_helpers.tpl` for labels, image refs, storage class, GPU tolerations.
- Line 93: NOTES.txt prints post-install checks (readyz, grafana URL, default admin rotation reminder).

### 7.2 Stateful data

- Line 94: Postgres: StatefulSet 1 replica (MVP; streaming replica optional values flag), PVC 500 Gi–2 Ti `fast-ssd`, `pgBackRest` sidecar or CronJob.
- Line 95: MinIO: single-node StatefulSet (MVP; distributed 4-drive mode values flag for larger customers), PVC matching PG size.
- Line 96: Model weights: PVC `models` 100 Gi on GPU node (local-path provisioner with nodeAffinity) preloaded by bundle job (`model-loader` initContainer from tarball).
- Line 97: Migrations: Helm pre-upgrade Job runs `docarchive migrate` with `hook-weight -5`, `backoffLimit 3`.

### 7.3 KEDA

- Line 98: Install KEDA via Helm dependency (condition `keda.enabled=true`, default true in prod, false in pilot-CPU).
- Line 99: `ScaledObject` worker-ocr: trigger `postgresql` query `SELECT count(*) FROM jobs WHERE kind='ocr' AND status='queued'` (or Prometheus `jobs_queued`), min 0 max 8, cooldown 60 s.
- Line 100: `ScaledObject` api: CPU 70% or RPS-based; min 2 in prod, 1 in pilot.
- Line 101: worker-llm NOT KEDA-scaled beyond GPU count; runbook covers adding GPU node.

---

## 8. Reverse proxy, TLS, ingress

- Line 102: Pilot compose: nginx (or Caddy — decide: Caddy for auto-TLS with customer CA? nginx for explicit control; recommendation: nginx, config in repo).
- Line 103: K3s: Traefik ingress (K3s default) with `Ingress` + `Middleware` (rate-limit 600/min, body size per route, security headers, gzip).
- Line 104: TLS: customer provides cert+key (or internal CA); installer validates chain + expiry > 30 d; TLS 1.2+ only, HSTS on.
- Line 105: SPA fallback: all non-`/api|/storage|/metrics` GETs serve `index.html`.
- Line 106: Presigned storage URLs: same-host `/storage/` path proxied to MinIO with signature passthrough (avoids CORS + exposes single origin).
- Line 107: SSE: proxy buffering OFF for `/api/v1/events` (`X-Accel-Buffering: no`, Traefik `buffering: false`).
- Line 108: Uploads: `client_max_body_size 200m` only on `/api/v1/batches/*/files` + registry-import; 1 m elsewhere.

---

## 9. PostgreSQL: HA, backups, PITR

- Line 109: Image `postgres:16-alpine` pinned digest; `POSTGRES_PASSWORD` from secret, never default in pilot/prod.
- Line 110: Tune: `shared_buffers 25% RAM`, `work_mem 16MB`, `maintenance_work_mem 256MB`, `max_connections 100` (pool sizes API 10 + workers 5×N fit inside).
- Line 111: Extensions: `pg_trgm` (fuzzy match) via migration 00004; `uuid-ossp` not needed (`gen_random_uuid` built-in).
- Line 112: Backups: pgBackRest full daily + WAL archive continuous to backup repo (second disk/NAS); retention 30 d; `archive_timeout 5min` to bound RPO.
- Line 113: Alternative small-customer path: `pg_dump` CronJob daily + WAL still via archive (document both; default pgBackRest in chart).
- Line 114: Restore runbook: `install.sh restore --target-time "..."` steps (stop api/workers → restore → verify `readyz` → start); RTO ≤ 4 h tested quarterly.
- Line 115: Monitoring: `postgres-exporter` sidecar; alerts on replication lag (if replica), connections > 80%, disk > 80%.
- Line 116: App role least-privilege: migrations run as owner; app user gets `REVOKE UPDATE, DELETE ON audit_log` (spec requirement) via `migrations/00005_roles.sql` or installer SQL.

---

## 10. MinIO: layout, replication, lifecycle

- Line 117: Buckets: `docarchive` (data) + `docarchive-backup` (exports staging, optional); prefix layout `raw/{batch}/{upload}/{file}`, `pages/{doc}/{n}.png`, `ocr/{doc}.json`, `exports/{id}.*`, `tmp/*`.
- Line 118: SSE: MinIO server-side encryption with key from secret (`MINIO_KMS_SECRET_KEY` or filesystem key on encrypted LUKS volume — decide per customer; default LUKS + MinIO SSE-S3 with static key in K8s secret).
- Line 119: Replication: bucket replication to backup target (second MinIO on NAS or same-cluster second pool) continuous; verify with `mc diff` in CronJob.
- Line 120: Lifecycle: `tmp/*` expire 7 d; `exports/*` expire per `expires_at` (nightly sweeper in scheduler + MinIO ILM rule 7 d max).
- Line 121: Quota: bucket quota 80% alert (spec), hard reject uploads at 95% with `507`-mapped `payload_too_large`-style UX (backend maps MinIO NoSpace to 413).
- Line 122: Console: disabled in pilot/prod (or VPN-only); API-only access with dedicated app credentials (not root).

---

## 11. OCR and LLM serving

### 11.1 OCR engine

- Line 123: Primary: PaddleOCR multilingual service (ru + en base; kz via Tesseract `kaz` fallback path in backend).
- Line 124: Container: pinned image with models baked (`ru`, `en`, `kaz.traineddata` for tesseract sidecar); `/predict` latency SLO < 2 s/page on 8 vCPU.
- Line 125: Preprocessing: OpenCV deskew/denoise inside engine or `preprocess` step (backend plan) — infra provides `ocrmypdf`-style binary in worker image if needed (spike: check distroless limits → may need `runtime-preprocess` image variant based on `debian-slim`).
- Line 126: Scaling: same KEDA signal as worker-ocr (queue depth) with engine replicas ≥ worker concurrency / 2.
- Line 127: GPU for OCR: not in MVP (CPU PaddleOCR); document GPU-OCR as follow-up if 48 h SLO missed.

### 11.2 LLM serving

- Line 128: Pilot-CPU: Ollama `qwen2.5:7b-instruct` quantized (Q4), `/v1` OpenAI-compatible, CPU threads = vCPU − 2.
- Line 129: Pilot-GPU/prod: vLLM `Qwen2.5-14B-Instruct` (default; 32B values flag), `--enforce-eager` off, `--max-model-len` sized for 8k chunks, structured-output (json) mode on.
- Line 130: Model weights: vendored in offline bundle (`models/qwen2.5-14b.tar.zst`, ~30 GiB) + SHA256 manifest; loader Job verifies hash before mounting.
- Line 131: Slots: `LLM_CONCURRENCY` = vLLM `--max-num-seqs` (e.g. 4); backend worker-llm concurrency matches to avoid queueing inside vLLM.
- Line 132: Fallback: if vLLM OOMs, runbook switches values to 7B + re-runs eval gate (tests plan) before accepting accuracy drop.
- Line 133: Eval harness (`evalrunner`) runs against staging vLLM service DNS (`http://vllm:8000/v1`).

---

## 12. Redis (optional), SSE fan-out, rate limits

- Line 134: Redis 7 single-instance (pilot: compose profile `cache`; K3s: bitnami chart or plain StatefulSet, persistence on).
- Line 135: Used for: (a) distributed rate-limit counters (login 20/min, api 600/min), (b) SSE pub/sub fan-out across api replicas.
- Line 136: Single-node mode works without Redis (in-memory) — chart `redis.enabled=false` default for pilot; `true` when `api.replicas > 1`.
- Line 137: No persistent sessions in Redis (JWT stateless; refresh in PG) — Redis loss is non-fatal (reconnect + resync).

---

## 13. Configuration and secrets

- Line 138: Source order: Helm values / compose env_file → `.env` (dev only) → process env; required vars validated at container start (`DATABASE_URL`, JWT key path, S3 creds).
- Line 139: `.env.example` extended: JWT (`JWT_PRIVATE_KEY_PATH`, `JWT_KID`), LDAP (`LDAP_*`), S3 TTLs, upload caps, Redis URL, CORS, TLS paths, model names.
- Line 140: Secrets in K3s: `Secret` objects (DB password, S3 keys, JWT key PEM, MinIO KMS key, LDAP bind pw, webhook secret seed); `sealed-secrets` or age-encrypted file handed to integrator (no plaintext in git).
- Line 141: Rotation: JWT via `kid` (mount two keys, flip `JWT_KID`); DB/S3 via dual-credential window documented in runbook.
- Line 142: `.env` perms: `install.sh` enforces 600 + warns on world-readable; compose refuses to start otherwise (entrypoint check).
- Line 143: Audit: `env-check.sh` prints which required vars are missing without echoing values.

---

## 14. Offline bundle and installer

### 14.1 Bundle contents (`dist/docarchive-offline-<version>.tar.zst`)

- Line 144: `images/` — `docarchive`, `ocr-paddle`, `vllm` (or ollama), `postgres:16`, `minio`, `nginx/traefik`, `prometheus/grafana/loki`, `redis` tarballs via `docker save`.
- Line 145: `models/` — LLM weights + OCR models + SHA256SUMS.
- Line 146: `k3s/` — Helm chart + values examples; `compose/` — pilot override + nginx.conf.
- Line 147: `install.sh`, `upgrade.sh`, `restore.sh`, `healthcheck.sh` (all idempotent, Russian UX, `--help` in Russian).
- Line 148: `SBOM/` + `trivy-report.txt` + `VERSION` + `manifest.json` (digests).

### 14.2 Installer behavior

- Line 149: Preflight: OS (Ubuntu 22.04+/Astra?), kernel, Docker/K3s, disk (> 600 GiB free), RAM, GPU (nvidia-smi if GPU profile), ports 80/443 free.
- Line 150: Steps: load images → create dirs/volumes (LUKS note) → write `.env`/secrets (prompt, never defaults for passwords) → start data layer → run migrations → load models → start app → `healthcheck.sh` (readyz + login + presign smoke).
- Line 151: Air-gap: `--offline` default; `--registry <addr>` pushes to customer registry instead of `docker load`.
- Line 152: Upgrade: `upgrade.sh <bundle>` → backup first (PG + MinIO snapshot markers) → `helm upgrade` / compose pull-from-tar → migrate Job → smoke + rollback prompt on failure.
- Line 153: Uninstall: `uninstall.sh --keep-data` (default keeps PG/MinIO volumes; `--wipe` requires typed confirm).

### 14.3 Build pipeline for bundle

- Line 154: `task bundle:build VERSION=vX.Y.Z` — builds images, runs trivy/syft, packs models (from cache, not git), writes manifest; `task bundle:verify` — installs into air-gapped Vagrant VM per test plan.
- Line 155: CI (GitHub Actions or local — decide): on tag `v*` builds + publishes bundle artifact + SBOM.

---

## 15. Networking and firewall (closed contour)

- Line 156: Default-deny egress `NetworkPolicy` in namespace; allows: kube-dns:53, K8s API (controller webhooks), LDAPS to listed DC CIDRs (values `ldap.allowedCIDRs`), MinIO/PG intra-namespace, vLLM→(nothing external).
- Line 157: Ingress only 443 (and 80→443 redirect); metrics port never exposed outside cluster (Grafana via VPN/ingress with admin auth).
- Line 158: Compose pilot: `iptables`/UFW profile in installer (deny outbound from app network except DNS/LDAP allowlist) + documented verification (`TC-SEC-10` script: curl external from each container must fail).
- Line 159: DNS: customer DNS or CoreDNS with customer forwarders; no public DNS dependency at runtime.
- Line 160: NTP: customer NTP (record skew risk for JWT `exp` — installer checks clock sync).

---

## 16. Observability: metrics, logs, traces, alerts

### 16.1 Metrics

- Line 161: Prometheus (compose profile exists; K3s via manifests): scrape `api:8080/metrics`, workers, `postgres-exporter:9187`, `minio:9000/minio/v2/metrics/cluster`, `vllm:/metrics`, node-exporter.
- Line 162: Recording rules: `jobs_queued` by kind (KEDA uses same query), `extraction_confidence_avg_1d`, `review_queue_burn_rate`.
- Line 163: Grafana: provisioned dashboards (pipeline, workers, LLM/GPU, API latency, DB, MinIO) in `deploy/compose/grafana/` + chart `files/dashboards/`; anonymous viewer in dev, login in prod.

### 16.2 Logs

- Line 164: Loki + Promtail (new): collect container stdout (JSON logs), 30 d retention; labels `app, mode, kind`.
- Line 165: No document text in logs (backend guarantee) + CI `secret-scan` over Loki sample (tests plan TC-SEC-14).

### 16.3 Traces

- Line 166: OTel collector (optional profile): OTLP from backend when `OTEL_EXPORTER_OTLP_ENDPOINT` set; Tempo or Jaeger behind VPN (choose Tempo + Grafana integration to keep stack small).

### 16.4 Alerts (Alertmanager or Grafana alerts, Russian messages)

- Line 167: `QueueGrowing`: `jobs_queued > 100 for 30m` → page integrator.
- Line 168: `DeadLetterSpike`: `rate(jobs_failed_total[15m]) / rate(jobs_total[15m]) > 0.02`.
- Line 169: `ConfidenceDrop`: `extraction_confidence_avg_1d < threshold - 0.05`.
- Line 170: `DiskPressure`: MinIO/PG volume > 80% warn, > 90% critical (upload reject path).
- Line 171: `BackupStale`: no successful pgBackRest backup in 26 h.
- Line 172: `CertExpiry`: < 30 d.
- Line 173: Alert routing: webhook to customer monitoring + email (values-configured); test alert in installer.

---

## 17. Autoscaling with KEDA

- Line 174: Triggers: postgres query scaler (`host, dbname, user from secret, queryTargetValue: 20`) for `ocr`/`extract` kinds.
- Line 175: `worker-ocr`: 0→8 replicas, poll 15 s, cooldown 60 s; engine Deployment scaled jointly (same ScaledObject with two scale targets? or paired objects — decide: paired, engine max = ceil(workers/2)).
- Line 176: `api`: KEDA CPU or Prometheus RPS scaler, 1→4 (pilot fixed 1–2, no KEDA).
- Line 177: Soak validation: TC-PERF-05 asserts no replica flapping (> 4 scale events/h = fail, tune cooldown).
- Line 178: Cost note: scale-to-zero saves CPU on idle customer boxes; GPU never scales to zero (model load ~minutes).

---

## 18. Security hardening

- Line 179: Images run as nonroot (distroless already); read-only root FS where possible (`readOnlyRootFilesystem: true` + tmp volumes for pdf render scratch).
- Line 180: No `privileged`, no hostPath except model/data PVCs; `seccompRuntimeClassName: runtime/default`.
- Line 181: DB least-privilege roles (installer SQL): `docarchive_app` (no DDL post-migrate, no audit UPDATE/DELETE), `docarchive_migrate` (owner, migrations only), `docarchive_ro` (BI read, future).
- Line 182: MinIO policies: app key scoped to `docarchive/*` only; console root separate, sealed.
- Line 183: TLS private keys 600, owned root; JWT keys mounted from secret, rotated via `kid`.
- Line 184: SBOM + Trivy gate in bundle build (0 HIGH/CRITICAL); base-image Digests renovated monthly (renovate/dependabot config).
- Line 185: CIS-ish K3s flags: `--protect-kernel-defaults`, audit log, anonymous-auth disabled on kubelet (document; customer hardening team owns OS).
- Line 186: Secret scanning in CI (`gitleaks`) over repo + bundle scripts.

---

## 19. Environments and promotion flow

- Line 187: `dev` (compose base) → `staging` (pilot-GPU compose or 1-node K3s) → `pilot` (customer Compose offline) → `prod` (customer K3s).
- Line 188: Promotion artifact is the versioned bundle (`vX.Y.Z`), never `main` tip directly.
- Line 189: Gate checklist per promotion: contract tests green → eval no-regression → E2E green → load SLOs → install-in-VM green → sign `go/no-go` (tests plan § release report).
- Line 190: Config per env lives in `deploy/envs/{dev,staging,pilot-cpu,pilot-gpu,prod}.env.example` (no secrets, only non-secret tuning).
- Line 191: Staging data: anonymized golden + synthetic only; production data never returns upstream.
- Line 192: Clock: all hosts UTC; app displays Asia/Almaty (frontend plan); installer asserts NTP sync < 1 s.

---

## 20. Phased delivery and checklists

### Phase I0 — Compose hardening + proxy + seed (week 1, parallel backend B0)

- Line 193: Dev must stay green while pilot track is added as overrides.

- [ ] Line 194: Add `docker-compose.pilot.yml` (no devmock, no open DB ports, limits, restart policies).
- [ ] Line 195: Add `nginx.conf` (TLS, SPA fallback, body-size split, SSE no-buffer, security headers).
- [ ] Line 196: Add `web` service (Dockerfile from frontend plan) to both compose files.
- [ ] Line 197: Extend `.env.example` (JWT/LDAP/Redis/CORS/TLS/model vars) + `env-check.sh`.
- [ ] Line 198: Extend `prometheus.yml` (all targets) + first alert rules file.
- [ ] Line 199: Write `deploy/README.md` (profiles table + which command for which env).
- [ ] Line 200: Verify `task infra:up` + `task stack:up` + `task seed` from clean clone on Windows + Linux.

### Phase I1 — OCR/LLM services + observability (week 2)

- [ ] Line 201: Vendor OCR image (PaddleOCR + ru/kz models) + compose service + `/health` + backup Tesseract path.
- [ ] Line 202: Add vLLM compose profile (GPU) + Ollama CPU path docs + model cache volume.
- [ ] Line 203: Add Loki + Promtail to observability profile + Grafana datasource provisioning.
- [ ] Line 204: Provision 4 dashboards (pipeline, API, DB/MinIO, GPU/LLM) + import test.
- [ ] Line 205: Add postgres-exporter + minio metrics scrape + node-exporter (prod-parity).
- [ ] Line 206: Load-test sizing run (TC-PERF-01 minus GPU) → record actual req/limits into compose.

### Phase I2 — K3s chart + KEDA (weeks 3–4)

- [ ] Line 207: Scaffold Helm chart (all templates in §7.1) rendering clean with `helm template` for 3 values sets.
- [ ] Line 208: Wire migrate pre-upgrade Job + NOTES.txt + `helm lint` + `kubeconform` in CI.
- [ ] Line 209: Deploy to throwaway K3s (k3d) in CI: install → ready → smoke (readyz + login).
- [ ] Line 210: Add KEDA + two ScaledObjects (worker-ocr, api) + verify scale 0→2 on synthetic queue.
- [ ] Line 211: Add NetworkPolicies default-deny + allows; run TC-SEC-10 isolation script green.
- [ ] Line 212: Add TLS/ingress for staging host (self-signed or LE) + SPA fallback test.

### Phase I3 — Backups + offline bundle + installer (week 5)

- [ ] Line 213: pgBackRest (or dump CronJob) + MinIO replication + restore runbook + quarterly-drill calendar entry.
- [ ] Line 214: `install.sh` (preflight + secrets prompts + healthcheck) tested on clean VM.
- [ ] Line 215: `upgrade.sh` + `restore.sh` + `healthcheck.sh` with Russian UX.
- [ ] Line 216: `task bundle:build/verify` (images + models + SBOM + trivy gate + manifest).
- [ ] Line 217: Air-gap test: Vagrant VM without internet installs from bundle (mirrors test plan install suite).
- [ ] Line 218: Least-privilege DB roles SQL + audit-revoke verification (TC-SEC-11).

### Phase I4 — Hardening + staging prod-parity (week 6)

- [ ] Line 219: Secrets rotation docs (JWT kid, DB, S3) + rehearsal on staging.
- [ ] Line 220: Alert rules + routing + installer test alert.
- [ ] Line 221: Resource requests/limits from load data; HPA/KEDA cooldown tuning (no flapping).
- [ ] Line 222: CIS flags doc + file perms audit (600 keys, nonroot, readOnlyRoot).
- [ ] Line 223: gitleaks + trivy in CI on every PR touching `deploy/` or `Dockerfile`.
- [ ] Line 224: Final `deploy/README.md` + runbooks (`install/upgrade/restore/scale/rotate-keys`) in Russian.

---

## 21. Risks and mitigations

- Line 225: Risk: customer OS is Astra Linux / RedOS, not Ubuntu → Mitigation: installer checks `os-release`, supports docker + k3s binaries statically; test on Astra VM in I3.
- Line 226: Risk: no GPU on site → Mitigation: CPU-Ollama pilot profile + honest throughput numbers (days not hours) in contract.
- Line 227: Risk: model bundle too large for integrator USB (~30 GiB) → Mitigation: zstd split volumes + hash manifest; weights downloadable once over VPN then vendored.
- Line 228: Risk: distroless blocks PDF tools → Mitigation: separate `runtime-preprocess` Debian-slim image variant (spike in backend B3, decided here in I1).
- Line 229: Risk: pgBackRest complexity for small IT teams → Mitigation: default simple `pg_dump` CronJob for pilot-CPU, pgBackRest for prod; both tested.
- Line 230: Risk: Traefik vs customer nginx conflict on 443 → Mitigation: installer detects listener, offers host-network or NodePort fallback.
- Line 231: Risk: clock skew breaks JWT → Mitigation: preflight NTP check fails install until fixed.
- Line 232: Risk: MinIO quorum confusion on single disk → Mitigation: single-node mode explicit; distributed mode only with 4+ drives documented.

---

## 22. Definition of done

- Line 233: `task infra:up` + `task dev` + `task seed` works from clean clone on Windows and Linux.
- Line 234: Pilot bundle installs offline on clean VM (no internet) and passes `healthcheck.sh`.
- Line 235: Upgrade preserves data (PG + MinIO) and migrations apply via Job; rollback documented.
- Line 236: Restore from backup meets RPO ≤ 15 min / RTO ≤ 4 h in drill log.
- Line 237: KEDA scales OCR 0→N on queue depth; cooldown without flapping in soak.
- Line 238: Egress-deny verified (TC-SEC-10): no container reaches public internet.
- Line 239: Dashboards show all spec metrics; alerts fire on induced queue/dead-letter/disk events.
- Line 240: Trivy 0 HIGH/CRITICAL on shipped images; SBOM stored per release.
- Line 241: Runbooks in Russian complete: install, upgrade, restore, scale, rotate-keys, offline-FAQ.

---

## 23. Appendix: file inventory to create

- Line 242: `deploy/compose/docker-compose.pilot.yml`, `deploy/compose/nginx.conf`, `deploy/compose/vllm.yml` (or profile), `deploy/compose/ocr/Dockerfile`, `deploy/compose/prometheus-rules.yml`, `deploy/compose/loki-config.yml`, `deploy/compose/grafana/dashboards/*.json`, `deploy/compose/grafana/provisioning/*`.
- Line 243: `deploy/k3s/helm/docarchive/{Chart.yaml,values*.yaml,templates/*.yaml,files/dashboards/*.json}` (~25 files).
- Line 244: `deploy/envs/{dev,staging,pilot-cpu,pilot-gpu,prod}.env.example`.
- Line 245: `scripts/install.sh, scripts/upgrade.sh, scripts/restore.sh, scripts/healthcheck.sh, scripts/env-check.sh, scripts/bundle-build.sh, scripts/registry-load.sh`.
- Line 246: `web/Dockerfile` (owned by frontend track, referenced here).
- Line 247: `migrations/00005_roles.sql` (least-privilege grants) — owned jointly with backend.
- Line 248: `deploy/README.md` + `docs/runbooks/{install,upgrade,restore,scale,rotate-keys}.md` (Russian).
- Line 249: Estimated new infra files: ~45; no backend Go changes except `/metrics` + OTel env (backend plan §15).
- Line 250: CI additions: `helm template/lint`, `kubeconform`, `trivy`, `gitleaks`, bundle air-gap test (tests plan).

---

## 24. Nginx reference configuration (pilot compose)

- Line 251: Upstream blocks: `api:8080` (keepalive 32), `web:80` for SPA, `minio:9000` for `/storage/` presigned redirects.
- Line 252: `client_max_body_size 1m` default; location regex for `/api/v1/batches/.*/files` and `registry-import` raises to `200m` + `client_body_timeout 300s`.
- Line 253: SSE location `/api/v1/events`: `proxy_buffering off`, `proxy_read_timeout 1h`, `X-Accel-Buffering: no`.
- Line 254: Security headers on all responses: `X-Content-Type-Options nosniff`, `X-Frame-Options DENY`, `Referrer-Policy no-referrer`.
- Line 255: TLS block: `ssl_protocols TLSv1.2 TLSv1.3`, `ssl_ciphers ECDHE-...`, `ssl_prefer_server_ciphers on`, cert paths from mounted secret.
- Line 256: Rate-limit zones: `limit_req_zone $binary_remote_addr zone=login:10m rate=20r/m` applied to `/api/v1/auth/login`; general api zone `600r/m` with `burst=100 nodelay`.
- Line 257: Access log format includes `request_id` header value for correlation with backend logs.
- Line 258: Health endpoint for load balancer: `/healthz` proxied to api with 2 s timeout.

---

## 25. Helm values reference (prod defaults)

- Line 259: `global.env: prod`, `global.storageClass: fast-ssd`, `global.registry: ""` (empty = local images already loaded).
- Line 260: `api: {replicas: 2, image: docarchive:vX.Y.Z, resources: {requests: {cpu: 500m, memory: 512Mi}, limits: {cpu: 2, memory: 2Gi}}, pdb: {minAvailable: 1}}`.
- Line 261: `workerOcr: {replicas: 0, maxReplicas: 8, resources: {requests: {cpu: 1, memory: 1Gi}, limits: {cpu: 4, memory: 4Gi}}}` with KEDA enabled.
- Line 262: `workerLlm: {replicas: 1, resources: {requests: {nvidia.com/gpu: 1, memory: 4Gi}}, nodeSelector: {accelerator: nvidia}}`.
- Line 263: `scheduler: {replicas: 1}` with leader election; `ocr: {replicas: 2}` engine pool; `vllm: {model: Qwen2.5-14B-Instruct, gpuMemoryUtilization: 0.9, maxNumSeqs: 4}`.
- Line 264: `postgres: {storage: 500Gi, sharedBuffers: 4GB, backup: {enabled: true, schedule: "0 2 * * *", retention: 30}}`.
- Line 265: `minio: {storage: 1Ti, console: {enabled: false}, replication: {enabled: true, target: s3://backup-nas/docarchive}}`.
- Line 266: `ingress: {host: docai.customer.local, tlsSecret: docarchive-tls, annotations: {traefik rate-limit middleware refs}}`.
- Line 267: `ldap: {enabled: false, addr: "", baseDN: "", allowedCIDRs: []}` — integrator fills per customer.
- Line 268: `redis: {enabled: false}` in pilot, `true` when `api.replicas > 1` (helper validates and warns).

---

## 26. Backup and restore runbooks (detail)

- Line 269: pgBackRest stanza init on first install: `pgbackrest stanza-create --stanza=docarchive`; verify with `pgbackrest check`.
- Line 270: Daily full at 02:00 local + WAL streaming; `archive_command` tested during install (`SELECT pg_switch_wal()` + confirm archive file appears in repo).
- Line 271: Retention: 30 full sets; `repo-retention-full=30`; WAL retained for PITR window of 7 days minimum.
- Line 272: Restore drill quarterly: pick `target-time = now - 1h`, stop api/workers (`helm scale --replicas=0`), run restore Job, `readyz` green, start workloads, verify 10 random docs.
- Line 273: MinIO replication check: `mc diff local/docarchive remote-backup/docarchive` in CronJob; alert on `DIFF>0` older than 1 h.
- Line 274: Export artifacts (`exports/`) excluded from 30-day PG PITR dependency — re-generable; still replicated for convenience.
- Line 275: RPO evidence: WAL archive lag metric `pgbackrest_wal_lag_seconds < 900` (15 min) dashboard panel.
- Line 276: RTO evidence: drill log timestamps (stop → ready) must total < 4 h; published in release report.
- Line 277: Offsite: quarterly encrypted copy of latest full + weights manifest to customer vault (integrator owns transport).
- Line 278: Test restore never touches prod PVCs — restores to `restore-test` namespace with sanitized secrets.

---

## 27. Disk, memory, and GPU capacity planning

- Line 279: Raw scans: 3 000 docs × 7 pages × 300 KB/page ≈ 6.3 GiB originals; rendered PNG 300 DPI ≈ 1 MiB/page ≈ 21 GiB; OCR JSON ≈ 2 GiB; total MinIO pilot ≈ 30 GiB + 2× headroom = 100 GiB minimum allocation.
- Line 280: PG: cases+documents+pages rows ≈ 25k rows + FTS indexes ≈ 5 GiB; jobs/audit growth ≈ 1 GiB/month at pilot pace; allocate 100 GiB with 80% alert.
- Line 281: Model weights: 14B ≈ 28 GiB + Ollama 7B ≈ 4.5 GiB; bundle USB must fit 40 GiB after zstd (~30 GiB) + images (~5 GiB).
- Line 282: RAM: api 2×2 GiB + workers OCR 8×4 GiB peak + vLLM 40 GiB (24 GiB VRAM + 16 host) + PG 32 GiB + MinIO 4 GiB ≈ 110 GiB cluster; pilot single-box 64 GiB workable with OCR max 2.
- Line 283: GPU VRAM math: 14B fp16 ≈ 28 GiB > 24 GiB L4 → requires AWQ/GPTQ quantization (document exact `--quantization awq` flag + eval delta); 4090 24 GiB same constraint.
- Line 284: Throughput math: OCR 2–4 pp/s per 8 vCPU → 21k pages ≈ 1.5–3 h; LLM 14B ≈ 1 doc/3–6 s → 3 000 docs ≈ 2.5–5 h GPU; total well under 48 h SLO with headroom for retries.
- Line 285: Scaling triggers calibrated from math above: KEDA target 20 queued jobs keeps p95 wait < 5 min at pilot arrival rates.
- Line 286: Spare capacity rule: keep 30% CPU/RAM free on data node for backup windows (pgBackRest compression spikes).
- Line 287: Monitoring proves plan: 30-day staging graphs of `step_duration_seconds` feed final numbers into customer SOW.
- Line 288: Cost note for SOW: pilot-CPU box (no GPU) processes 3 000 docs in ~24–48 h via Ollama-7B; GPU box in ~4–8 h.

---

## 28. Operational runbooks index (Russian, in `docs/runbooks/`)

- Line 289: `install.md`: preflight matrix (OS/RAM/disk/GPU/ports), secrets interview script, step log with expected outputs, rollback on failure.
- Line 290: `upgrade.md`: backup-first checklist, `upgrade.sh` flags, migration Job log inspection, smoke list (login, batch progress, search, export), rollback via `helm rollback` + DB downgrade note.
- Line 291: `restore.md`: PITR target-time picker, stop order (workers→api→scheduler), restore Job, MinIO resync check, ready verification, start order reversed.
- Line 292: `scale.md`: when to add OCR replicas vs GPU node, KEDA value edits, vLLM `--max-num-seqs` vs worker concurrency pairing table.
- Line 293: `rotate-keys.md`: JWT kid rotation (mount new key, flip `JWT_KID`, observe 15 min, remove old), DB/S3 dual-credential window, LDAP bind pw, webhook secret rotation without dropping deliveries.
- Line 294: `offline-faq.md`: clock skew, disk full, GPU OOM, image pull attempted (air-gap misconfig), cert expiry — symptom → diagnosis → fix, each with one command.
- Line 295: Every runbook ends with `healthcheck.sh` invocation + expected output block for copy-paste comparison.
- Line 296: Runbooks versioned with bundle (`VERSION` header) so integrator never mixes N-1 docs with N bundle.

---

*End of infra plan. Depends on: backend image + `/metrics` + `/readyz`. Feeds into: integration plan (engine wiring) and tests plan (install/load suites).*
