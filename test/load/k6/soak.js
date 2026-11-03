// TC-PERF-05 soak: 1 doc/min sustained ingest, watch error-rate creep.
// Run: k6 run -e BASE_URL=http://localhost:8080 -e TOKEN=$JWT test/load/k6/soak.js
// Soak window is 30m by default; extend with -e SOAK=2h for overnight runs.
import http from 'k6/http';
import { check, sleep } from 'k6';

export const options = {
  scenarios: {
    soak_ingest: {
      executor: 'constant-arrival-rate',
      rate: 1,
      timeUnit: '1m',
      duration: __ENV.SOAK || '30m',
      preAllocatedVUs: 2,
      maxVUs: 5,
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    'http_req_duration{op:write}': ['p(95)<500'],
  },
};

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.TOKEN || '';

export default function () {
  const r = http.post(
    `${BASE}/api/v1/batches`,
    JSON.stringify({ title: 'soak-batch' }),
    { headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' }, tags: { op: 'write' } },
  );
  check(r, { 'batch created': (x) => x.status === 201 || x.status === 200 });
  sleep(1);
}
