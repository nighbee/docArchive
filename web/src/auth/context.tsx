// src/auth/context.tsx
// Assumptions: React Router v6, React Query v5; token in memory only (never localStorage).
import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { api, setAccessToken as setClientToken, clearEtags } from '../api/client';
import type { components } from '../api/schema';

type User = components['schemas']['User'];
export type Role = User['role'];

interface AuthState {
  user: User | null;
  isLoading: boolean;
  isAuthenticated: boolean;
  login: (login: string, password: string, provider?: string) => Promise<User>;
  logout: () => Promise<void>;
  refresh: () => Promise<User | null>;
  setUser: (u: User | null) => void;
  defaultRouteFor: (role: Role | undefined) => string;
}

const AuthContext = createContext<AuthState | null>(null);

export function defaultRouteFor(role: Role | undefined): string {
  switch (role) {
    case 'operator':
      return '/review';
    case 'analyst':
      return '/cases';
    case 'manager':
      return '/dashboard';
    case 'admin':
      return '/admin/schemas';
    default:
      return '/review';
  }
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUserState] = useState<User | null>(null);
  const [isLoading, setIsLoading] = useState(false);
  const qc = useQueryClient();

  const setUser = useCallback((u: User | null) => setUserState(u), []);

  const login = useCallback(
    async (loginName: string, password: string, provider = 'local') => {
      const res = await api.post<components['schemas']['TokenResponse']>('/auth/login', {
        login: loginName,
        password,
        provider,
      });
      setClientToken(res.access_token);
      const me = res.user ?? (await api.get<User>('/auth/me'));
      setUserState(me);
      return me;
    },
    [],
  );

  const logout = useCallback(async () => {
    try {
      await api.post('/auth/logout');
    } catch {
      /* best-effort */
    }
    setClientToken(null);
    clearEtags();
    setUserState(null);
    qc.clear();
  }, [qc]);

  const refresh = useCallback(async () => {
    setIsLoading(true);
    try {
      const res = await api.post<components['schemas']['TokenResponse']>('/auth/refresh');
      setClientToken(res.access_token);
      const me = res.user ?? (await api.get<User>('/auth/me'));
      setUserState(me);
      return me;
    } catch {
      setClientToken(null);
      setUserState(null);
      return null;
    } finally {
      setIsLoading(false);
    }
  }, []);

  const value = useMemo<AuthState>(
    () => ({
      user,
      isLoading,
      isAuthenticated: !!user,
      login,
      logout,
      refresh,
      setUser,
      defaultRouteFor,
    }),
    [user, isLoading, login, logout, refresh, setUser],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
