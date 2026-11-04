// Review work screen: load task + scan + fields, edit, save (PATCH), 412 conflict, claim/release, approve, drafts.
import { describe, it, expect } from 'vitest';
import { waitFor, within, fireEvent, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import WorkScreen from '../pages/review/WorkScreen';
import { server } from './server';
import { API, IDS, problem, renderWithProviders, toastText, trackRequests } from './utils';

const TASK_ROUTE = `/review/${IDS.task}`;
const EXTRACTION_PATH = `/documents/${IDS.doc}/extraction`;
const FIELDS_PATH = `/extractions/${IDS.extraction}/fields`;
const DRAFT_KEY = `draft:${IDS.task}`;

function renderWork() {
  return renderWithProviders(<WorkScreen />, {
    route: TASK_ROUTE,
    path: '/review/:taskId',
    extra: [{ path: '/review', element: <div>queue-page</div> }],
  });
}

function fieldRow(name: string) {
  return screen.getByText(name).closest('.field-row') as HTMLElement;
}

const OTHER_TASK_ID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';

describe('review work screen', () => {
  it('loads the task and renders the scan page with every extracted field', async () => {
    renderWork();
    await screen.findByText('case_number');
    expect(screen.getByRole('heading', { name: 'Проверка документа' })).toBeInTheDocument();
    expect(screen.getByAltText('page 1')).toHaveAttribute('src', expect.stringContaining('data:image/svg+xml'));
    for (const name of ['case_number', 'outcome', 'applicant_bin']) {
      expect(screen.getByText(name)).toBeInTheDocument();
    }
  });

  it('lists the OCR lines of the current page under the OCR disclosure', async () => {
    const { container } = renderWork();
    await screen.findByText('case_number');
    await waitFor(() => expect(container.querySelectorAll('details li')).toHaveLength(2));
    const items = Array.from(container.querySelectorAll('details li'));
    expect(items[0]).toHaveTextContent('Дело № 1245-21');
    expect(items[1]).toHaveTextContent('БИН 123456789012');
  });

  it('warns about missing required fields and disables approve while outcome is empty', async () => {
    renderWork();
    await screen.findByText('case_number');
    expect(await screen.findByRole('alert')).toHaveTextContent('required_fields_missing: outcome');
    expect(screen.getByRole('button', { name: 'Одобрить' })).toBeDisabled();
  });

  it('sends an edited field value in the PATCH body', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    const input = await screen.findByLabelText('case_number');
    await user.clear(input);
    await user.type(input, '9999-21');
    await user.click(screen.getByRole('button', { name: 'Сохранить' }));

    await waitFor(() => expect(tracker.calls('PATCH', FIELDS_PATH)).toHaveLength(1));
    const [body] = await tracker.bodies('PATCH', FIELDS_PATH);
    expect(body).toEqual({ fields: { case_number: { value: '9999-21' } }, comment: null });
  });

  it('shows a success toast after a successful save', async () => {
    const user = userEvent.setup();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Сохранить' }));
    await waitFor(() => expect(toastText()).toContain('Сохранить'));
  });

  it('opens the conflict dialog on 412 and refetches the extraction', async () => {
    const user = userEvent.setup();
    server.use(http.patch(`${API}/extractions/:id/fields`, () => problem(412, 'precondition_failed')));
    const tracker = trackRequests();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Сохранить' }));

    const dialog = await screen.findByRole('dialog', { name: 'Данные изменились на сервере' });
    expect(within(dialog).getByText(/Ваши правки сохранены в черновике/)).toBeInTheDocument();
    await waitFor(() => expect(tracker.calls('GET', EXTRACTION_PATH).length).toBeGreaterThanOrEqual(2));
  });

  it('closes the conflict dialog with OK', async () => {
    const user = userEvent.setup();
    server.use(http.patch(`${API}/extractions/:id/fields`, () => problem(412, 'precondition_failed')));
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Сохранить' }));
    const dialog = await screen.findByRole('dialog', { name: 'Данные изменились на сервере' });
    await user.click(within(dialog).getByRole('button', { name: 'OK' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('mirrors edits into the session draft so they survive a reload', async () => {
    const user = userEvent.setup();
    renderWork();
    const input = await screen.findByLabelText('case_number');
    await user.clear(input);
    await user.type(input, 'DRAFT-42');
    await waitFor(() => {
      const draft = JSON.parse(sessionStorage.getItem(DRAFT_KEY) ?? '{}') as { edits?: Record<string, unknown> };
      expect(draft.edits?.case_number).toBe('DRAFT-42');
    });
  });

  it('restores an unsaved draft from sessionStorage on mount', async () => {
    sessionStorage.setItem(DRAFT_KEY, JSON.stringify({ edits: { case_number: 'RESTORED-7' }, missingOk: [], comment: '' }));
    renderWork();
    const input = await screen.findByLabelText('case_number');
    await waitFor(() => expect(input).toHaveValue('RESTORED-7'));
  });

  it('claim posts to the claim endpoint', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Взять' }));
    await waitFor(() => expect(tracker.calls('POST', `/review-tasks/${IDS.task}/claim`)).toHaveLength(1));
  });

  it('release posts to the release endpoint', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Вернуть' }));
    await waitFor(() => expect(tracker.calls('POST', `/review-tasks/${IDS.task}/release`)).toHaveLength(1));
  });

  it('page tabs and the ] shortcut load the requested page', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    await user.click(screen.getByRole('tab', { name: '2' }));
    await waitFor(() => expect(tracker.calls('GET', `/documents/${IDS.doc}/pages/2`)).toHaveLength(1));
    fireEvent.keyDown(window, { key: ']' });
    await waitFor(() => expect(tracker.calls('GET', `/documents/${IDS.doc}/pages/3`)).toHaveLength(1));
  });

  it('zoom in increases the displayed scale', async () => {
    const user = userEvent.setup();
    renderWork();
    await screen.findByText('case_number');
    expect(screen.getByText('100%')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Увеличить' }));
    expect(screen.getByText('125%')).toBeInTheDocument();
  });

  it('Ctrl+Enter does not approve while required fields are missing', async () => {
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    fireEvent.keyDown(window, { key: 'Enter', ctrlKey: true });
    await waitFor(() => expect(toastText()).toContain('required_fields_missing'));
    expect(tracker.calls('POST', `/review-tasks/${IDS.task}/approve`)).toHaveLength(0);
  });

  it('approves with the field marked missing_ok and returns to the queue when no next task exists', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await screen.findByText('case_number');
    await user.click(within(fieldRow('outcome')).getByRole('checkbox'));
    const approve = screen.getByRole('button', { name: 'Одобрить' });
    expect(approve).toBeEnabled();
    await user.click(approve);

    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/review'));
    const [body] = await tracker.bodies('POST', `/review-tasks/${IDS.task}/approve`);
    expect(body).toEqual({ missing_ok: ['outcome'], comment: null });
  });

  it('approve navigates to the next open task when one exists', async () => {
    const user = userEvent.setup();
    server.use(
      http.get(`${API}/review-tasks`, () =>
        HttpResponse.json({
          items: [{ id: OTHER_TASK_ID, status: 'open', overall_confidence: 0.4, reasons: [] }],
          next_cursor: null,
        }),
      ),
    );
    renderWork();
    await screen.findByText('case_number');
    await user.click(within(fieldRow('outcome')).getByRole('checkbox'));
    await user.click(screen.getByRole('button', { name: 'Одобрить' }));
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(`/review/${OTHER_TASK_ID}`));
  });

  it('a 422 from approve shows the required-fields toast and stays on the task', async () => {
    const user = userEvent.setup();
    server.use(http.post(`${API}/review-tasks/:id/approve`, () => problem(422, 'required_fields_missing')));
    renderWork();
    await screen.findByText('case_number');
    await user.click(within(fieldRow('outcome')).getByRole('checkbox'));
    await user.click(screen.getByRole('button', { name: 'Одобрить' }));
    await waitFor(() => expect(toastText()).toContain('required_fields_missing'));
    expect(screen.getByTestId('location')).toHaveTextContent(`/review/${IDS.task}`);
  });

  // BUG: WorkScreen.save() calls api.patch without an If-Match header even though the extraction
  // ETag was fetched. The spec (docs/DocArchive_AI_full_spec.md) requires If-Match on PATCH and
  // the server answers 428 without it, so optimistic locking never applies to saves.
  // Re-enable once save passes the ETag (e.g. via patchWithEtag).
  it.skip('BUG: save sends If-Match with the ETag of the extraction it edits', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderWork();
    await user.click(await screen.findByRole('button', { name: 'Сохранить' }));
    await waitFor(() => expect(tracker.calls('PATCH', FIELDS_PATH)).toHaveLength(1));
    expect(tracker.calls('PATCH', FIELDS_PATH)[0]?.headers.get('If-Match')).toBe('"extr-1"');
  });
});
