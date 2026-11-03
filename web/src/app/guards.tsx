// src/app/guards.tsx
// Assumptions: react-router-dom v6; scope-based guards per plan §4.
import type { ReactNode } from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { useAuth } from '../auth/context';

export function RequireAuth({ children }: { children: ReactNode }) {
  const { isAuthenticated } = useAuth();
  const location = useLocation();
  if (!isAuthenticated) {
    return <Navigate to="/login" state={{ from: location.pathname + location.search }} replace />;
  }
  return <>{children}</>;
}

export function hasScope(scopes: string[] | undefined, scope: string): boolean {
  if (!scopes) return false;
  if (scopes.includes('*') || scopes.includes('admin')) return true;
  return scopes.includes(scope);
}

export function RequireScope({ scope, children }: { scope: string; children: ReactNode }) {
  const { user } = useAuth();
  if (!user) return <Navigate to="/login" replace />;
  if (!hasScope(user.scopes, scope)) {
    return (
      <main className="page">
        {/* 403: scope missing, request-id available from last error via session help */}
        <h1>403</h1>
        <p>Forbidden — missing scope: {scope}</p>
        <a href="/">Back home</a>
      </main>
    );
  }
  return <>{children}</>;
}
