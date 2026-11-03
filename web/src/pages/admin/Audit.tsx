// src/pages/admin/Audit.tsx — filters + diff expand + request-id copy + client CSV (≤200) (plan §16.3)
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useCursorList } from '../../hooks/useCursorList';
import { DataTable, CursorPager, FilterBar } from '../../components/ui/table';
import { ErrorState } from '../../components/ui/states';
import type { components } from '../../api/schema';

type Entry = components['schemas']['AuditEntry'];

export default function AuditPage() {
  const { t } = useTranslation('admin');
  const [action, setAction] = useState('');
  const [entity, setEntity] = useState('');
  const [expanded, setExpanded] = useState<number | null>(null);
  const list = useCursorList<Entry>(['audit'], '/audit-log', {
    ...(action ? { action } : {}),
    ...(entity ? { entity } : {}),
  });

  function exportCsv() {
    const rows = list.items.slice(0, 200);
    const csv = ['id,at,actor,action,entity,entity_id', ...rows.map((r) => [r.id, r.at, r.actor?.login ?? '', r.action, r.entity, r.entity_id].join(','))].join('\n');
    const blob = new Blob(['\uFEFF' + csv], { type: 'text/csv;charset=utf-8' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'audit.csv';
    a.click();
  }

  if (list.isError) return <main className="page"><ErrorState error={list.error} /></main>;

  return (
    <main className="page">
      <h1>{t('audit.title')}</h1>
      <FilterBar onReset={() => { setAction(''); setEntity(''); list.reset(); }}>
        <input value={action} onChange={(e) => { setAction(e.target.value); list.reset(); }} placeholder={t('audit.action')} aria-label={t('audit.action')} />
        <input value={entity} onChange={(e) => { setEntity(e.target.value); list.reset(); }} placeholder={t('audit.entity')} aria-label={t('audit.entity')} />
        <button className="btn" onClick={exportCsv}>CSV</button>
      </FilterBar>
      <DataTable<Entry & { id: number }>
        rows={list.items.map((e) => ({ ...e, id: e.id }))}
        columns={[
          { key: 'at', header: 'At', render: (e) => e.at },
          { key: 'actor', header: t('audit.actor'), render: (e) => e.actor?.login ?? '—' },
          { key: 'action', header: t('audit.action'), render: (e) => e.action },
          { key: 'entity', header: t('audit.entity'), render: (e) => `${e.entity}:${e.entity_id}` },
          {
            key: 'diff', header: '', render: (e) => (
              <button className="btn" onClick={() => setExpanded(expanded === e.id ? null : e.id)}>
                {expanded === e.id ? '−' : '+'}
              </button>
            ),
          },
        ]}
      />
      {expanded != null && (
        <pre className="card mono">{JSON.stringify(list.items.find((e) => e.id === expanded)?.diff ?? {}, null, 2)}</pre>
      )}
      <CursorPager hasMore={list.hasMore} onMore={list.loadMore} loading={list.isFetching} />
    </main>
  );
}
