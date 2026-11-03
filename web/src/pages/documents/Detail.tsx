// src/pages/documents/Detail.tsx — header, timeline, pages+OCR, extraction read-only, reprocess (plan §11)
import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api } from '../../api/client';
import { StatusDot, ConfidenceBadge, DocTypeChip } from '../../components/ui/chips';
import { ErrorState, ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Doc = components['schemas']['Document'];
type Extraction = components['schemas']['Extraction'];
type DocPage = components['schemas']['DocumentPage'];

export default function DocumentDetail() {
  const { id } = useParams();
  const { t } = useTranslation('common');
  const toasts = useToasts();
  const [pageNo, setPageNo] = useState(1);
  const [reprocess, setReprocess] = useState(false);

  const docQ = useQuery({ queryKey: ['documents', id], queryFn: () => api.get<Doc>(`/documents/${id}`), enabled: !!id });
  const extrQ = useQuery({
    queryKey: ['extraction', id],
    queryFn: () => api.get<Extraction>(`/documents/${id}/extraction`),
    enabled: !!id,
  });
  const pageQ = useQuery({
    queryKey: ['page', id, pageNo],
    queryFn: () => api.get<DocPage>(`/documents/${id}/pages/${pageNo}`),
    enabled: !!id,
  });

  if (docQ.isError) return <main className="page"><ErrorState error={docQ.error} /></main>;
  const d = docQ.data;
  if (!d) return <main className="page"><div className="skeleton" role="status" /></main>;

  return (
    <main className="page">
      <Link to="/batches">{t('common.back')}</Link>
      <h1>{d.title}</h1>
      <p><DocTypeChip type={d.doc_type ?? 'other'} /> <ConfidenceBadge value={d.overall_confidence} /> <StatusDot status={d.status} /></p>

      <section className="card"><h2>Pipeline</h2>
        <ol>
          {(d.pipeline ?? []).map((p) => (
            <li key={p.step}>{p.step}: {p.status}{p.error ? ` — ${p.error}` : ''}</li>
          ))}
        </ol>
        <button className="btn" onClick={() => setReprocess(true)}>Reprocess</button>
      </section>

      <section className="card"><h2>Pages + OCR</h2>
        <div className="toolbar">
          {[1, 2, 3].map((p) => (
            <button key={p} className="btn" aria-current={pageNo === p} onClick={() => setPageNo(p)}>{p}</button>
          ))}
        </div>
        {pageQ.data && (
          <>
            <img src={pageQ.data.image_url} alt={`page ${pageNo}`} loading="lazy" decoding="async" style={{ maxWidth: '100%' }} />
            <ul>{pageQ.data.lines.map((l) => <li key={l.id}>{l.text}</li>)}</ul>
          </>
        )}
      </section>

      <section className="card"><h2>Extraction (read-only)</h2>
        {extrQ.data ? (
          <dl>
            {Object.entries(extrQ.data.fields).map(([k, f]) => (
              <div key={k}>
                <dt><strong>{k}</strong> <ConfidenceBadge value={f.confidence} /></dt>
                <dd>{String(f.value ?? '—')}{f.source ? ` — “${f.source.quote}” p.${f.source.page_no}` : ''}</dd>
              </div>
            ))}
          </dl>
        ) : <p className="muted">{t('common.loading')}</p>}
        {d.review_task_id && <Link className="btn btn-primary" to={`/review/${d.review_task_id}`}>Open in review</Link>}
      </section>

      <ConfirmDialog
        open={reprocess}
        title="Reprocess document?"
        confirmLabel="Reprocess"
        onConfirm={async () => {
          await api.post(`/documents/${id}/reprocess`, { from_step: 'ocr' });
          toasts.push('Reprocess queued', 'success');
          setReprocess(false);
          void docQ.refetch();
        }}
        onClose={() => setReprocess(false)}
      />
    </main>
  );
}
