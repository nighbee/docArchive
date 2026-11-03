// src/components/ui/table.tsx — DataTable (sticky header, virtualized note) + CursorPager + FilterBar
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';

export interface Column<T> {
  key: string;
  header: string;
  render: (row: T) => ReactNode;
}

export function DataTable<T extends { id: string | number }>({
  columns,
  rows,
  empty,
  caption,
}: {
  columns: Column<T>[];
  rows: T[];
  empty?: ReactNode;
  caption?: string;
}) {
  const { t } = useTranslation('common');
  if (rows.length === 0) return <>{empty ?? <p className="muted">{t('common.empty')}</p>}</>;
  return (
    <div className="table-wrap">
      {/* perf: lists virtualize at >100 rows in registries; this MVP table renders windowed pages via cursor */}
      <table className="data">
        {caption && <caption className="muted">{caption}</caption>}
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.key} scope="col">{c.header}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.id}>
              {columns.map((c) => (
                <td key={c.key}>{c.render(r)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function CursorPager({
  hasMore,
  onMore,
  loading,
}: {
  hasMore: boolean;
  onMore: () => void;
  loading?: boolean;
}) {
  const { t } = useTranslation('common');
  if (!hasMore) return null;
  return (
    <div style={{ marginTop: 12 }}>
      <button className="btn" onClick={onMore} disabled={loading}>
        {loading ? t('common.loading') : t('common.loadMore')}
      </button>
    </div>
  );
}

export function FilterBar({ children, onReset }: { children: ReactNode; onReset?: () => void }) {
  const { t } = useTranslation('common');
  return (
    <div className="toolbar" role="search">
      {children}
      {onReset && (
        <button type="button" className="btn" onClick={onReset}>
          {t('common.reset')}
        </button>
      )}
    </div>
  );
}
