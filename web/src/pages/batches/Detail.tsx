// src/pages/batches/Detail.tsx — header + stacked status bar + documents table + failed tab + reprocess (plan §9.3)
import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api, ApiError } from '../../api/client';
import { DataTable } from '../../components/ui/table';
import { StatusDot, ConfidenceBadge } from '../../components/ui/chips';
import { ErrorState, ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Batch = components['schemas']['Batch'];
type Doc = components['schemas']['DocumentSummary'];

const BAR_COLORS: Record<string, string> = {
  uploaded: '#5B6470', ocr_done: '#0B5FFF', classified: '#0B5FFF', extracted: '#0B5FFF',
  in_review: '#B7791F', approved: '#12805C', indexed: '#12805C', failed: '#C4320A',
};

export default function BatchDetail() {
  const { id } = useParams();
  const { t } = useTranslation('common');
  const toasts = useToasts();
  const [tab, setTab] = useState<'all' | 'failed'>('all');
  const [reprocessId, setReprocessId] = useState<string | null>(null);

  const batchQ = useQuery({ queryKey: ['batches', id], queryFn: () => api.get<Batch>(`/batches/${id}`) });
  const docsQ = useQuery({
    queryKey: ['documents', 'batch', id, tab],
    queryFn: () =>
      api.get<{ items: Doc[]; next_cursor: string | null }>(`/documents`, {
        params: { query: { batch_id: id, status: tab === 'failed' ? 'failed' : undefined } },
      }),
    enabled: !!id,
  });

  async function reprocess() {
    if (!reprocessId) return;
    try {
      await api.post(`/documents/${reprocessId}/reprocess`, { from_step: 'ocr', reason: 'operator retry' });
      toasts.push('Reprocess queued', 'success');
      setReprocessId(null);
      void docsQ.refetch();
    } catch (e) {
      toasts.push(e instanceof ApiError ? `${t('errors.requestFailed')} (${e.code})` : t('errors.requestFailed'), 'danger');
    }
  }

  if (batchQ.isError) return <main className="page"><ErrorState error={batchQ.error} onRetry={() => batchQ.refetch()} /></main>;
  if (batchQ.isLoading || !batchQ.data) return <main className="page"><div className="skeleton" role="status" /></main>;
  const b = batchQ.data;
  const by = b.progress?.by_status ?? {};
  const total = b.progress?.documents_total ?? 0;

  return (
    <main className="page">
      <Link to="/batches">{t('common.back')}</Link>
      <h1>{b.name}</h1>
      <p className="muted"><StatusDot status={b.status} /> · {total} docs</p>
      <div className="stacked" role="img" aria-label="progress">
        {Object.entries(by).map(([s, c]) => (
          <span key={s} title={`${s}: ${c}`} style={{ width: total ? `${(c / total) * 100}%` : 0, background: BAR_COLORS[s] ?? '#999' }} />
        ))}
      </div>
      <div className="toolbar" role="tablist" style={{ marginTop: 12 }}>
        <button className="btn" role="tab" aria-selected={tab === 'all'} onClick={() => setTab('all')}>All</button>
        <button className="btn" role="tab" aria-selected={tab === 'failed'} onClick={() => setTab('failed')}>Failed</button>
      </div>
      {docsQ.isLoading ? (
        <div className="skeleton" role="status" />
      ) : (
        <DataTable<Doc>
          rows={docsQ.data?.items ?? []}
          columns={[
            { key: 'title', header: 'Title', render: (d) => <Link to={`/documents/${d.id}`}>{d.title}</Link> },
            { key: 'status', header: 'Status', render: (d) => <StatusDot status={d.status} /> },
            { key: 'conf', header: 'Conf', render: (d) => <ConfidenceBadge value={d.overall_confidence} /> },
            ...(tab === 'failed'
              ? [{ key: 'act', header: '', render: (d: Doc) => <button className="btn" onClick={() => setReprocessId(d.id)}>Reprocess</button> }]
              : []),
          ]}
        />
      )}
      <ConfirmDialog
        open={!!reprocessId}
        title="Reprocess document?"
        body="from_step=ocr"
        confirmLabel="Reprocess"
        onConfirm={reprocess}
        onClose={() => setReprocessId(null)}
      />
    </main>
  );
}
