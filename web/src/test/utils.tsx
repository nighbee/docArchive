// src/test/utils.tsx — shared render helpers, request tracking and fixtures for page tests.
import { useEffect, type ReactNode } from 'react';
import { render } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { HttpResponse } from 'msw';
import i18n from '../i18n';
import { AuthProvider, useAuth } from '../auth/context';
import { ToastProvider } from '../components/ui/Toasts';
import { server } from './server';
import type { components } from '../api/schema';

export const API = '*/api/v1';
export const API_PATH = '/api/v1';

export const IDS = {
  task: '33333333-3333-4333-8333-333333333333',
  doc: '44444444-4444-4444-8444-444444444444',
  extraction: '55555555-5555-4555-8555-555555555555',
  batch: '22222222-2222-4222-8222-222222222222',
  user: '11111111-1111-4111-8111-111111111111',
};

export const operator: components['schemas']['User'] = {
  id: IDS.user,
  login: 'operator1',
  full_name: 'Оператор 1',
  role: 'operator',
  scopes: ['review:write'],
  provider: 'local',
  status: 'active',
};

/** RFC 7807-style problem response with a machine code, as the backend returns. */
export function problem(status: number, code: string, detail?: string) {
  return HttpResponse.json(
    { type: 'about:blank', status, code, title: code, detail, request_id: 'req-test-1' },
    { status, headers: { 'Content-Type': 'application/problem+json' } },
  );
}

function Probe() {
  const loc = useLocation();
  return <div data-testid="location">{loc.pathname}</div>;
}

function SetUser() {
  const { setUser } = useAuth();
  useEffect(() => setUser(operator), [setUser]);
  return null;
}

export function renderWithProviders(
  ui: ReactNode,
  opts: { route?: string; path?: string; extra?: Array<{ path: string; element: ReactNode }> } = {},
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const utils = render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <AuthProvider>
          <ToastProvider>
            <MemoryRouter initialEntries={[opts.route ?? '/']}>
              <SetUser />
              <Probe />
              <Routes>
                <Route path={opts.path ?? '/'} element={ui} />
                {(opts.extra ?? []).map((r) => (
                  <Route key={r.path} path={r.path} element={r.element} />
                ))}
              </Routes>
            </MemoryRouter>
          </ToastProvider>
        </AuthProvider>
      </I18nextProvider>
    </QueryClientProvider>,
  );
  return { ...utils, client };
}

/** Records outgoing requests (cloned at request start) so tests can assert method, path, query, headers, body. */
export function trackRequests() {
  const reqs: Request[] = [];
  server.events.on('request:start', ({ request }: { request: Request }) => {
    reqs.push(request.clone());
  });
  const calls = (method: string, path: string) =>
    reqs.filter((r) => r.method === method && new URL(r.url).pathname === `${API_PATH}${path}`);
  const bodies = (method: string, path: string) =>
    Promise.all(
      calls(method, path).map(async (r) => {
        const text = await r.text();
        return text ? (JSON.parse(text) as unknown) : undefined;
      }),
    );
  return { calls, bodies, all: () => reqs };
}

export function toastText(): string {
  return document.querySelector('.toast')?.textContent ?? '';
}
