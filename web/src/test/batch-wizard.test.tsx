// Batch upload wizard: meta -> files -> review + upload, validation, error toast, upload + close batch.
import { describe, it, expect } from 'vitest';
import { waitFor, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import BatchWizard from '../pages/batches/Wizard';
import { server } from './server';
import { API, IDS, problem, renderWithProviders, toastText, trackRequests } from './utils';

const BATCHES_PATH = '/batches';
const UPLOADS_PATH = `/batches/${IDS.batch}/uploads`;
const COMPLETE_PATH = `/batches/${IDS.batch}/uploads/complete`;

const CORS = { 'Access-Control-Allow-Origin': '*', 'Access-Control-Allow-Headers': '*', 'Access-Control-Allow-Methods': 'PUT' };

/** Presigned-PUT target: jsdom's XHR needs CORS headers, and the PUT status decides upload success. */
function minioHandlers(putStatus = 200) {
  return [
    http.options('https://minio.local/put', () => new HttpResponse(null, { status: 204, headers: CORS })),
    http.put('https://minio.local/put', () => new HttpResponse(null, { status: putStatus, headers: CORS })),
  ];
}

function renderWizard() {
  return renderWithProviders(<BatchWizard />, {
    route: '/batches/new',
    path: '/batches/new',
    extra: [{ path: '/batches/:id', element: <div>batch-detail</div> }],
  });
}

/** user-event applies the input accept filter by default; disable it so invalid types reach validation. */
function setup() {
  return userEvent.setup({ applyAccept: false });
}

async function goToFilesStep(user: ReturnType<typeof setup>) {
  await user.type(screen.getByLabelText(/Name/), 'КТЖ 2021');
  await user.click(screen.getByRole('button', { name: 'Создать' }));
  await screen.findByRole('heading', { name: 'Files' });
}

const pdf = () => new File(['%PDF-1.4 test'], 'a.pdf', { type: 'application/pdf' });

describe('batch upload wizard', () => {
  it('keeps Create disabled until a batch name is entered', async () => {
    const user = setup();
    renderWizard();
    const create = screen.getByRole('button', { name: 'Создать' });
    expect(create).toBeDisabled();
    await user.type(screen.getByLabelText(/Name/), '   ');
    expect(create).toBeDisabled();
    await user.clear(screen.getByLabelText(/Name/));
    await user.type(screen.getByLabelText(/Name/), 'Box 1');
    expect(create).toBeEnabled();
  });

  it('creates the batch with the chosen grouping and advances to the files step', async () => {
    const user = setup();
    const tracker = trackRequests();
    renderWizard();
    await user.type(screen.getByLabelText(/Name/), 'Box 1');
    await user.click(screen.getByLabelText(/by_folder/));
    await user.click(screen.getByRole('button', { name: 'Создать' }));

    await screen.findByRole('heading', { name: 'Files' });
    const [body] = await tracker.bodies('POST', BATCHES_PATH);
    expect(body).toEqual({ name: 'Box 1', grouping: 'by_folder' });
  });

  it('shows a request-failed toast when the batch cannot be created', async () => {
    const user = setup();
    server.use(http.post(`${API}/batches`, () => problem(500, 'unknown')));
    renderWizard();
    await user.type(screen.getByLabelText(/Name/), 'Box 1');
    await user.click(screen.getByRole('button', { name: 'Создать' }));
    await waitFor(() => expect(toastText()).toContain('Запрос не удался'));
    expect(screen.queryByRole('heading', { name: 'Files' })).not.toBeInTheDocument();
  });

  it('flags files with an unsupported type inline', async () => {
    const user = setup();
    renderWizard();
    await goToFilesStep(user);
    await user.upload(screen.getByLabelText('files'), new File(['x'], 'notes.txt', { type: 'text/plain' }));
    expect(await screen.findByText('bad_type')).toBeInTheDocument();
  });

  it('keeps the Next button disabled until at least one file is staged', async () => {
    const user = setup();
    renderWizard();
    await goToFilesStep(user);
    const next = screen.getByRole('button', { name: 'Применить' });
    expect(next).toBeDisabled();
    await user.upload(screen.getByLabelText('files'), pdf());
    expect(await screen.findByText(/a\.pdf/)).toBeInTheDocument();
    expect(next).toBeEnabled();
  });

  it('review step summarises the staged file count', async () => {
    const user = setup();
    renderWizard();
    await goToFilesStep(user);
    await user.upload(screen.getByLabelText('files'), pdf());
    await user.click(await screen.findByRole('button', { name: 'Применить' }));
    expect(await screen.findByText(/1 files/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Upload + close batch' })).toBeEnabled();
  });

  it('Back on the files step returns to the meta step with the name kept', async () => {
    const user = setup();
    renderWizard();
    await goToFilesStep(user);
    await user.click(screen.getByRole('button', { name: 'Назад' }));
    expect(await screen.findByLabelText(/Name/)).toHaveValue('КТЖ 2021');
  });

  it('requests an upload ticket for the staged file, then closes the batch with the uploaded id', async () => {
    const user = setup();
    server.use(...minioHandlers());
    const tracker = trackRequests();
    renderWizard();
    await goToFilesStep(user);
    await user.upload(screen.getByLabelText('files'), pdf());
    await user.click(await screen.findByRole('button', { name: 'Применить' }));
    await user.click(screen.getByRole('button', { name: 'Upload + close batch' }));

    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(`/batches/${IDS.batch}`));
    const [ticket] = await tracker.bodies('POST', UPLOADS_PATH);
    expect(ticket).toMatchObject({ files: [{ filename: 'a.pdf', size: pdf().size, content_type: 'application/pdf' }] });
    const [complete] = await tracker.bodies('POST', COMPLETE_PATH);
    expect(complete).toEqual({ upload_ids: ['upl-0'], close_batch: true });
  });

  it('a failed PUT marks the file as failed and completes without it', async () => {
    const user = setup();
    server.use(...minioHandlers(500));
    const tracker = trackRequests();
    renderWizard();
    await goToFilesStep(user);
    await user.upload(screen.getByLabelText('files'), pdf());
    await user.click(await screen.findByRole('button', { name: 'Применить' }));
    await user.click(screen.getByRole('button', { name: 'Upload + close batch' }));

    await waitFor(() => expect(tracker.calls('POST', COMPLETE_PATH)).toHaveLength(1));
    const [complete] = await tracker.bodies('POST', COMPLETE_PATH);
    expect(complete).toEqual({ upload_ids: [], close_batch: true });
  });
});
