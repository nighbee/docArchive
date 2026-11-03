// src/app/router.tsx
// Assumptions: lazy routes per plan §4; RequireAuth + RequireScope guards; admin hidden from doc content.
import { lazy, Suspense } from 'react';
import { createBrowserRouter, Navigate, RouterProvider } from 'react-router-dom';
import AppShell from '../components/ui/AppShell';
import { RequireAuth, RequireScope } from './guards';

const LoginPage = lazy(() => import('../auth/LoginPage'));
const BatchesList = lazy(() => import('../pages/batches/List'));
const BatchWizard = lazy(() => import('../pages/batches/Wizard'));
const BatchDetail = lazy(() => import('../pages/batches/Detail'));
const ReviewQueue = lazy(() => import('../pages/review/Queue'));
const WorkScreen = lazy(() => import('../pages/review/WorkScreen'));
const DocumentDetail = lazy(() => import('../pages/documents/Detail'));
const CasesList = lazy(() => import('../pages/cases/List'));
const CaseDetail = lazy(() => import('../pages/cases/Detail'));
const SearchPage = lazy(() => import('../pages/search/Page'));
const ExportsPage = lazy(() => import('../pages/exports/Page'));
const DashboardPage = lazy(() => import('../pages/dashboard/Page'));
const SchemasPage = lazy(() => import('../pages/admin/Schemas'));
const UsersPage = lazy(() => import('../pages/admin/Users'));
const KeysPage = lazy(() => import('../pages/admin/Keys'));
const AuditPage = lazy(() => import('../pages/admin/Audit'));
const HomeRedirect = lazy(() => import('../pages/Home'));

function Fallback() {
  return <div className="page"><p>Loading…</p></div>;
}

const router = createBrowserRouter([
  { path: '/login', element: <Suspense fallback={<Fallback />}><LoginPage /></Suspense> },
  {
    path: '/',
    element: <RequireAuth><AppShell /></RequireAuth>,
    children: [
      { index: true, element: <Suspense fallback={<Fallback />}><HomeRedirect /></Suspense> },
      { path: 'batches', element: <RequireScope scope="batches:read"><Suspense fallback={<Fallback />}><BatchesList /></Suspense></RequireScope> },
      { path: 'batches/new', element: <RequireScope scope="batches:write"><Suspense fallback={<Fallback />}><BatchWizard /></Suspense></RequireScope> },
      { path: 'batches/:id', element: <RequireScope scope="batches:read"><Suspense fallback={<Fallback />}><BatchDetail /></Suspense></RequireScope> },
      { path: 'review', element: <RequireScope scope="review:read"><Suspense fallback={<Fallback />}><ReviewQueue /></Suspense></RequireScope> },
      { path: 'review/:taskId', element: <RequireScope scope="review:write"><Suspense fallback={<Fallback />}><WorkScreen /></Suspense></RequireScope> },
      { path: 'documents/:id', element: <RequireScope scope="documents:read"><Suspense fallback={<Fallback />}><DocumentDetail /></Suspense></RequireScope> },
      { path: 'cases', element: <RequireScope scope="cases:read"><Suspense fallback={<Fallback />}><CasesList /></Suspense></RequireScope> },
      { path: 'cases/:id', element: <RequireScope scope="cases:read"><Suspense fallback={<Fallback />}><CaseDetail /></Suspense></RequireScope> },
      { path: 'search', element: <RequireScope scope="search:read"><Suspense fallback={<Fallback />}><SearchPage /></Suspense></RequireScope> },
      { path: 'exports', element: <RequireScope scope="exports:read"><Suspense fallback={<Fallback />}><ExportsPage /></Suspense></RequireScope> },
      { path: 'dashboard', element: <RequireScope scope="stats:read"><Suspense fallback={<Fallback />}><DashboardPage /></Suspense></RequireScope> },
      { path: 'admin/schemas', element: <RequireScope scope="schemas:manage"><Suspense fallback={<Fallback />}><SchemasPage /></Suspense></RequireScope> },
      { path: 'admin/users', element: <RequireScope scope="users:manage"><Suspense fallback={<Fallback />}><UsersPage /></Suspense></RequireScope> },
      { path: 'admin/api-keys', element: <RequireScope scope="apikeys:manage"><Suspense fallback={<Fallback />}><KeysPage /></Suspense></RequireScope> },
      { path: 'audit', element: <RequireScope scope="audit:read"><Suspense fallback={<Fallback />}><AuditPage /></Suspense></RequireScope> },
      { path: '*', element: <NotFound /> },
    ],
  },
]);

function NotFound() {
  return (
    <main className="page">
      <h1>404</h1>
      <p>Page not found.</p>
      <a href="/">Back home</a>
    </main>
  );
}

export function AppRouter() {
  return <RouterProvider router={router} />;
}

export function roleHome(role: string | undefined): string {
  if (role === 'admin') return '/admin/schemas';
  if (role === 'analyst') return '/cases';
  if (role === 'manager') return '/dashboard';
  return '/review';
}

export { Navigate };
