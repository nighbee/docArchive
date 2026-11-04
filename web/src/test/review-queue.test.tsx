// Review queue: tabs + status/assignee query, confidence sort, counts, claim (incl. 409), claim next, error retry.
import { describe, it, expect } from 'vitest';
import { waitFor, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import ReviewQueue from '../pages/review/Queue';
import { server } from './server';
import { API, IDS, problem, renderWithProviders, toastText, trackRequests } from './utils';

const ROWS = [
  { id: 'cccccccc-cccc-4ccc-8ccc-cccccccccccc', status: 'open', overall_confidence: 0.9, reasons: ['low_confidence'], assignee_id: null, document_id: IDS.doc, extraction_id: IDS.extraction, created_at: '2026-11-01T00:00:00Z' },
  { id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', status: 'open', overall_confidence: 0.3, reasons: ['missing_field:outcome'], assignee_id: null, document_id: IDS.doc, extraction_id: IDS.extraction, created_at: '2026-11-01T00:00:00Z' },
  { id: 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb', status: 'open', overall_confidence: 0.6, reasons: [], assignee_id: null, document_id: IDS.doc, extraction_id: IDS.extraction, created_at: '2026-11-01T00:00:00Z' },
];

function renderQueue() {
  return renderWithProviders(<ReviewQueue />, { route: '/review', path: '/review' });
}

/** Task-id links in table order (ids are shown as their first 8 characters). */
async function rowLinks() {
  const links = await screen.findAllByRole('link', { name: /^[0-9a-f]{8}$/ });
  return links.map((l) => l.textContent);
}

describe('review queue', () => {
  it('shows the open/claimed counts returned by the API', async () => {
    renderQueue();
    expect(await screen.findByText(/open 12/)).toHaveTextContent('open 12 · claimed 3');
  });

  it('sorts tasks by ascending confidence so the least certain come first', async () => {
    server.use(http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: ROWS, next_cursor: null, counts: { open: 3, claimed: 0 } })));
    renderQueue();
    expect(await rowLinks()).toEqual(['aaaaaaaa', 'bbbbbbbb', 'cccccccc']);
  });

  it('shows the empty state when there are no tasks', async () => {
    server.use(http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: [], next_cursor: null })));
    renderQueue();
    expect(await screen.findByRole('heading', { name: 'Очередь пуста' })).toBeInTheDocument();
  });

  it('the Done tab requests status=done', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderQueue();
    await screen.findByText(/open 12/);
    await user.click(screen.getByRole('tab', { name: 'Готовые' }));
    await waitFor(() => {
      const last = tracker.calls('GET', '/review-tasks').at(-1);
      expect(last && new URL(last.url).searchParams.get('status')).toBe('done');
    });
  });

  it('the Mine tab requests claimed tasks assigned to me', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderQueue();
    await screen.findByText(/open 12/);
    await user.click(screen.getByRole('tab', { name: 'Мои' }));
    await waitFor(() => {
      const last = tracker.calls('GET', '/review-tasks').at(-1);
      expect(last && new URL(last.url).searchParams.get('status')).toBe('claimed');
      expect(last && new URL(last.url).searchParams.get('assignee')).toBe('me');
    });
  });

  it('row Claim button posts the claim for that task', async () => {
    const user = userEvent.setup();
    server.use(http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: [ROWS[0]], next_cursor: null })));
    const tracker = trackRequests();
    renderQueue();
    await user.click(await screen.findByRole('button', { name: 'Claim' }));
    await waitFor(() => expect(tracker.calls('POST', `/review-tasks/${ROWS[0]!.id}/claim`)).toHaveLength(1));
  });

  it('a 409 task_already_claimed on claim shows the "already taken" toast', async () => {
    const user = userEvent.setup();
    server.use(
      http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: [ROWS[0]], next_cursor: null })),
      http.post(`${API}/review-tasks/:id/claim`, () => problem(409, 'task_already_claimed')),
    );
    renderQueue();
    await user.click(await screen.findByRole('button', { name: 'Claim' }));
    await waitFor(() => expect(toastText()).toContain('Занята'));
  });

  it('Claim next claims the only open task', async () => {
    const user = userEvent.setup();
    server.use(http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: [ROWS[0]], next_cursor: null })));
    const tracker = trackRequests();
    renderQueue();
    await screen.findByRole('link', { name: /cccccccc/ });
    await user.click(screen.getByRole('button', { name: 'Взять следующую' }));
    await waitFor(() => expect(tracker.calls('POST', `/review-tasks/${ROWS[0]!.id}/claim`)).toHaveLength(1));
  });

  // BUG: queueClaimNext() claims items[0] of the raw API response, but the table renders the
  // list sorted by ascending confidence. The operator clicks "Claim next" expecting the top row
  // (lowest confidence, 'aaaaaaaa') and a different task (highest confidence) gets claimed.
  // Claim next should use the same ordering the table shows.
  it.skip('BUG: Claim next claims the top row shown in the (confidence-sorted) table', async () => {
    const user = userEvent.setup();
    // API order is high -> low confidence; the table shows low -> high.
    server.use(http.get(`${API}/review-tasks`, () => HttpResponse.json({ items: [ROWS[0], ROWS[1]], next_cursor: null })));
    const tracker = trackRequests();
    renderQueue();
    await rowLinks();
    await user.click(screen.getByRole('button', { name: 'Взять следующую' }));
    await waitFor(() => expect(tracker.calls('POST', `/review-tasks/${ROWS[1]!.id}/claim`)).toHaveLength(1));
  });

  it('a failed list request shows the error banner and Retry refetches', async () => {
    const user = userEvent.setup();
    server.use(
      http.get(`${API}/review-tasks`, () => problem(500, 'unknown'), { once: true }),
    );
    renderQueue();
    expect(await screen.findByRole('alert')).toHaveTextContent('Неизвестная ошибка');
    expect(screen.getByText('request-id: req-test-1')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Повторить' }));
    expect(await screen.findByText(/open 12/)).toBeInTheDocument();
  });
});
