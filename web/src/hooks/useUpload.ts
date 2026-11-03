// src/hooks/useUpload.ts — sha256 via crypto.subtle + chunked requestUploads (≤500/call) + PUT + complete
import { useState } from 'react';
import { api } from '../api/client';
import type { components } from '../api/schema';

export type UploadEntry = {
  clientRef: string;
  file: File;
  sha256?: string;
  status: 'pending' | 'hashing' | 'ticket' | 'uploading' | 'done' | 'duplicate' | 'error';
  progress: number;
  uploadId?: string;
  putUrl?: string;
  duplicateOf?: string | null;
  error?: string;
};

const ALLOW = ['application/pdf', 'image/jpeg', 'image/png', 'image/tiff'];
const MAX_SIZE = 200 * 1024 * 1024;

export async function sha256Hex(file: File): Promise<string> {
  const buf = await file.arrayBuffer();
  const digest = await crypto.subtle.digest('SHA-256', buf);
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

export function validateFile(file: File): string | null {
  if (file.size > MAX_SIZE) return 'too_large';
  if (!ALLOW.includes(file.type)) return 'bad_type';
  return null;
}

export function useUpload(batchId: string | null) {
  const [entries, setEntries] = useState<UploadEntry[]>([]);
  const patch = (ref: string, p: Partial<UploadEntry>) =>
    setEntries((es) => es.map((e) => (e.clientRef === ref ? { ...e, ...p } : e)));

  function addFiles(files: File[]) {
    const news: UploadEntry[] = files.map((file, i) => ({
      clientRef: `${Date.now()}-${i}-${file.name}`,
      file,
      status: 'pending',
      progress: 0,
    }));
    setEntries((es) => [...es, ...news]);
  }

  function clear() {
    setEntries([]);
  }

  async function run() {
    if (!batchId) return { accepted: 0, documents_created: 0 };
    // 1) hash
    for (const e of entries) {
      if (e.status !== 'pending') continue;
      patch(e.clientRef, { status: 'hashing' });
      const err = validateFile(e.file);
      if (err) {
        patch(e.clientRef, { status: 'error', error: err });
        continue;
      }
      try {
        const sha256 = await sha256Hex(e.file);
        patch(e.clientRef, { status: 'ticket', sha256 });
      } catch {
        patch(e.clientRef, { status: 'error', error: 'hash_failed' });
      }
    }
    // need fresh snapshot
    // 2) request tickets chunked ≤500
    const snapshot = await currentEntries();
    const ready = snapshot.filter((e) => e.status === 'ticket' && e.sha256);
    const tickets: components['schemas']['UploadTicket'][] = [];
    for (let i = 0; i < ready.length; i += 500) {
      const chunk = ready.slice(i, i + 500);
      const res = await api.post<{ uploads: components['schemas']['UploadTicket'][] }>(
        `/batches/${batchId}/uploads`,
        {
          files: chunk.map((e) => ({
            client_ref: e.clientRef,
            filename: e.file.name,
            size: e.file.size,
            content_type: e.file.type,
            sha256: e.sha256 as string,
          })),
        },
      );
      tickets.push(...res.uploads);
    }
    // 3) PUT each file (skip duplicates)
    const completedIds: string[] = [];
    for (const t of tickets) {
      const entry = ready.find((e) => e.clientRef === t.client_ref) ?? ready[0];
      if (!entry) continue;
      if (t.duplicate_of) {
        patch(entry.clientRef, { status: 'duplicate', duplicateOf: t.duplicate_of, progress: 1 });
        continue;
      }
      patch(entry.clientRef, { status: 'uploading', uploadId: t.upload_id, putUrl: t.url });
      try {
        await putWithProgress(t.url, entry.file, entry.file.type, (p) =>
          patch(entry.clientRef, { progress: p }),
        );
        patch(entry.clientRef, { status: 'done', progress: 1 });
        completedIds.push(t.upload_id);
      } catch {
        patch(entry.clientRef, { status: 'error', error: 'put_failed' });
      }
    }
    // 4) complete (failed-only retry: only successful PUT ids are sent)
    const done = await api.post<components['schemas']['UploadCompleteResponse']>(
      `/batches/${batchId}/uploads/complete`,
      { upload_ids: completedIds, close_batch: true },
    );
    return { accepted: done.accepted ?? completedIds.length, documents_created: done.documents_created ?? 0 };
  }

  async function currentEntries(): Promise<UploadEntry[]> {
    // read latest via functional set hack
    let out: UploadEntry[] = [];
    setEntries((es) => {
      out = es;
      return es;
    });
    await Promise.resolve();
    // fallback: recompute sha for pendings handled above; here just return state copy
    return out.length ? out : entries;
  }

  return { entries, addFiles, clear, run };
}

function putWithProgress(
  url: string,
  file: File,
  contentType: string,
  onProgress: (p: number) => void,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('PUT', url);
    xhr.setRequestHeader('Content-Type', contentType);
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable) onProgress(ev.loaded / ev.total);
    };
    xhr.onload = () => (xhr.status >= 200 && xhr.status < 300 ? resolve() : reject(new Error(`PUT ${xhr.status}`)));
    xhr.onerror = () => reject(new Error('PUT network'));
    xhr.send(file);
  });
}
