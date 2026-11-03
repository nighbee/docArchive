// TC-PERF-03 search load: 50 RPS full-text + filters, p95 < 300ms.
// Run: k6 run -e BASE_URL=http://localhost:8080 -e TOKEN=$JWT test/load/k6/search.js
import http from 'k6/http';
import { check } from 'k6';

export const options = {
  scenarios: {
    search_rps: {
      executor: 'constant-arrival-rate',
      rate: 50,
      timeUnit: '1s',
      duration: '3m',
      preAllocatedVUs: 20,
      maxVUs: 60,
    },
  },
  thresholds: {
    'http_req_duration{op:read}': ['p(95)<300'],
    http_req_failed: ['rate<0.01'],
  },
};

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const TOKEN = __ENV.TOKEN || '';

const QUERIES = ['жалоба', 'договор', 'КТЖ', 'форс-мажор', '1245/21'];

export default function () {
  const q = QUERIES[Math.floor(Math.random() * QUERIES.length)];
  const r = http.get(`${BASE}/api/v1/documents?limit=20&q=${encodeURIComponent(q)}`, {
    headers: { Authorization: `Bearer ${TOKEN}` },
    tags: { op: 'read' },
  });
  check(r, { 'search 200': (x) => x.status === 200 });
}
