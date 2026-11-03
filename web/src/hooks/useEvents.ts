// src/hooks/useEvents.ts — SSE via ticket flow (plan §17): POST /events/ticket -> EventSource(?ticket=) + backoff + routing
import { useEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { api } from '../api/client';
import { useToasts } from '../components/ui/Toasts';

export type SseStatus = 'connected' | 'connecting' | 'paused' | 'offline';

export function useOnline(): boolean {
  const [online, setOnline] = useState(typeof navigator === 'undefined' ? true : navigator.onLine);
  useEffect(() => {
    const on = () => setOnline(true);
    const off = () => setOnline(false);
    window.addEventListener('online', on);
    window.addEventListener('offline', off);
    return () => {
      window.removeEventListener('online', on);
      window.removeEventListener('offline', off);
    };
  }, []);
  return online;
}

/** Subscribes to SSE; routes events to query invalidation + toasts. */
export function useEvents(): SseStatus {
  const qc = useQueryClient();
  const toasts = useToasts();
  const [status, setStatus] = useState<SseStatus>('connecting');
  const lastId = useRef<string | null>(sessionStorage.getItem('sse-last-id'));
  const backoff = useRef(1000);

  useEffect(() => {
    let es: EventSource | null = null;
    let cancelled = false;
    async function connect() {
      if (cancelled) return;
      if (!navigator.onLine) {
        setStatus('offline');
        setTimeout(connect, 3000);
        return;
      }
      setStatus('connecting');
      try {
        const ticket = await api.post<{ ticket: string }>('/events/ticket');
        const base = (import.meta.env.VITE_API_BASE_URL as string | undefined) ?? '/api/v1';
        const sseBase = base.replace(/\/api\/v1\/?$/, '');
        const url = `${sseBase}/api/v1/events?ticket=${encodeURIComponent(ticket.ticket)}`;
        es = new EventSource(url);
        es.onopen = () => {
          backoff.current = 1000;
          setStatus('connected');
        };
        const route = (type: string) => {
          if (type === 'document.status_changed') qc.invalidateQueries({ queryKey: ['documents'] });
          if (type === 'review_task.created') {
            qc.invalidateQueries({ queryKey: ['review'] });
            qc.invalidateQueries({ queryKey: ['review-counts'] });
          }
          if (type === 'case.indexed') qc.invalidateQueries({ queryKey: ['cases'] });
          if (type === 'batch.completed') {
            qc.invalidateQueries({ queryKey: ['batches'] });
            toasts.push('Batch completed', 'success');
          }
          if (type === 'export.ready') {
            qc.invalidateQueries({ queryKey: ['exports'] });
            toasts.push('Export ready', 'success');
          }
          if (type === 'batch.progress') qc.invalidateQueries({ queryKey: ['batches'] });
        };
        es.onmessage = (ev) => {
          if (ev.lastEventId) {
            lastId.current = ev.lastEventId;
            sessionStorage.setItem('sse-last-id', ev.lastEventId);
          }
          try {
            const data = JSON.parse(ev.data as string) as { type?: string };
            if (data.type) route(data.type);
          } catch {
            /* ignore */
          }
        };
        const all = ['document.status_changed', 'review_task.created', 'case.indexed', 'batch.completed', 'export.ready', 'batch.progress'];
        for (const t of all) {
          es.addEventListener(t, (() => {
            const type = t;
            return () => route(type);
          })());
        }
        es.onerror = () => {
          es?.close();
          setStatus('paused');
          const wait = Math.min(backoff.current, 30_000);
          backoff.current = Math.min(backoff.current * 2, 30_000);
          setTimeout(connect, wait);
        };
      } catch {
        setStatus('paused');
        const wait = Math.min(backoff.current, 30_000);
        backoff.current = Math.min(backoff.current * 2, 30_000);
        setTimeout(connect, wait);
      }
    }
    void connect();
    // missed-events catch-up: refetch active lists on reconnect handled by invalidation above
    return () => {
      cancelled = true;
      es?.close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return status;
}
