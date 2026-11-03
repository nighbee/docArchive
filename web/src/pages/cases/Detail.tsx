// src/pages/cases/Detail.tsx — header, provenance, documents grid, manual correction (If-Match) (plan §12)
import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api, ApiError, getEtag } from '../../api/client';
import { OutcomeChip } from '../../components/ui/chips';
import { ErrorState, ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Case = components['schemas']['Case'];

export default function CaseDetail() {
  const { id } = useParams();
  const { t } = useTranslation('cases');
  const tCommon = useTranslation('common').t;
  const toasts = useToasts();
  const [correctOpen, setCorrectOpen] = useState(false);
  const [field, setField] = useState('outcome');
  const [value, setValue] = useState('');
  const [comment, setComment] = useState('');

  const q = useQuery({
    queryKey: ['cases', id],
    queryFn: () => api.get<Case>(`/cases/${id}`),
    enabled: !!id,
  });

  async function correct() {
    try {
      const etag = getEtag(`/api/v1/cases/${id}`);
      await api.patch(`/cases/${id}`, { fields: { [field]: { value } }, comment }, { ifMatch: etag ?? '' });
      toasts.push(tCommon('common.save'), 'success');
      setCorrectOpen(false);
      void q.refetch();
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'failed', 'danger');
    }
  }

  if (q.isError) return <main className="page"><ErrorState error={q.error} /></main>;
  const c = q.data;
  if (!c) return <main className="page"><div className="skeleton" role="status" /></main>;

  return (
    <main className="page">
      <Link to="/cases">{t('list.title')}</Link>
      <h1>{c.case_number}</h1>
      <p><OutcomeChip outcome={c.outcome ?? 'other'} /></p>
      <section className="card"><h2>{t('detail.provenance')}</h2>
        <dl>
          {Object.entries(c.fields ?? {}).map(([k, f]) => (
            <div key={k}>
              <dt><strong>{k}</strong> ({f.status})</dt>
              <dd>{String(f.value ?? '—')} — <Link to={`/documents/${f.source_document_id}`}>doc</Link> p.{f.page_no}</dd>
            </div>
          ))}
        </dl>
      </section>
      <section className="card"><h2>{t('detail.documents')}</h2>
        <ul>{(c.documents ?? []).map((d) => <li key={d.id}><Link to={`/documents/${d.id}`}>{d.title}</Link></li>)}</ul>
      </section>
      <button className="btn" onClick={() => setCorrectOpen(true)}>Correct</button>
      <ConfirmDialog
        open={correctOpen}
        title="Manual correction"
        confirmLabel={tCommon('common.save')}
        onConfirm={correct}
        onClose={() => setCorrectOpen(false)}
        body="Writes audit with comment"
      />
      {correctOpen && (
        <div className="card">
          <input value={field} onChange={(e) => setField(e.target.value)} aria-label="field" />
          <input value={value} onChange={(e) => setValue(e.target.value)} aria-label="value" />
          <input value={comment} onChange={(e) => setComment(e.target.value)} aria-label="comment" placeholder="comment" />
        </div>
      )}
    </main>
  );
}
