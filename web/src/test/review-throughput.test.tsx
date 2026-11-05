// WP-W: keyboard flow, next-task prefetch and registry discrepancy display on the review work screen.
import { describe, it, expect } from 'vitest';
import { waitFor, within, fireEvent, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import WorkScreen from '../pages/review/WorkScreen';
import { server } from './server';
import { API, IDS, renderWithProviders, trackRequests } from './utils';

const NEXT_ID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
const NEXT_DOC = 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb';
const NEXT_EXTR = 'cccccccc-cccc-4ccc-8ccc-cccccccccccc';

function renderWork() {
  return renderWithProviders(<WorkScreen />, {
    route: `/review/${IDS.task}`,
    path: '/review/:taskId',
    extra: [{ path: '/review', element: <div>queue-page</div> }],
  });
}

function withNextTask() {
  server.use(
    http.get(`${API}/review-tasks`, () =>
      HttpResponse.json({ items: [{ id: NEXT_ID, status: 'open', overall_confidence: 0.4, reasons: [] }], next_cursor: null }),
    ),
    http.get(`${API}/review-tasks/${NEXT_ID}`, () =>
      HttpResponse.json({ id: NEXT_ID, document_id: NEXT_DOC, extraction_id: NEXT_EXTR, status: 'open', overall_confidence: 0.4, reasons: [], created_at: '2026-01-01T00:00:00Z' }),
    ),
  );
}

function focusedName() {
  return (document.activeElement as HTMLElement | null)?.getAttribute('aria-label');
}

describe('review shortcuts', () => {
  it('shows the shortcut hint bar', async () => {
    renderWork();
    await screen.findByText('case_number');
    const bar = screen.getByRole('note', { name: 'Горячие клавиши' });
    expect(bar).toHaveTextContent('Ctrl+Enter');
    expect(bar).toHaveTextContent('пропустить');
  });

  it('N / P cycle through uncertain fields (low confidence or empty)', async () => {
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: 'n' });
    expect(focusedName()).toBe('outcome');
    // typing context: plain N is ignored, Alt+N works
    fireEvent.keyDown(document.activeElement!, { key: 'n' });
    expect(focusedName()).toBe('outcome');
    fireEvent.keyDown(document.activeElement!, { key: 'n', altKey: true });
    expect(focusedName()).toBe('applicant_bin');
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
    fireEvent.keyDown(window, { key: 'n' });
    // wraps past the end; case_number (0.9, extracted) is certain so it is skipped
    expect(focusedName()).toBe('outcome');
    fireEvent.keyDown(window, { key: 'p' });
    expect(focusedName()).toBe('applicant_bin');
  });

  it('works on the Cyrillic layout via the physical key code', async () => {
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: 'т', code: 'KeyN' });
    expect(focusedName()).toBe('outcome');
  });

  it('typing letters in an input does not trigger shortcuts', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    const input = await screen.findByLabelText('case_number');
    await user.click(input);
    await user.keyboard('snpg');
    expect(input).toHaveValue('1245-21snpg');
    expect(tracker.calls('POST', `/review-tasks/${IDS.task}/release`)).toHaveLength(0);
  });

  it('G jumps to the page of the focused field quote', async () => {
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: ']' });
    await waitFor(() => expect(tracker.calls('GET', `/documents/${IDS.doc}/pages/2`)).toHaveLength(1));
    fireEvent.mouseEnter(screen.getByText('case_number').closest('.field-row')!); // active field, source page 1
    fireEvent.keyDown(window, { key: ']' });
    fireEvent.keyDown(window, { key: ']' });
    await waitFor(() => expect(screen.getByRole('tab', { name: '3', current: true })).toBeInTheDocument());
    fireEvent.keyDown(window, { key: 'g' });
    await waitFor(() => expect(screen.getByRole('tab', { name: '1', current: true })).toBeInTheDocument());
  });

  it('S releases the task and moves to the next one', async () => {
    withNextTask();
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: 's' });
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(`/review/${NEXT_ID}`));
    expect(tracker.calls('POST', `/review-tasks/${IDS.task}/release`)).toHaveLength(1);
  });

  it('S returns to the queue when nothing else is open', async () => {
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: 's' });
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/review$/));
  });

  it('Ctrl+Enter approves and auto-advances to the next task', async () => {
    withNextTask();
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    await user.click(within(screen.getByText('outcome').closest('.field-row') as HTMLElement).getByRole('checkbox'));
    fireEvent.keyDown(window, { key: 'Enter', ctrlKey: true });
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(`/review/${NEXT_ID}`));
    expect(tracker.calls('POST', `/review-tasks/${IDS.task}/approve`)).toHaveLength(1);
  });
});

describe('next task prefetch', () => {
  it('prefetches the next task, its extraction and first page while working', async () => {
    withNextTask();
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    await waitFor(() => expect(tracker.calls('GET', `/documents/${NEXT_DOC}/pages/1`)).toHaveLength(1));
    expect(tracker.calls('GET', `/review-tasks/${NEXT_ID}`)).toHaveLength(1);
    expect(tracker.calls('GET', `/documents/${NEXT_DOC}/extraction`)).toHaveLength(1);
  });

  it('puts prefetched data in the cache so advancing needs no skeleton', async () => {
    withNextTask();
    const { client } = renderWork();
    await screen.findByText('case_number');
    await waitFor(() => expect(client.getQueryData(['page', NEXT_DOC, 1])).toBeDefined());
    expect(client.getQueryData(['extraction', NEXT_EXTR])).toBeDefined();
    expect(client.getQueryData(['review-task', NEXT_ID])).toBeDefined();
  });

  it('issues no prefetch when the queue has no other task', async () => {
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    await waitFor(() => expect(tracker.calls('GET', '/review-tasks').length).toBeGreaterThan(0));
    expect(tracker.calls('GET', `/documents/${NEXT_DOC}/pages/1`)).toHaveLength(0);
  });
});

describe('registry discrepancy', () => {
  function withCase(registryFields: Record<string, unknown>) {
    server.use(
      http.get(`${API}/documents/:id`, () =>
        HttpResponse.json({ id: IDS.doc, title: 'Договор', status: 'in_review', case_id: 'c1', created_at: '2026-01-01T00:00:00Z' }),
      ),
      http.get(`${API}/cases/:id`, () =>
        HttpResponse.json({
          id: 'c1', case_number: '1245-21', filed_at: '2021-03-02',
          fields: Object.fromEntries(Object.entries(registryFields).map(([k, v]) => [k, { value: v, source_document_id: 'x', page_no: 1, status: 'confirmed' }])),
        }),
      ),
    );
  }

  it('shows extracted and registry values side by side when they differ', async () => {
    withCase({ case_number: '1245-22', applicant_bin: '123456789012' });
    renderWork();
    await screen.findByText('case_number');
    expect(await screen.findByTestId('registry-case_number')).toHaveTextContent('1245-22');
    expect(screen.getByTestId('extracted-case_number')).toHaveTextContent('1245-21');
    // equal value: no discrepancy block
    expect(screen.queryByTestId('registry-applicant_bin')).not.toBeInTheDocument();
  });

  it('"use registry value" copies it into the editor', async () => {
    withCase({ case_number: '1245-22' });
    const user = userEvent.setup();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Взять из реестра' }));
    expect(screen.getByLabelText('case_number')).toHaveValue('1245-22');
    await waitFor(() => expect(screen.queryByTestId('registry-case_number')).not.toBeInTheDocument());
  });

  it('degrades gracefully when the case endpoint fails', async () => {
    withCase({});
    server.use(http.get(`${API}/cases/:id`, () => new HttpResponse(null, { status: 500 })));
    renderWork();
    await screen.findByText('case_number');
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByRole('group', { name: 'Расхождение с реестром' })).not.toBeInTheDocument();
    expect(screen.getByLabelText('case_number')).toBeInTheDocument();
  });

  it('shows no discrepancy UI when the document has no case', async () => {
    renderWork();
    await screen.findByText('case_number');
    expect(screen.queryByRole('group', { name: 'Расхождение с реестром' })).not.toBeInTheDocument();
  });
});
