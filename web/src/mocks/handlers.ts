// src/mocks/handlers.ts — MSW handlers from openapi examples for offline dev (plan F0 line 225)
import { http, HttpResponse } from 'msw';

const BASE = '*/api/v1';

const user = {
  id: '11111111-1111-4111-8111-111111111111',
  login: 'operator1',
  full_name: 'Оператор 1',
  role: 'operator',
  scopes: ['batches:read', 'batches:write', 'review:read', 'review:write', 'documents:read', 'cases:read', 'search:read', 'exports:read', 'stats:read'],
  provider: 'local',
  status: 'active',
};

const batch = {
  id: '22222222-2222-4222-8222-222222222222',
  name: 'КТЖ 2021 — короб 1',
  status: 'processing',
  progress: { documents_total: 10, by_status: { uploaded: 2, in_review: 5, indexed: 3 } },
  created_at: new Date().toISOString(),
};

const task = {
  id: '33333333-3333-4333-8333-333333333333',
  document_id: '44444444-4444-4444-8444-444444444444',
  extraction_id: '55555555-5555-4555-8555-555555555555',
  reasons: ['missing_field:outcome', 'low_confidence'],
  status: 'open',
  assignee_id: null,
  overall_confidence: 0.62,
  created_at: new Date().toISOString(),
};

const extraction = {
  id: task.extraction_id,
  document_id: task.document_id,
  schema: { id: 's1', name: 'court_default', version: 3 },
  overall_confidence: 0.62,
  status: 'pending_review',
  fields: {
    case_number: { value: '1245-21', confidence: 0.9, status: 'extracted', source: { page_no: 1, line_ids: ['l1'], quote: 'Дело № 1245-21' } },
    outcome: { value: '', confidence: 0.3, status: 'missing', source: null },
    applicant_bin: { value: '123456789012', confidence: 0.75, status: 'low_confidence', source: { page_no: 1, line_ids: ['l2'], quote: 'БИН 123456789012' } },
  },
};

export const handlers = [
  http.post(`${BASE}/auth/login`, () =>
    HttpResponse.json({ access_token: 'mock-token', token_type: 'Bearer', expires_in: 900, user }),
  ),
  http.post(`${BASE}/auth/refresh`, () =>
    HttpResponse.json({ access_token: 'mock-token-2', token_type: 'Bearer', expires_in: 900, user }),
  ),
  http.post(`${BASE}/auth/logout`, () => new HttpResponse(null, { status: 204 })),
  http.get(`${BASE}/auth/me`, () => HttpResponse.json(user)),

  http.get(`${BASE}/batches`, () => HttpResponse.json({ items: [batch], next_cursor: null })),
  http.post(`${BASE}/batches`, () => HttpResponse.json({ ...batch, status: 'open' }, { status: 201 })),
  http.get(`${BASE}/batches/:id`, () => HttpResponse.json(batch)),
  http.post(`${BASE}/batches/:id/uploads`, async ({ request }) => {
    const body = (await request.json()) as { files: Array<{ client_ref: string }> };
    return HttpResponse.json({
      uploads: body.files.map((f, i) => ({
        client_ref: f.client_ref,
        upload_id: `upl-${i}`,
        method: 'PUT',
        url: 'https://minio.local/put',
      })),
    });
  }),
  http.post(`${BASE}/batches/:id/uploads/complete`, () =>
    HttpResponse.json({ accepted: 1, documents_created: 1, batch }, { status: 202 }),
  ),

  http.get(`${BASE}/documents`, () =>
    HttpResponse.json({
      items: [
        { id: task.document_id, title: 'Договор 1245-21', status: 'in_review', doc_type: 'contract', overall_confidence: 0.62, created_at: new Date().toISOString() },
      ],
      next_cursor: null,
    }),
  ),
  http.get(`${BASE}/documents/:id`, () =>
    HttpResponse.json(
      { id: task.document_id, title: 'Договор 1245-21', status: 'in_review', doc_type: 'contract', overall_confidence: 0.62, created_at: new Date().toISOString(), pipeline: [{ step: 'ocr', status: 'done' }], review_task_id: task.id },
      { headers: { ETag: '"doc-1"' } },
    ),
  ),
  http.get(`${BASE}/documents/:id/pages/:n`, () =>
    HttpResponse.json({
      page_no: 1,
      image_url: 'data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" width="600" height="800"><rect width="600" height="800" fill="white"/></svg>',
      width: 600,
      height: 800,
      lines: [
        { id: 'l1', text: 'Дело № 1245-21', bbox: [40, 60, 300, 24], confidence: 0.9 },
        { id: 'l2', text: 'БИН 123456789012', bbox: [40, 120, 300, 24], confidence: 0.75 },
      ],
    }),
  ),
  http.get(`${BASE}/documents/:id/extraction`, () =>
    HttpResponse.json(extraction, { headers: { ETag: '"extr-1"' } }),
  ),
  http.patch(`${BASE}/extractions/:id/fields`, () => HttpResponse.json(extraction, { headers: { ETag: '"extr-2"' } })),
  http.post(`${BASE}/documents/:id/reprocess`, () =>
    HttpResponse.json({ document_id: task.document_id, status: 'uploaded', job_id: 7 }, { status: 202 }),
  ),

  http.get(`${BASE}/review-tasks`, ({ request }) => {
    const url = new URL(request.url);
    const status = url.searchParams.get('status') ?? 'open';
    const items = status === 'done' ? [] : [{ ...task, status }];
    return HttpResponse.json({ items, next_cursor: null, counts: { open: 12, claimed: 3 } });
  }),
  http.get(`${BASE}/review-tasks/:id`, () => HttpResponse.json(task)),
  http.post(`${BASE}/review-tasks/:id/claim`, () => HttpResponse.json({ ...task, status: 'claimed' })),
  http.post(`${BASE}/review-tasks/:id/approve`, () =>
    HttpResponse.json({ task_id: task.id, status: 'done', extraction_status: 'approved', document_status: 'approved', case_id: 'c1' }),
  ),
  http.post(`${BASE}/review-tasks/:id/release`, () => HttpResponse.json({ ...task, status: 'open' })),

  http.get(`${BASE}/cases`, () =>
    HttpResponse.json({
      items: [
        { id: 'c1', case_number: '1245-21', filed_at: '2021-03-02', applicant: { name: 'АО КТЖ' }, counterparty: { name: 'ТОО Строй' }, outcome: 'recognized', completeness: 0.8 },
      ],
      next_cursor: null,
    }),
  ),
  http.get(`${BASE}/cases/:id`, () =>
    HttpResponse.json(
      { id: 'c1', case_number: '1245-21', filed_at: '2021-03-02', outcome: 'recognized', fields: { outcome: { value: 'recognized', source_document_id: task.document_id, page_no: 1, status: 'corrected' } }, documents: [] },
      { headers: { ETag: '"case-1"' } },
    ),
  ),

  http.get(`${BASE}/search`, () =>
    HttpResponse.json({ items: [{ type: 'case', case_id: 'c1', highlight: 'Договор <em>КТЖ</em> 2021' }], next_cursor: null, total_estimate: 1 }),
  ),
  http.get(`${BASE}/exports`, () => HttpResponse.json({ items: [], next_cursor: null })),
  http.post(`${BASE}/exports`, () => HttpResponse.json({ id: 'e1', status: 'queued' }, { status: 202 })),
  http.get(`${BASE}/stats/summary`, () =>
    HttpResponse.json({ totals: { total: 120, recognized: 80 }, by_period: [{ total: 10 }, { total: 20 }], top_counterparties: [], top_circumstances: [], pipeline: { in_review: 5, failed: 1 } }),
  ),
  http.get(`${BASE}/schemas`, () =>
    HttpResponse.json([{ id: 's1', name: 'court_default', version: 3, is_active: true, created_at: new Date().toISOString() }]),
  ),
  http.get(`${BASE}/users`, () => HttpResponse.json([user])),
  http.get(`${BASE}/audit-log`, () => HttpResponse.json({ items: [], next_cursor: null })),
  http.post(`${BASE}/events/ticket`, () => HttpResponse.json({ ticket: 't', expires_at: new Date().toISOString() }, { status: 201 })),
];
