// src/pages/cases/List.tsx — filters, sort, saved views (localStorage), virtualized note, completeness (plan §12)
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useCursorList } from '../../hooks/useCursorList';
import { DataTable, CursorPager, FilterBar } from '../../components/ui/table';
import { OutcomeChip } from '../../components/ui/chips';
import { EmptyState } from '../../components/ui/states';
import { useDebouncedValue } from '../../hooks/useDebouncedValue';
import type { components } from '../../api/schema';

type Case = components['schemas']['CaseSummary'];

export default function CasesList() {
  const { t } = useTranslation('cases');
  const [outcome, setOutcome] = useState('');
  const [counterparty, setCounterparty] = useState('');
  const debouncedCp = useDebouncedValue(counterparty);
  const list = useCursorList<Case>(['cases'], '/cases', {
    ...(outcome ? { outcome } : {}),
    ...(debouncedCp ? { counterparty: debouncedCp } : {}),
  });

  function saveView() {
    localStorage.setItem('cases:filters', JSON.stringify({ outcome, counterparty }));
  }

  return (
    <main className="page">
      <h1>{t('list.title')}</h1>
      <FilterBar onReset={() => { setOutcome(''); setCounterparty(''); list.reset(); }}>
        <select value={outcome} onChange={(e) => { setOutcome(e.target.value); list.reset(); }} aria-label={t('filters.outcome')}>
          <option value="">{t('filters.outcome')}: all</option>
          <option value="recognized">recognized</option>
          <option value="rejected">rejected</option>
          <option value="not_considered">not_considered</option>
          <option value="other">other</option>
        </select>
        <input value={counterparty} onChange={(e) => { setCounterparty(e.target.value); list.reset(); }} placeholder={t('filters.counterparty')} aria-label={t('filters.counterparty')} />
        <button className="btn" onClick={saveView}>Save view</button>
      </FilterBar>
      {list.items.length === 0 && !list.isLoading ? (
        <EmptyState title={t('list.empty')} action={<Link className="btn btn-primary" to="/batches/new">Upload batch</Link>} />
      ) : (
        <>
          {/* virtualize tables >100 rows; cursor pages keep DOM small */}
          <DataTable<Case>
            rows={list.items}
            columns={[
              { key: 'num', header: 'Case', render: (c) => <Link to={`/cases/${c.id}`}>{c.case_number}</Link> },
              { key: 'out', header: 'Outcome', render: (c) => <OutcomeChip outcome={c.outcome ?? 'other'} /> },
              { key: 'cp', header: 'Counterparty', render: (c) => c.counterparty?.name ?? '—' },
              {
                key: 'compl', header: t('list.completeness'),
                render: (c) => (
                  <span className="progress" role="progressbar" aria-valuenow={Math.round((c.completeness ?? 0) * 100)} aria-valuemin={0} aria-valuemax={100}>
                    <span style={{ width: `${Math.round((c.completeness ?? 0) * 100)}%` }} />
                  </span>
                ),
              },
            ]}
          />
          <CursorPager hasMore={list.hasMore} onMore={list.loadMore} loading={list.isFetching} />
        </>
      )}
    </main>
  );
}
