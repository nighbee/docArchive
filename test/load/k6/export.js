// TC-PERF-04 export: XLSX export of 3000 rows stays under write budget.
// Run: k6 run -e BASE_URL=http://localhost:8080 -e TOKEN=$JWT test/load/k6/export.js
import http from 'k6/http';
import { check, sleep } from 'k6';

export const options = {
  vus: 5,
  duration: '5m',
  thresholds: {
    'http_req_duration{op:write}': ['p(95)<500'],
    http_req_failed: ['rate<0.01'],
  },
};

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.TOKEN || '';

export default function () {
  const payload = JSON.stringify({ format: 'xlsx', limit: 3000 });
  const r = http.post(`${BASE}/api/v1/exports`, payload, {
    headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' },
    tags: { op: 'write' },
  });
  check(r, { 'export accepted': (x) => x.status === 202 || x.status === 200 });
  sleep(5);
}
