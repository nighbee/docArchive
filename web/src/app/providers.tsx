// src/app/providers.tsx
// Assumptions: React Query v5 (staleTime 15s lists / 30s stats), i18n provider, auth provider.
import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '../i18n';
import { AuthProvider } from '../auth/context';
import { ToastProvider } from '../components/ui/Toasts';

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      gcTime: 5 * 60_000,
      retry: (count, err: unknown) => {
        const status = (err as { status?: number })?.status;
        if (status === 401 || status === 403 || status === 412 || status === 422) return false;
        return count < 2;
      },
      refetchOnWindowFocus: false,
    },
  },
});

export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <AuthProvider>
          <ToastProvider>{children}</ToastProvider>
        </AuthProvider>
      </I18nextProvider>
    </QueryClientProvider>
  );
}

export { queryClient };
