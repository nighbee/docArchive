// src/pages/review/WorkScreen.tsx — split scan+fields, zoom/pan CSS, bbox overlay, editors, claim/release/save/approve, 412 dialog, shortcuts, draft (plan §10.2)
// a11y: field quotes are the accessible source (bbox overlays aria-hidden); toasts role=status.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, findEtag } from '../../api/client';
import { ConfidenceBadge, FieldStatusChip } from '../../components/ui/chips';
import { ErrorState, ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Extraction = components['schemas']['Extraction'];
type DocPage = components['schemas']['DocumentPage'];
type TaskT = components['schemas']['ReviewTask'];
type CaseT = components['schemas']['Case'];
type DocT = components['schemas']['Document'];

const UNCERTAIN_BELOW = 0.85; // matches confidenceTone 'success' threshold
const PREFETCH_STALE_MS = 30_000;

function isEmptyValue(v: unknown) {
  return v == null || v === '';
}

function sameValue(a: unknown, b: unknown) {
  return String(a ?? '').trim().toLowerCase() === String(b ?? '').trim().toLowerCase();
}

/** True while the user is typing in a form control (letter shortcuts must not fire). */
function isTypingTarget(t: EventTarget | null) {
  if (!(t instanceof HTMLElement)) return false;
  const tag = t.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || t.isContentEditable;
}

/** Layout-independent letter: physical key (works on the Cyrillic layout), falling back to key. */
function letterOf(e: KeyboardEvent) {
  if (e.code && e.code.startsWith('Key')) return e.code.slice(3);
  return e.key.length === 1 ? e.key.toUpperCase() : '';
}

const BIN_RE = /^\d{12}$/;

function FieldEditor({
  name, value, onChange,
}: {
  name: string; value: unknown; onChange: (v: unknown) => void;
}) {
  const lname = name.toLowerCase();
  if (lname.includes('outcome') || lname.includes('status')) {
    return (
      <select value={String(value ?? '')} onChange={(e) => onChange(e.target.value)} aria-label={name}>
        {['recognized', 'rejected', 'not_considered', 'other'].map((o) => <option key={o} value={o}>{o}</option>)}
      </select>
    );
  }
  if (lname.includes('filed') || lname.includes('date')) {
    const v = typeof value === 'string' ? value.slice(0, 10) : '';
    return <input type="date" value={v} onChange={(e) => onChange(e.target.value)} aria-label={name} />;
  }
  if (lname.includes('bin')) {
    const v = typeof value === 'string' ? value : '';
    return (
      <span>
        <input
          inputMode="numeric"
          pattern="\d{12}"
          maxLength={12}
          value={v}
          onChange={(e) => onChange(e.target.value.replace(/\D/g, '').slice(0, 12))}
          aria-label={name}
          aria-invalid={v !== '' && !BIN_RE.test(v)}
        />
        {v !== '' && !BIN_RE.test(v) && <span className="field-error"> BIN: 12 digits</span>}
      </span>
    );
  }
  return <input value={typeof value === 'string' || typeof value === 'number' ? String(value) : ''} onChange={(e) => onChange(e.target.value)} aria-label={name} />;
}

export default function WorkScreen() {
  const { taskId } = useParams();
  const { t } = useTranslation('review');
  const toasts = useToasts();
  const qc = useQueryClient();
  const navigate = useNavigate();

  const taskQ = useQuery({
    queryKey: ['review-task', taskId],
    queryFn: () => api.get<components['schemas']['ReviewTask']>(`/review-tasks/${taskId}`),
    enabled: !!taskId,
  });
  const task = taskQ.data;

  const extrQ = useQuery({
    queryKey: ['extraction', task?.extraction_id],
    queryFn: () => api.get<Extraction>(`/documents/${task?.document_id}/extraction`),
    enabled: !!task?.document_id,
  });
  const extraction = extrQ.data;

  // W.3: registry (Excel) value, fetched lazily via document -> case; any failure degrades to "no registry data".
  const docQ = useQuery({
    queryKey: ['document', task?.document_id],
    queryFn: () => api.get<DocT>(`/documents/${task?.document_id}`),
    enabled: !!task?.document_id && !!extraction,
    retry: false,
  });
  const caseId = docQ.data?.case_id ?? undefined;
  const caseQ = useQuery({
    queryKey: ['case', caseId],
    queryFn: () => api.get<CaseT>(`/cases/${caseId}`),
    enabled: !!caseId,
    retry: false,
  });
  const registryFields = caseQ.data?.fields;

  // W.2: find the next open task and prefetch its task + extraction + first page while the operator works.
  const nextQ = useQuery({
    queryKey: ['review-next', taskId],
    queryFn: async () => {
      const r = await api.get<{ items: Array<{ id: string }> }>('/review-tasks', { params: { query: { status: 'open' } } });
      return r.items.find((x) => x.id !== taskId)?.id ?? null;
    },
    enabled: !!taskId && !!extraction,
    staleTime: PREFETCH_STALE_MS,
    retry: false,
  });
  const nextId = nextQ.data ?? null;
  useEffect(() => {
    if (!nextId) return;
    let cancelled = false;
    void (async () => {
      try {
        const nt = await qc.fetchQuery({
          queryKey: ['review-task', nextId],
          queryFn: () => api.get<TaskT>(`/review-tasks/${nextId}`),
          staleTime: PREFETCH_STALE_MS,
        });
        if (cancelled) return;
        await Promise.all([
          qc.prefetchQuery({
            queryKey: ['extraction', nt.extraction_id],
            queryFn: () => api.get<Extraction>(`/documents/${nt.document_id}/extraction`),
            staleTime: PREFETCH_STALE_MS,
          }),
          qc.prefetchQuery({
            queryKey: ['page', nt.document_id, 1],
            queryFn: () => api.get<DocPage>(`/documents/${nt.document_id}/pages/1`),
            staleTime: PREFETCH_STALE_MS,
          }),
        ]);
      } catch { /* prefetch is best-effort */ }
    })();
    return () => { cancelled = true; };
  }, [nextId, qc]);

  const [pageNo, setPageNo] = useState(1);
  const pageQ = useQuery({
    queryKey: ['page', task?.document_id, pageNo],
    queryFn: () => api.get<DocPage>(`/documents/${task?.document_id}/pages/${pageNo}`),
    enabled: !!task?.document_id,
  });

  // local field edits + missing_ok + comment; draft autosave to sessionStorage
  const [edits, setEdits] = useState<Record<string, unknown>>({});
  const [missingOk, setMissingOk] = useState<string[]>([]);
  const [comment, setComment] = useState('');
  const [conflictOpen, setConflictOpen] = useState(false);
  const [zoom, setZoom] = useState(1);
  const [activeField, setActiveField] = useState<string | null>(null);

  useEffect(() => {
    if (!taskId) return;
    try {
      const raw = sessionStorage.getItem(`draft:${taskId}`);
      if (raw) {
        const d = JSON.parse(raw) as { edits?: Record<string, unknown>; missingOk?: string[]; comment?: string };
        setEdits(d.edits ?? {});
        setMissingOk(d.missingOk ?? []);
        setComment(d.comment ?? '');
      }
    } catch { /* ignore */ }
  }, [taskId]);

  useEffect(() => {
    if (!taskId) return;
    sessionStorage.setItem(`draft:${taskId}`, JSON.stringify({ edits, missingOk, comment }));
  }, [taskId, edits, missingOk, comment]);

  // keyboard: [ ] pages, Ctrl+Enter approve, S skip, N/P next/prev uncertain field, G jump to source page.
  // Plain letters are ignored while typing; Alt+letter works everywhere; Escape leaves the input.
  const approveRef = useRef<() => void>(() => {});
  const skipRef = useRef<() => void>(() => {});
  const focusUncertainRef = useRef<(dir: 1 | -1) => void>(() => {});
  const jumpRef = useRef<() => void>(() => {});
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      const typing = isTypingTarget(e.target);
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
        e.preventDefault();
        approveRef.current();
        return;
      }
      if (e.key === 'Escape' && typing) {
        (e.target as HTMLElement).blur();
        return;
      }
      if (e.ctrlKey || e.metaKey) return;
      if (!typing && e.key === '[') setPageNo((p) => Math.max(1, p - 1));
      if (!typing && e.key === ']') setPageNo((p) => p + 1);
      if (typing !== e.altKey) return; // typing needs Alt; otherwise Alt must be absent
      const l = letterOf(e);
      if (l === 'S') { e.preventDefault(); skipRef.current(); }
      else if (l === 'N') { e.preventDefault(); focusUncertainRef.current(1); }
      else if (l === 'P') { e.preventDefault(); focusUncertainRef.current(-1); }
      else if (l === 'G') { e.preventDefault(); jumpRef.current(); }
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const missingRequired = useMemo(() => {
    if (!extraction) return [];
    return Object.entries(extraction.fields)
      .filter(([k, f]) => (f.value == null || f.value === '') && !missingOk.includes(k))
      .map(([k]) => k);
  }, [extraction, missingOk]);

  async function claim() {
    if (!taskId) return;
    try {
      const r = await api.post<components['schemas']['ReviewTask']>(`/review-tasks/${taskId}/claim`);
      qc.invalidateQueries({ queryKey: ['review-task', taskId] });
      void r;
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'Claim failed', 'danger');
    }
  }
  async function release() {
    if (!taskId) return;
    await api.post(`/review-tasks/${taskId}/release`);
    qc.invalidateQueries({ queryKey: ['review-task', taskId] });
  }
  async function save() {
    if (!extraction || !taskId) return;
    try {
      const fields: Record<string, { value: unknown }> = {};
      for (const [k, v] of Object.entries(edits)) fields[k] = { value: v };
      const ifMatch = findEtag(`/documents/${task?.document_id}/extraction`);
      const updated = await api.patch<Extraction>(`/extractions/${extraction.id}/fields`, { fields, comment: comment || null }, ifMatch ? { ifMatch } : undefined);
      qc.setQueryData(['extraction', extraction.id], updated);
      toasts.push(t('work.save'), 'success');
    } catch (e) {
      if (e instanceof ApiError && e.status === 412) {
        setConflictOpen(true); // draft preserved in sessionStorage
        await extrQ.refetch();
      } else {
        toasts.push(e instanceof ApiError ? `${e.code}` : 'Save failed', 'danger');
      }
    }
  }
  async function advance() {
    // fresh list (the queue may have changed); data for the likely next task is already prefetched.
    const next = await api.get<{ items: Array<{ id: string }>; next_cursor: string | null }>('/review-tasks', {
      params: { query: { status: 'open' } },
    });
    const nxt = next.items.find((x) => x.id !== taskId);
    navigate(nxt ? `/review/${nxt.id}` : '/review');
  }
  const advanceRef = useRef(advance);
  advanceRef.current = advance;
  const skip = useCallback(async () => {
    if (!taskId) return;
    try {
      await api.post(`/review-tasks/${taskId}/release`);
      qc.invalidateQueries({ queryKey: ['review-task', taskId] });
      await advanceRef.current();
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'Skip failed', 'danger');
    }
  }, [taskId, qc, toasts]);
  useEffect(() => {
    skipRef.current = () => void skip();
  }, [skip]);

  const approve = useCallback(async () => {
    if (!taskId) return;
    if (missingRequired.length > 0) {
      toasts.push('required_fields_missing', 'danger');
      return;
    }
    try {
      await api.post(`/review-tasks/${taskId}/approve`, { missing_ok: missingOk, comment: comment || null });
      sessionStorage.removeItem(`draft:${taskId}`);
      toasts.push(t('work.approved'), 'success');
      await advanceRef.current();
    } catch (e) {
      toasts.push(e instanceof ApiError && e.status === 422 ? 'required_fields_missing' : 'Approve failed', 'danger');
    }
  }, [taskId, missingRequired, missingOk, comment, t, toasts]);
  useEffect(() => {
    approveRef.current = approve;
  }, [approve]);

  const fieldRowsRef = useRef<HTMLElement | null>(null);
  const uncertainNames = useMemo(() => {
    if (!extraction) return [] as string[];
    return Object.entries(extraction.fields)
      .filter(([k, f]) => {
        if (missingOk.includes(k)) return false;
        const cur = edits[k] ?? f.value;
        if (k in edits && !isEmptyValue(cur)) return false; // operator already resolved it
        return isEmptyValue(cur) || f.confidence < UNCERTAIN_BELOW || f.status === 'low_confidence';
      })
      .map(([k]) => k);
  }, [extraction, edits, missingOk]);
  useEffect(() => {
    focusUncertainRef.current = (dir) => {
      if (!extraction || uncertainNames.length === 0) return;
      const all = Object.keys(extraction.fields);
      const start = activeField ? all.indexOf(activeField) : -1;
      const base = start === -1 ? (dir === 1 ? -1 : 0) : start;
      let target: string | undefined;
      for (let i = 1; i <= all.length; i++) {
        const idx = (base + dir * i + all.length * 2) % all.length;
        if (uncertainNames.includes(all[idx]!)) { target = all[idx]; break; }
      }
      if (!target) return;
      const row = fieldRowsRef.current?.querySelector<HTMLElement>(`[data-field="${CSS.escape(target)}"]`);
      row?.querySelector<HTMLElement>('input:not([type=checkbox]), select')?.focus();
      setActiveField(target);
      const src = extraction.fields[target]?.source;
      if (src) setPageNo(src.page_no);
    };
    jumpRef.current = () => {
      const src = activeField ? extraction?.fields[activeField]?.source : undefined;
      if (src) setPageNo(src.page_no);
      const bbox = document.querySelector<HTMLElement>('.scan-view .bbox');
      bbox?.scrollIntoView?.({ block: 'center' });
    };
  }, [extraction, uncertainNames, activeField]);

  if (taskQ.isError) return <main className="page"><ErrorState error={taskQ.error} /></main>;
  if (!task || !extraction) return <main className="page"><div className="skeleton" role="status" /></main>;

  const page = pageQ.data;
  const activeSource = activeField ? extraction.fields[activeField]?.source : undefined;
  const scale = page ? 1 : 1; // image-native coords * rendered ratio handled by % positioning below

  return (
    <main className="page">
      <Link to="/review">{t('queue.title')}</Link>
      <h1>{t('work.title')}</h1>
      <div className="shortcut-hints" role="note" aria-label={t('work.shortcuts.title')} style={{ display: 'flex', flexWrap: 'wrap', gap: 12, fontSize: '0.85em' }}>
        {(['approve', 'skip', 'next', 'prev', 'jump', 'pages'] as const).map((k) => (
          <span key={k}><kbd>{t(`work.shortcuts.${k}.key`)}</kbd> {t(`work.shortcuts.${k}.label`)}</span>
        ))}
        <span>{t('work.shortcuts.typingHint')}</span>
      </div>
      {missingRequired.length > 0 && (
        <div className="banner banner-warn" role="alert">required_fields_missing: {missingRequired.join(', ')}</div>
      )}
      <div className="work">
        <section className="scan-pane" aria-label={t('work.scan')}>
          <div className="toolbar">
            <div className="thumbs" role="tablist" aria-label={t('work.pages')}>
              {[1, 2, 3, 4, 5].map((p) => (
                <button key={p} role="tab" aria-current={pageNo === p} onClick={() => setPageNo(p)}>{p}</button>
              ))}
            </div>
            <button className="btn" onClick={() => setZoom((z) => Math.max(0.5, +(z - 0.25).toFixed(2)))} aria-label={t('work.zoomOut')}>−</button>
            <span className="mono">{Math.round(zoom * 100)}%</span>
            <button className="btn" onClick={() => setZoom((z) => Math.min(3, +(z + 0.25).toFixed(2)))} aria-label={t('work.zoomIn')}>+</button>
          </div>
          <div className="scan-view">
            {page ? (
              <span style={{ position: 'relative', display: 'inline-block' }}>
                {/* spring-less direct transform: 60fps via transform/opacity only */}
                <img
                  src={page.image_url}
                  alt={`page ${pageNo}`}
                  decoding="async"
                  style={{ transform: `scale(${zoom})` }}
                  draggable={false}
                />
                <span aria-hidden="true">
                  {page.lines
                    .filter((l) => !activeSource || activeSource.line_ids.includes(l.id))
                    .map((l) => {
                      const [x, y, w, h] = l.bbox;
                      const rx = page.width ? (x / page.width) * 100 : 0;
                      const ry = page.height ? (y / page.height) * 100 : 0;
                      const rw = page.width ? (w / page.width) * 100 : 0;
                      const rh = page.height ? (h / page.height) * 100 : 0;
                      void scale;
                      return (
                        <span
                          key={l.id}
                          className="bbox"
                          style={{ left: `${rx}%`, top: `${ry}%`, width: `${rw}%`, height: `${rh}%` }}
                        />
                      );
                    })}
                </span>
              </span>
            ) : (
              <div className="skeleton" />
            )}
          </div>
          <details>
            <summary>OCR</summary>
            <ul>
              {(page?.lines ?? []).map((l) => (
                <li key={l.id} style={{ opacity: l.confidence < 0.6 ? 0.75 : 1 }}>
                  <span className="mono">{Math.round(l.confidence * 100)}%</span> {l.text}
                </li>
              ))}
            </ul>
          </details>
        </section>

        <section className="fields-pane" aria-label={t('work.fields')} ref={fieldRowsRef}>
          <div className="toolbar">
            <button className="btn" onClick={claim}>{t('work.claim')}</button>
            <button className="btn" onClick={release}>{t('work.release')}</button>
            <button className="btn btn-primary" onClick={save}>{t('work.save')}</button>
            <button className="btn btn-primary" onClick={approve} disabled={missingRequired.length > 0}>{t('work.approve')}</button>
          </div>
          {Object.entries(extraction.fields).map(([name, f]) => {
            const val = (edits[name] ?? f.value) as unknown;
            const reg = registryFields?.[name]?.value ?? (f as { registry_value?: unknown }).registry_value;
            const discrepancy = !isEmptyValue(reg) && !sameValue(reg, val);
            return (
              <div
                key={name}
                data-field={name}
                data-uncertain={uncertainNames.includes(name) || undefined}
                className="field-row"
                onMouseEnter={() => {
                  setActiveField(name);
                  if (f.source) setPageNo(f.source.page_no);
                }}
                onFocus={() => {
                  setActiveField(name);
                  if (f.source) setPageNo(f.source.page_no);
                }}
              >
                <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
                  <strong>{name}</strong>
                  <ConfidenceBadge value={f.confidence} />
                  <FieldStatusChip status={f.status} />
                </div>
                <FieldEditor name={name} value={val} onChange={(v) => setEdits((e) => ({ ...e, [name]: v }))} />
                {discrepancy && (
                  <div className="registry-diff" role="group" aria-label={t('work.registry.title')} style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
                    <span>{t('work.registry.extracted')}: <strong data-testid={`extracted-${name}`}>{String(val ?? '') || '—'}</strong></span>
                    <span>{t('work.registry.registry')}: <strong data-testid={`registry-${name}`}>{String(reg)}</strong></span>
                    <button className="btn" onClick={() => setEdits((e) => ({ ...e, [name]: reg }))}>{t('work.registry.use')}</button>
                  </div>
                )}
                {f.source && (
                  <button className="btn" onClick={() => setPageNo(f.source!.page_no)}>
                    “{f.source.quote}” → p.{f.source.page_no}
                  </button>
                )}
                <label>
                  <input
                    type="checkbox"
                    checked={missingOk.includes(name)}
                    onChange={(e) =>
                      setMissingOk((m) => (e.target.checked ? [...m, name] : m.filter((x) => x !== name)))
                    }
                  />{' '}
                  {t('work.missingOk')}
                </label>
              </div>
            );
          })}
          <label>{t('work.comment')}<textarea value={comment} onChange={(e) => setComment(e.target.value)} rows={2} /></label>
        </section>
      </div>

      <ConfirmDialog
        open={conflictOpen}
        title={t('work.conflict')}
        body={t('work.conflictHint')}
        confirmLabel="OK"
        onConfirm={() => setConflictOpen(false)}
        onClose={() => setConflictOpen(false)}
      />
    </main>
  );
}
