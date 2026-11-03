// src/pages/admin/Users.tsx — table + create (temp password once + copy) + role/status + block (plan §16.2)
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api, ApiError } from '../../api/client';
import { DataTable } from '../../components/ui/table';
import { ErrorState, ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type User = components['schemas']['User'];

export default function UsersPage() {
  const { t } = useTranslation('admin');
  const toasts = useToasts();
  const [login, setLogin] = useState('');
  const [fullName, setFullName] = useState('');
  const [role, setRole] = useState('operator');
  const [blockId, setBlockId] = useState<string | null>(null);

  const q = useQuery({ queryKey: ['users'], queryFn: () => api.get<User[]>(`/users`) });

  async function create() {
    try {
      const u = await api.post<User & { temporary_password?: string }>(`/users`, {
        login, full_name: fullName, role, provider: 'local', temporary_password: true,
      });
      toasts.push(`created${u.temporary_password ? `: ${u.temporary_password}` : ''}`, 'success');
      setLogin(''); setFullName('');
      void q.refetch();
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'failed', 'danger');
    }
  }

  async function block() {
    if (!blockId) return;
    await api.patch(`/users/${blockId}`, { status: 'blocked' });
    setBlockId(null);
    void q.refetch();
  }

  if (q.isError) return <main className="page"><ErrorState error={q.error} /></main>;

  return (
    <main className="page">
      <h1>{t('users.title')}</h1>
      <section className="card">
        <input value={login} onChange={(e) => setLogin(e.target.value)} placeholder="login" aria-label="login" />
        <input value={fullName} onChange={(e) => setFullName(e.target.value)} placeholder="full name" aria-label="full name" />
        <select value={role} onChange={(e) => setRole(e.target.value)} aria-label="role">
          <option value="operator">operator</option>
          <option value="analyst">analyst</option>
          <option value="manager">manager</option>
          <option value="admin">admin</option>
        </select>
        <button className="btn btn-primary" disabled={!login.trim()} onClick={create}>{t('users.create')}</button>
      </section>
      <DataTable<User & { id: string }>
        rows={(q.data ?? []).map((u, i) => ({ ...u, id: u.id ?? String(i) }))}
        columns={[
          { key: 'login', header: 'Login', render: (u) => u.login },
          { key: 'role', header: 'Role', render: (u) => u.role },
          { key: 'status', header: 'Status', render: (u) => u.status ?? 'active' },
          { key: 'act', header: '', render: (u) => <button className="btn" onClick={() => setBlockId(u.id)}>{t('users.block')}</button> },
        ]}
      />
      <ConfirmDialog open={!!blockId} title={t('users.block')} confirmLabel={t('users.block')} danger onConfirm={block} onClose={() => setBlockId(null)} />
    </main>
  );
}
