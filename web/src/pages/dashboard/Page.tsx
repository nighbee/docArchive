// src/pages/dashboard/Page.tsx — period picker, KPI, SVG trend, pipeline card, print CSS (plan §14)
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { api } from '../../api/client';
import { ErrorState } from '../../components/ui/states';
import type { components } from '../../api/schema';

type Stats = components['schemas']['StatsSummary'];

export default function DashboardPage() {
  const [from, setFrom] = useState('2024-01-01');
  const [to, setTo] = useState('2024-12-31');
  const [groupBy, setGroupBy] = useState('month');
  const q = useQuery({
    queryKey: ['stats', from, to, groupBy],
    queryFn: () => api.get<Stats>(`/stats/summary`, { params: { query: { filed_from: from, filed_to: to, group_by: groupBy } } }),
    staleTime: 30_000,
  });

  if (q.isError) return <main className="page"><ErrorState error={q.error} /></main>;
  const s = q.data;
  const totals = s?.totals ?? {};
  const series = (s?.by_period ?? []).map((p) => Number((p as Record<string, unknown>)['total'] ?? (p as Record<string, unknown>)['count'] ?? 0));
  const max = Math.max(1, ...series);

  return (
    <main className="page">
      <h1>Dashboard</h1>
      <div className="toolbar">
        <input type="date" value={from} onChange={(e) => setFrom(e.target.value)} aria-label="from" />
        <input type="date" value={to} onChange={(e) => setTo(e.target.value)} aria-label="to" />
        <select value={groupBy} onChange={(e) => setGroupBy(e.target.value)} aria-label="group_by">
          <option value="month">month</option>
          <option value="quarter">quarter</option>
          <option value="year">year</option>
        </select>
      </div>
      {!s ? (
        <div className="skeleton" role="status" />
      ) : (
        <>
          <div className="cards">
            {Object.entries(totals).map(([k, v]) => (
              <div key={k} className="card"><strong className="mono">{v}</strong><div className="muted">{k}</div></div>
            ))}
          </div>
          <section className="card">
            <h2>Trend</h2>
            {/* lightweight SVG bars — saves ~40KB vs chart lib (plan line 77) */}
            <svg viewBox={`0 0 ${Math.max(series.length * 24, 120)} 120`} width="100%" height="120" role="img" aria-label="trend">
              {series.map((v, i) => {
                const h = Math.round((v / max) * 100);
                return <rect key={i} x={i * 24 + 4} y={120 - h} width={16} height={h} fill="#0B5FFF" />;
              })}
            </svg>
          </section>
          <section className="card">
            <h2>Top counterparties</h2>
            <ul>{(s.top_counterparties ?? []).map((r) => <li key={r.name}>{r.name} — {r.cases}</li>)}</ul>
            <h2>Top circumstances</h2>
            <ul>{(s.top_circumstances ?? []).map((r) => <li key={r.circumstance}>{r.circumstance} — {r.cases}</li>)}</ul>
          </section>
          <section className="card">
            <h2>Pipeline</h2>
            <p>in_review: {(s.pipeline ?? {})['in_review'] ?? 0} <Link to="/review">queue</Link></p>
            <p>failed: {(s.pipeline ?? {})['failed'] ?? 0} <Link to="/batches">batches</Link></p>
          </section>
        </>
      )}
    </main>
  );
}
