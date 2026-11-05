# Eval gate and benchmark

## Eval gate (`eval/cmd/evalrunner`)

Scores a predictions file against the golden labels and gates against a baseline report.

    go run ./eval/cmd/evalrunner --golden eval/golden/v1 --predictions preds.json \
      --baseline reports/eval-baseline.json --max-drop 2 --min-precision 0.95 \
      --samples-out reports/eval-samples.json --out reports/eval-latest.json
    # or: task eval:gate PREDICTIONS=preds.json

Flags (new): `--predictions`, `--samples-out`, `--max-drop <pts>`, `--min-precision <0..1>`.
Existing flags are unchanged. `--llm-url`/`--model` are recorded only; the tool does not call the LLM.

Exit codes: 0 ok, 1 gate failed (or unreadable input), 2 golden not provisioned, 3 legacy `--fail-on-regression`.
The gate is active when `--baseline` is given together with `--max-drop`, or when `--min-precision` is set.

Gated metrics (worsening beyond `--max-drop` percentage points fails): overall `accuracy`,
`auto_approved_precision`, per-field accuracy (a field missing from the current report also fails),
and rising `review_rate` / `hallucination_rate`. `--min-precision` is an absolute floor on auto-approved precision.
A readable diff is printed to stderr; violations are also stored in the report.

Inputs
- Golden: `<dir>/<doc>/labels.json` or `<dir>/<doc>.json`: `{"fields": {"name": {"value": ..., "quote": ...}}}` or a flat `{"name": value}`.
- Predictions: `{"<doc>": {"ocr_text": "...", "fields": {"name": {"value", "confidence", "quote", "needs_review", "auto_approved"?, "grounded"?}}}}`.
  Hallucination = predicted value whose quote is not found in `ocr_text` (or `grounded:false`); fields where this cannot be determined are excluded.
  Auto-approved = not `needs_review` unless `auto_approved` is set explicitly.

Report JSON: `accuracy`, `review_rate`, `auto_approved_precision`, `hallucination_rate`, `counts{...}`, `fields[{name,accuracy,total,matched,confidence_avg}]`, `violations[]`.
Samples dump (for `cmd/calibrate`): `[{"field","confidence","correct"}]`.

Fixtures with a passing baseline and a degraded set live in `eval/cmd/evalrunner/testdata`.

## Benchmark (`cmd/bench`)

    BENCH_LOGIN=... BENCH_PASSWORD=... go run ./cmd/bench --api http://localhost:8080 --synth 50 --json reports/bench.json
    # or: task bench API=... N=50

Auth via env: `BENCH_API_KEY`, `BENCH_TOKEN`, or `BENCH_LOGIN`+`BENCH_PASSWORD`. Input: `--docs DIR` or `--synth N [--synth-pages P]`
(built-in minimal PDFs; `cmd/synthdoc` is `package main` emitting `.txt`, so it is not reused). Uploads via `POST /batches/{id}/files`
(20 files per request), polls `GET /documents?batch_id=`. Other flags: `--poll`, `--timeout`, `--detail`, `--name`, `--json` (`-` = stdout).
Stage latency comes from first-seen status times (resolution = poll interval); `--detail` uses `pipeline[].finished_at` from `GET /documents/{id}` when the API returns it.
Output: text to stdout, JSON per `Report` in `cmd/bench/stats.go` (p50/p95/max per stage, end_to_end, docs_per_hour, pages_per_second, errors).
Exit 1 when any error is counted. The `--dsn` jobs-table mode is not implemented.
