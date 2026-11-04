// Admin pages: Users (list, create with one-time temp password, block with confirm) and API Keys (secret once, copy, revoke with confirm).
import { describe, it, expect, vi } from 'vitest';
import { waitFor, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import UsersPage from '../pages/admin/Users';
import KeysPage from '../pages/admin/Keys';
import { server } from './server';
import { API, IDS, operator, problem, renderWithProviders, toastText, trackRequests } from './utils';

const SECRET = 'dak_test_0123456789';

function renderUsers() {
  return renderWithProviders(<UsersPage />, { route: '/admin/users', path: '/admin/users' });
}

function renderKeys() {
  return renderWithProviders(<KeysPage />, { route: '/admin/keys', path: '/admin/keys' });
}

describe('admin users page', () => {
  it('lists users with login, role and status', async () => {
    renderUsers();
    expect(await screen.findByText('operator1')).toBeInTheDocument();
    const row = screen.getByText('operator1').closest('tr') as HTMLElement;
    expect(within(row).getByText('operator')).toBeInTheDocument();
    expect(within(row).getByText('active')).toBeInTheDocument();
  });

  it('keeps Create disabled until a login is entered', async () => {
    const user = userEvent.setup();
    renderUsers();
    const create = screen.getByRole('button', { name: 'Новый пользователь' });
    expect(create).toBeDisabled();
    await user.type(screen.getByLabelText('login'), 'newuser');
    expect(create).toBeEnabled();
  });

  it('creates a user with a temporary password and shows it once in a toast', async () => {
    const user = userEvent.setup();
    server.use(
      http.post(`${API}/users`, () =>
        HttpResponse.json({ id: 'u2', login: 'newuser', role: 'analyst', status: 'active', temporary_password: 'Tmp-Pass-1' }, { status: 201 }),
      ),
    );
    const tracker = trackRequests();
    renderUsers();
    await user.type(screen.getByLabelText('login'), 'newuser');
    await user.type(screen.getByLabelText('full name'), 'Новый Сотрудник');
    await user.selectOptions(screen.getByLabelText('role'), 'analyst');
    await user.click(screen.getByRole('button', { name: 'Новый пользователь' }));

    await waitFor(() => expect(toastText()).toContain('created: Tmp-Pass-1'));
    const [body] = await tracker.bodies('POST', '/users');
    expect(body).toEqual({
      login: 'newuser',
      full_name: 'Новый Сотрудник',
      role: 'analyst',
      provider: 'local',
      temporary_password: true,
    });
    expect(screen.getByLabelText('login')).toHaveValue('');
  });

  it('shows the error code when user creation fails', async () => {
    const user = userEvent.setup();
    server.use(http.post(`${API}/users`, () => problem(409, 'login_taken')));
    renderUsers();
    await user.type(screen.getByLabelText('login'), 'operator1');
    await user.click(screen.getByRole('button', { name: 'Новый пользователь' }));
    await waitFor(() => expect(toastText()).toContain('login_taken'));
  });

  it('blocking a user asks for confirmation, then PATCHes status blocked', async () => {
    const user = userEvent.setup();
    server.use(
      http.patch(`${API}/users/:id`, () => HttpResponse.json({ ...operator, status: 'blocked' })),
    );
    const tracker = trackRequests();
    renderUsers();
    await user.click(await screen.findByRole('button', { name: 'Заблокировать' }));
    const dialog = await screen.findByRole('dialog', { name: 'Заблокировать' });
    expect(tracker.calls('PATCH', `/users/${operator.id}`)).toHaveLength(0);

    await user.click(within(dialog).getByRole('button', { name: 'Заблокировать' }));
    await waitFor(() => expect(tracker.calls('PATCH', `/users/${IDS.user}`)).toHaveLength(1));
    const [body] = await tracker.bodies('PATCH', `/users/${IDS.user}`);
    expect(body).toEqual({ status: 'blocked' });
  });
});

describe('admin API keys page', () => {
  it('creates a key with cases:read scope and shows the secret once', async () => {
    const user = userEvent.setup();
    server.use(http.post(`${API}/api-keys`, () => HttpResponse.json({ id: 'k1', key: SECRET }, { status: 201 })));
    const tracker = trackRequests();
    renderKeys();
    await user.type(screen.getByLabelText('name'), 'ci-bot');
    await user.click(screen.getByRole('button', { name: 'Новый ключ' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(SECRET);
    expect(screen.getByRole('alert')).toHaveTextContent('Секрет показан один раз');
    const [body] = await tracker.bodies('POST', '/api-keys');
    expect(body).toEqual({ name: 'ci-bot', scopes: ['cases:read'] });
  });

  it('copies the secret to the clipboard', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    server.use(http.post(`${API}/api-keys`, () => HttpResponse.json({ id: 'k1', key: SECRET }, { status: 201 })));
    renderKeys();
    await user.type(screen.getByLabelText('name'), 'ci-bot');
    await user.click(screen.getByRole('button', { name: 'Новый ключ' }));
    await user.click(await screen.findByRole('button', { name: 'Copy' }));
    expect(writeText).toHaveBeenCalledWith(SECRET);
  });

  it('reports the error code when key creation fails', async () => {
    const user = userEvent.setup();
    server.use(http.post(`${API}/api-keys`, () => problem(409, 'name_taken')));
    renderKeys();
    await user.type(screen.getByLabelText('name'), 'ci-bot');
    await user.click(screen.getByRole('button', { name: 'Новый ключ' }));
    await waitFor(() => expect(toastText()).toContain('name_taken'));
    expect(screen.queryByText(SECRET)).not.toBeInTheDocument();
  });

  it('revoke stays disabled until a key id is entered', async () => {
    const user = userEvent.setup();
    renderKeys();
    const section = screen.getByRole('heading', { name: 'Отозвать' }).closest('section') as HTMLElement;
    const revoke = within(section).getByRole('button', { name: 'Отозвать' });
    expect(revoke).toBeDisabled();
    await user.type(screen.getByLabelText('key id'), 'k1');
    expect(revoke).toBeEnabled();
  });

  it('revoking asks for confirmation before DELETE and reports success', async () => {
    const user = userEvent.setup();
    server.use(http.delete(`${API}/api-keys/:id`, () => new HttpResponse(null, { status: 204 })));
    const tracker = trackRequests();
    renderKeys();
    await user.type(screen.getByLabelText('key id'), 'k1');
    const section = screen.getByRole('heading', { name: 'Отозвать' }).closest('section') as HTMLElement;
    await user.click(within(section).getByRole('button', { name: 'Отозвать' }));

    const dialog = await screen.findByRole('dialog', { name: 'Отозвать' });
    expect(tracker.calls('DELETE', '/api-keys/k1')).toHaveLength(0);
    await user.click(within(dialog).getByRole('button', { name: 'Отозвать' }));

    await waitFor(() => expect(toastText()).toContain('revoked'));
    expect(tracker.calls('DELETE', '/api-keys/k1')).toHaveLength(1);
    expect(screen.getByLabelText('key id')).toHaveValue('');
  });
});
