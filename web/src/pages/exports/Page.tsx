// src/pages/exports/Page.tsx — list + dialog + presigned download (plan §15)
import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../../api/client';
import { DataTable } from '../../components/ui/table';
import { ConfirmDialog, ErrorState } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Export = components['schemas']['Export'] & { format?: string; rows_total?: number };

export default function ExportsPage() {
  const toasts = useToasts();
  const [open, setOpen] = useState(false);
  const [format, setFormat] = useState<'xlsx' | 'csv'>('xlsx');
  const q = useQuery({
    queryKey: ['exports'],
    queryFn: () => api.get<{ items: Export[]; next_cursor: string | null }>(`/exports`),
  });

  async function create() {
    const e = await api.post<Export>(`/exports`, {
      format,
      // filter snapshot inherited from cases page in real flow; empty = all
      include_source_links: false,
    });
    void e;
    toasts.push('Export queued', 'success');
    setOpen(false);
    void q.refetch();
  }

  if (q.isError) return <main className="page"><ErrorState error={q.error} /></main>;

  return (
    <main className="page">
      <h1>Exports</h1>
      <div className="toolbar">
        <button className="btn btn-primary" onClick={() => setOpen(true)}>New export</button>
      </div>
      <DataTable<Export & { id: string }>
        rows={(q.data?.items ?? []).map((e, i) => ({ ...e, id: e.id ?? String(i) }))}
        columns={[
          { key: 'id', header: 'ID', render: (e) => e.id },
          { key: 'status', header: 'Status', render: (e) => e.status },
          { key: 'rows', header: 'Rows', render: (e) => e.rows ?? e.rows_total ?? '—' },
          {
            key: 'dl', header: '', render: (e) =>
              e.download_url ? (
                <a
                  className="btn"
                  href={e.download_url}
                  download={`reestr-${new Date().toISOString().slice(0, 10)}.${format}`}
                >
                  Download
                </a>
              ) : <span className="muted">{e.status}</span>,
          },
        ]}
      />
      <ConfirmDialog
        open={open}
        title="New export"
        body="xlsx/csv · UTF-8 with BOM for Excel · columns default all"
        confirmLabel="Create"
        onConfirm={create}
        onClose={() => setOpen(false)}
      />
      {open && (
        <div className="toolbar">
          <label><input type="radio" checked={format === 'xlsx'} onChange={() => setFormat('xlsx')} /> xlsx</label>
          <label><input type="radio" checked={format === 'csv'} onChange={() => setFormat('csv')} /> csv</label>
        </div>
      )}
    </main>
  );
}
