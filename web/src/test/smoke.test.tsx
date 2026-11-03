// src/test/smoke.test.tsx — render login, guard redirects (plan F0 line 226)
import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '../i18n';
import LoginPage from '../auth/LoginPage';
import { RequireAuth } from '../app/guards';
import { AuthProvider } from '../auth/context';

function shell(ui: React.ReactNode, initialEntries: string[] = ['/']) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <AuthProvider>
          <MemoryRouter initialEntries={initialEntries}>{ui}</MemoryRouter>
        </AuthProvider>
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('smoke', () => {
  it('renders login form', () => {
    shell(<LoginPage />);
    expect(screen.getByLabelText(/Логин|Логин/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Войти|Кіру/ })).toBeInTheDocument();
  });

  it('guard redirects unauthenticated to /login', () => {
    shell(
      <>
        <Routes>
          <Route path="/login" element={<div>login-page</div>} />
          <Route path="/secret" element={<RequireAuth><div>secret</div></RequireAuth>} />
        </Routes>
      </>,
      ['/secret'],
    );
    expect(screen.getByText('login-page')).toBeInTheDocument();
    expect(screen.queryByText('secret')).not.toBeInTheDocument();
  });
});
