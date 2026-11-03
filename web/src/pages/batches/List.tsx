// src/pages/batches/List.tsx — table: name, status chip, progress bar, created by/at; status filter (plan §9.1)
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useCursorList } from '../../hooks/useCursorList';
import { DataTable, CursorPager, FilterBar } from '../../components/ui/table';
import { StatusDot } from '../../components/ui/chips';
import { EmptyState, ErrorState } from '../../components/ui/states';
import { formatAlmaty } from '../../hooks/useLocale';
import type { components } from '../../api/schema';

type Batch = components['schemas']['Batch'];

export default function BatchesList() {
  const { t, i18n } = useTranslation('common');
  const [status, setStatus] = useState('');
  const list = useCursorList<Batch>(['batches'], '/batches', status ? { status } : {});

  if (list.isError) return <main className="page"><ErrorState error={list.error} onRetry={() => list.refetch()} /></main>;

  return (
    <main className="page">
      <h1>{t('nav.batches')}</h1>
      <FilterBar onReset={() => { setStatus(''); list.reset(); }}>
        <label>
          {t('status.open')}
          <select value={status} onChange={(e) => { setStatus(e.target.value); list.reset(); }} aria-label="status">
            <option value="">{t('common.all')}</option>
            <option value="open">open</option>
            <option value="processing">processing</option>
            <option value="completed">completed</option>
            <option value="completed_with_errors">completed_with_errors</option>
          </select>
        </label>
        <Link className="btn btn-primary" to="/batches/new">{t('common.create')}</Link>
      </FilterBar>

      {list.isLoading ? (
        <div className="skeleton" role="status" aria-label={t('common.loading')} />
      ) : list.items.length === 0 ? (
        <EmptyState title={t('common.empty')} action={<Link className="btn btn-primary" to="/batches/new">{t('common.create')}</Link>} />
      ) : (
        <>
          <DataTable<Batch>
            rows={list.items}
            columns={[
              { key: 'name', header: 'Name', render: (b) => <Link to={`/batches/${b.id}`}>{b.name}</Link> },
              { key: 'status', header: 'Status', render: (b) => <StatusDot status={b.status} /> },
              {
                key: 'progress',
                header: 'Progress',
                render: (b) => {
                  const total = b.progress?.documents_total ?? 0;
                  const indexed = b.progress?.by_status ? Object.values(b.progress.by_status).reduce((a, c) => a + c, 0) : 0;
                  const pct = total ? Math.round((indexed / total) * 100) : 0;
                  return (
                    <span className="progress" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
                      <span style={{ width: `${pct}%` }} />
                    </span>
                  );
                },
              },
              { key: 'at', header: 'Created', render: (b) => formatAlmaty(b.created_at, i18n.language) },
            ]}
          />
          <CursorPager hasMore={list.hasMore} onMore={list.loadMore} loading={list.isFetching} />
        </>
      )}
    </main>
  );
}
