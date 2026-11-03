// src/pages/search/Page.tsx — scope tabs, highlight sanitize (em-only), page-hit deep link with hl (plan §13)
// Security: never dangerouslySetInnerHTML with raw API HTML — allow <em> only.
import { useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { api } from '../../api/client';
import { FilterBar } from '../../components/ui/table';
import { useDebouncedValue } from '../../hooks/useDebouncedValue';
import type { components } from '../../api/schema';

type Hit = components['schemas']['SearchHit'];

function sanitizeHighlight(html: string): string {
  // allow <em> only: escape everything, then restore em tags
  const esc = html.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  return esc.replace(/&lt;em&gt;/g, '<em>').replace(/&lt;\/em&gt;/g, '</em>');
}

export default function SearchPage() {
  const { t } = useTranslation('common');
  const [params, setParams] = useSearchParams();
  const [q, setQ] = useState(params.get('q') ?? '');
  const [scope, setScope] = useState(params.get('scope') ?? 'all');
  const debounced = useDebouncedValue(q);

  const query = useQuery({
    queryKey: ['search', debounced, scope],
    queryFn: () =>
      api.get<{ items: Hit[]; next_cursor: string | null }>(`/search`, {
        params: { query: { q: debounced, scope } },
      }),
    enabled: debounced.length >= 2,
  });

  return (
    <main className="page">
      <h1>{t('nav.search')}</h1>
      <FilterBar>
        <input
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setParams((p) => {
              p.set('q', e.target.value);
              p.set('scope', scope);
              return p;
            });
          }}
          placeholder='quote "phrase" · morphology automatic'
          aria-label={t('common.search')}
        />
        <div role="tablist" aria-label="scope">
          {['all', 'cases', 'pages'].map((s) => (
            <button key={s} role="tab" aria-selected={scope === s} className="btn" onClick={() => setScope(s)}>{s}</button>
          ))}
        </div>
      </FilterBar>
      {debounced.length < 2 ? (
        <p className="muted">min 2 chars</p>
      ) : query.isLoading ? (
        <div className="skeleton" role="status" />
      ) : (query.data?.items.length ?? 0) === 0 ? (
        <p className="muted">No results — try removing quotes / check KZ spelling / widen dates.</p>
      ) : (
        <ul>
          {(query.data?.items ?? []).map((h, i) => (
            <li key={i}>
              {h.type === 'case' ? (
                <Link to={h.case_id ? `/cases/${h.case_id}` : '#'}>
                  <span dangerouslySetInnerHTML={{ __html: sanitizeHighlight(h.highlight) }} />
                </Link>
              ) : (
                <Link to={h.document_id ? `/documents/${h.document_id}?hl=${encodeURIComponent(debounced)}` : '#'}>
                  p.{h.page_no} <span dangerouslySetInnerHTML={{ __html: sanitizeHighlight(h.highlight) }} />
                </Link>
              )}
            </li>
          ))}
        </ul>
      )}
    </main>
  );
}
