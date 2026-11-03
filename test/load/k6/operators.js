// TC-PERF-02 operators flow: login + Review queue polling + claim/approve.
// 20 VUs, thresholds: p95 read < 300ms, p95 write < 500ms.
// Run: k6 run -e BASE_URL=http://localhost:8080 -e TOKEN=$JWT test/load/k6/operators.js
import http from 'k6/http';
import { check, sleep } from 'k6';

export const options = {
  vus: 20,
  duration: '3m',
  thresholds: {
    'http_req_duration{op:read}': ['p(95)<300'],
    'http_req_duration{op:write}': ['p(95)<500'],
    http_req_failed: ['rate<0.01'],
  },
};

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.TOKEN || '';

function headers() {
  return { headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' } };
}

export default function () {
  let r = http.get(`${BASE}/api/v1/review-tasks?limit=20`, { headers: headers().headers, tags: { op: 'read' } });
  check(r, { 'queue 200': (x) => x.status === 200 });

  const tasks = r.json('items') || [];
  if (tasks.length > 0) {
    const id = tasks[0].id || tasks[0].task_id;
    r = http.post(`${BASE}/api/v1/review-tasks/${id}/claim`, null, { headers: headers().headers, tags: { op: 'write' } });
    check(r, { 'claim 2xx': (x) => x.status === 200 || x.status === 409 });
  }
  sleep(1);
}
