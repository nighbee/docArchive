// src/pages/review/Queue.tsx — Open/Mine/Done tabs, confidence sort, counts, Claim next (plan §10.1)
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../api/client';
import { useAuth } from '../../hooks/useAuth';
import { DataTable, CursorPager, FilterBar } from '../../components/ui/table';
import { ConfidenceBadge, StatusDot } from '../../components/ui/chips';
import { EmptyState, ErrorState } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Task = components['schemas']['ReviewTask'] & { document_title?: string; case_number?: string };

export default function ReviewQueue() {
  const { t } = useTranslation('review');
  const { user } = useAuth();
  const toasts = useToasts();
  const qc = useQueryClient();
  const [tab, setTab] = useState<'open' | 'claimed' | 'done'>('open');
  const [cursor, setCursor] = useState<string | undefined>(undefined);

  const q = useQuery({
    queryKey: ['review', tab, cursor],
    queryFn: () =>
      api.get<{ items: Task[]; next_cursor: string | null; counts?: { open: number; claimed: number } }>(
        '/review-tasks',
        { params: { query: { status: tab, assignee: tab === 'claimed' ? 'me' : undefined } } },
      ),
  });

  const claim = useMutation({
    mutationFn: (taskId: string) => api.post<Task>(`/review-tasks/${taskId}/claim`),
    onMutate: async (taskId) => {
      // optimistic: assignee=me, rollback on 409
      await qc.cancelQueries({ queryKey: ['review'] });
      const prev = qc.getQueryData(['review', tab, cursor]);
      qc.setQueryData(['review', tab, cursor], (old: { items: Task[] } | undefined) =>
        old ? { ...old, items: old.items.map((r) => (r.id === taskId ? { ...r, status: 'claimed' as const, assignee_id: user?.id ?? 'me' } : r)) } : old,
      );
      return { prev };
    },
    onError: (e, _v, ctx) => {
      if (ctx?.prev) qc.setQueryData(['review', tab, cursor], ctx.prev);
      toasts.push(e instanceof ApiError && e.code === 'task_already_claimed' ? t('queue.claimed') : 'Claim failed', 'danger');
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ['review'] }),
  });

  async function claimNext() {
    const first = [...(q.data?.items ?? [])].sort((a, b) => a.overall_confidence - b.overall_confidence)[0];
    if (first) claim.mutate(first.id);
  }

  if (q.isError) return <main className="page"><ErrorState error={q.error} onRetry={() => q.refetch()} /></main>;

  const sorted = [...(q.data?.items ?? [])].sort((a, b) => a.overall_confidence - b.overall_confidence);

  return (
    <main className="page">
      <h1>{t('queue.title')}</h1>
      <p className="muted" aria-live="polite">
        open {q.data?.counts?.open ?? '—'} · claimed {q.data?.counts?.claimed ?? '—'}
      </p>
      <FilterBar>
        <div role="tablist" aria-label={t('queue.title')}>
          {(['open', 'claimed', 'done'] as const).map((s) => (
            <button key={s} role="tab" aria-selected={tab === s} className="btn" onClick={() => { setTab(s); setCursor(undefined); }}>
              {t(`queue.${s === 'claimed' ? 'mine' : s}`)}
            </button>
          ))}
        </div>
        <button className="btn btn-primary" onClick={claimNext} disabled={!sorted.length || claim.isPending}>
          {t('queue.claimNext')}
        </button>
      </FilterBar>

      {q.isLoading ? (
        <div className="skeleton" role="status" />
      ) : sorted.length === 0 ? (
        <EmptyState title={t('queue.empty')} />
      ) : (
        <>
          <DataTable<Task>
            rows={sorted}
            columns={[
              { key: 'id', header: 'Task', render: (r) => <Link to={`/review/${r.id}`}>{r.id.slice(0, 8)}</Link> },
              { key: 'conf', header: 'Conf', render: (r) => <ConfidenceBadge value={r.overall_confidence} /> },
              { key: 'reasons', header: 'Reasons', render: (r) => (r.reasons ?? []).join(', ') },
              { key: 'status', header: 'Status', render: (r) => <StatusDot status={r.status} /> },
              {
                key: 'act', header: '', render: (r) =>
                  r.status === 'open'
                    ? <button className="btn" onClick={() => claim.mutate(r.id)}>Claim</button>
                    : <Link className="btn" to={`/review/${r.id}`}>Open</Link>,
              },
            ]}
          />
          <CursorPager hasMore={!!q.data?.next_cursor} onMore={() => setCursor(q.data?.next_cursor ?? undefined)} />
        </>
      )}
    </main>
  );
}
