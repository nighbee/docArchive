// src/pages/admin/Schemas.tsx — list/create/activate + JSON validation + reprocess impact (plan §16.1)
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api, ApiError } from '../../api/client';
import { DataTable } from '../../components/ui/table';
import { ConfirmDialog, ErrorState } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Schema = components['schemas']['ExtractionSchema'];

export default function SchemasPage() {
  const { t } = useTranslation('admin');
  const toasts = useToasts();
  const [name, setName] = useState('');
  const [json, setJson] = useState('{"type":"object","properties":{}}');
  const [jsonError, setJsonError] = useState<string | null>(null);
  const [activateId, setActivateId] = useState<string | null>(null);
  const [reprocess, setReprocess] = useState('none');

  const q = useQuery({ queryKey: ['schemas'], queryFn: () => api.get<Schema[]>(`/schemas`) });

  function validateJson(v: string): boolean {
    try {
      JSON.parse(v);
      setJsonError(null);
      return true;
    } catch (e) {
      setJsonError((e as Error).message);
      return false;
    }
  }

  async function create() {
    if (!validateJson(json)) return;
    try {
      await api.post(`/schemas`, { name, json_schema: JSON.parse(json) });
      toasts.push(t('schemas.create'), 'success');
      setName('');
      void q.refetch();
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'failed', 'danger');
    }
  }

  async function activate() {
    if (!activateId) return;
    const res = await api.post<{ jobs_queued: number }>(`/schemas/${activateId}/activate`, { reprocess });
    toasts.push(`jobs_queued: ${res.jobs_queued}`, 'success');
    setActivateId(null);
    void q.refetch();
  }

  if (q.isError) return <main className="page"><ErrorState error={q.error} /></main>;

  return (
    <main className="page">
      <h1>{t('schemas.title')}</h1>
      <section className="card">
        <h2>{t('schemas.create')}</h2>
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="name" aria-label="name" />
        <textarea value={json} onChange={(e) => { setJson(e.target.value); validateJson(e.target.value); }} rows={6} aria-label="json_schema" aria-describedby={jsonError ? 'json-err' : undefined} />
        {jsonError && <span id="json-err" className="field-error" role="alert">{jsonError}</span>}
        <button className="btn btn-primary" disabled={!name.trim()} onClick={create}>{t('schemas.create')}</button>
      </section>
      <DataTable<Schema & { id: string }>
        rows={(q.data ?? []).map((s) => ({ ...s, id: s.id }))}
        columns={[
          { key: 'name', header: 'Name', render: (s) => `${s.name} v${s.version}` },
          { key: 'active', header: '', render: (s) => (s.is_active ? <span className="chip" data-tone="success">{t('schemas.active')}</span> : <button className="btn" onClick={() => setActivateId(s.id)}>{t('schemas.activate')}</button>) },
          { key: 'thr', header: 'Threshold', render: (s) => String(s.confidence_threshold ?? '—') },
          { key: 'at', header: 'Created', render: (s) => s.created_at },
        ]}
      />
      <ConfirmDialog
        open={!!activateId}
        title={t('schemas.activate')}
        body="reprocess: none/missing_only/all — N docs will requeue"
        confirmLabel={t('schemas.activate')}
        onConfirm={activate}
        onClose={() => setActivateId(null)}
      />
      {activateId && (
        <div className="toolbar" role="radiogroup" aria-label="reprocess">
          {['none', 'missing_only', 'all'].map((r) => (
            <label key={r}><input type="radio" checked={reprocess === r} onChange={() => setReprocess(r)} /> {r}</label>
          ))}
        </div>
      )}
    </main>
  );
}
