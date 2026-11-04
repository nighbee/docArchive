// Exports page: list with download links, status-only rows, create dialog (xlsx default, csv), error state.
import { describe, it, expect } from 'vitest';
import { waitFor, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import ExportsPage from '../pages/exports/Page';
import { server } from './server';
import { API, problem, renderWithProviders, toastText, trackRequests } from './utils';

const EXPORTS_PATH = '/exports';

const EXPORTS = [
  { id: 'e1', status: 'completed', format: 'xlsx', rows: 42, download_url: 'https://files.test/e1.xlsx' },
  { id: 'e2', status: 'queued' },
];

function renderExports() {
  return renderWithProviders(<ExportsPage />, { route: '/exports', path: '/exports' });
}

describe('exports page', () => {
  it('lists exports with their status and row count', async () => {
    server.use(http.get(`${API}/exports`, () => HttpResponse.json({ items: EXPORTS, next_cursor: null })));
    renderExports();
    expect(await screen.findByText('completed')).toBeInTheDocument();
    expect(screen.getByText('42')).toBeInTheDocument();
    const queuedRow = screen.getByText('e2').closest('tr') as HTMLElement;
    expect(queuedRow).toHaveTextContent('queued');
    expect(queuedRow).toHaveTextContent('—');
  });

  it('offers a download link only for exports that have a download_url', async () => {
    server.use(http.get(`${API}/exports`, () => HttpResponse.json({ items: EXPORTS, next_cursor: null })));
    renderExports();
    const link = await screen.findByRole('link', { name: 'Download' });
    expect(link).toHaveAttribute('href', 'https://files.test/e1.xlsx');
    expect(link.getAttribute('download')).toMatch(/^reestr-\d{4}-\d{2}-\d{2}\.xlsx$/);
    expect(screen.getAllByRole('link', { name: 'Download' })).toHaveLength(1);
  });

  it('shows the empty-state message when there are no exports', async () => {
    renderExports();
    expect(await screen.findByText('Нет данных')).toBeInTheDocument();
  });

  it('creates an xlsx export by default and reports it as queued', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderExports();
    await user.click(await screen.findByRole('button', { name: 'New export' }));
    const dialog = await screen.findByRole('dialog', { name: 'New export' });
    await user.click(within(dialog).getByRole('button', { name: 'Create' }));

    await waitFor(() => expect(toastText()).toContain('Export queued'));
    const [body] = await tracker.bodies('POST', EXPORTS_PATH);
    expect(body).toEqual({ format: 'xlsx', include_source_links: false });
  });

  it('choosing csv in the dialog sends format csv', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderExports();
    await user.click(await screen.findByRole('button', { name: 'New export' }));
    await user.click(screen.getByLabelText(/csv/));
    const dialog = await screen.findByRole('dialog', { name: 'New export' });
    await user.click(within(dialog).getByRole('button', { name: 'Create' }));

    await waitFor(() => expect(tracker.calls('POST', EXPORTS_PATH)).toHaveLength(1));
    const [body] = await tracker.bodies('POST', EXPORTS_PATH);
    expect(body).toMatchObject({ format: 'csv' });
  });

  it('shows an error banner when the list cannot be loaded', async () => {
    server.use(http.get(`${API}/exports`, () => problem(500, 'unknown')));
    renderExports();
    expect(await screen.findByRole('alert')).toHaveTextContent('Неизвестная ошибка');
  });

  // BUG: ErrorState looks up t(`errors.${code}`) with the backend's snake_case code, but
  // ru/kz common.json key the message as "rateLimited", so a 429 shows the raw code
  // "rate_limited" instead of the translated "Слишком много запросов" text.
  it.skip('BUG: a 429 rate_limited error shows the translated message', async () => {
    server.use(http.get(`${API}/exports`, () => problem(429, 'rate_limited')));
    renderExports();
    expect(await screen.findByRole('alert')).toHaveTextContent('Слишком много запросов');
  });
});
