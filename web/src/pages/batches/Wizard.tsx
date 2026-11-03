// src/pages/batches/Wizard.tsx — 3 steps: meta / files / review+upload (plan §9.2)
import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { api } from '../../api/client';
import { useUpload, validateFile } from '../../hooks/useUpload';
import { useToasts } from '../../components/ui/Toasts';
import type { components } from '../../api/schema';

type Batch = components['schemas']['Batch'];

export default function BatchWizard() {
  const { t } = useTranslation('common');
  const navigate = useNavigate();
  const toasts = useToasts();
  const [step, setStep] = useState(0);
  const [name, setName] = useState('');
  const [grouping, setGrouping] = useState<'one_file_one_doc' | 'by_folder'>('one_file_one_doc');
  const [batch, setBatch] = useState<Batch | null>(null);
  const [busy, setBusy] = useState(false);
  const up = useUpload(batch?.id ?? null);

  async function createBatch() {
    setBusy(true);
    try {
      const b = await api.post<Batch>('/batches', { name, grouping });
      setBatch(b);
      setStep(1);
    } catch (e) {
      toasts.push(t('errors.requestFailed'), 'danger');
    } finally {
      setBusy(false);
    }
  }

  async function finish() {
    setBusy(true);
    try {
      const res = await up.run();
      toasts.push(`OK: ${res.documents_created}`, 'success');
      if (batch) navigate(`/batches/${batch.id}`);
    } catch {
      toasts.push(t('errors.requestFailed'), 'danger');
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="page">
      <h1>{t('nav.batches')} — {t('common.create')}</h1>
      <ol>
        <li aria-current={step === 0}>{'1. Meta'}</li>
        <li aria-current={step === 1}>{'2. Files'}</li>
        <li aria-current={step === 2}>{'3. Review'}</li>
      </ol>

      {step === 0 && (
        <section className="card">
          <label htmlFor="bname">Name (≤200)</label>
          <input id="bname" value={name} maxLength={200} onChange={(e) => setName(e.target.value)} required />
          <fieldset>
            <legend>Grouping</legend>
            <label><input type="radio" name="grouping" checked={grouping === 'one_file_one_doc'} onChange={() => setGrouping('one_file_one_doc')} /> one_file_one_doc</label>
            <label><input type="radio" name="grouping" checked={grouping === 'by_folder'} onChange={() => setGrouping('by_folder')} /> by_folder — e.g. 1245-21/</label>
          </fieldset>
          <p className="muted">ZIP: backend groups by folder; unpack client-side if backend lacks ZIP (confirm B2).</p>
          <button className="btn btn-primary" disabled={!name.trim() || busy} onClick={createBatch}>{t('common.create')}</button>
        </section>
      )}

      {step === 1 && (
        <section className="card">
          <h2>Files</h2>
          <input
            type="file"
            multiple
            accept="application/pdf,image/jpeg,image/png,image/tiff"
            // @ts-expect-error webkitdirectory is non-standard but used for by_folder
            webkitdirectory={grouping === 'by_folder' ? '' : undefined}
            onChange={(e) => e.target.files && up.addFiles([...e.target.files])}
            aria-label="files"
          />
          <ul>
            {up.entries.map((e) => {
              const err = validateFile(e.file);
              return (
                <li key={e.clientRef}>
                  {e.file.name} · {(e.file.size / 1024 / 1024).toFixed(1)} MB · {e.status}
                  {err && <span className="field-error"> {err}</span>}
                  {e.status === 'uploading' && (
                    <span className="progress" role="progressbar" aria-valuenow={Math.round(e.progress * 100)} aria-valuemin={0} aria-valuemax={100}>
                      <span style={{ width: `${Math.round(e.progress * 100)}%` }} />
                    </span>
                  )}
                  {e.status === 'duplicate' && <span className="chip">duplicate → {e.duplicateOf}</span>}
                </li>
              );
            })}
          </ul>
          <div style={{ display: 'flex', gap: 8 }}>
            <button className="btn" onClick={() => setStep(0)}>{t('common.back')}</button>
            <button className="btn btn-primary" disabled={up.entries.length === 0} onClick={() => setStep(2)}>{t('common.apply')}</button>
          </div>
        </section>
      )}

      {step === 2 && (
        <section className="card">
          <h2>Review + upload</h2>
          <p className="muted">{up.entries.length} files · presigned PUT with sha256 · dedup shown above</p>
          <div style={{ display: 'flex', gap: 8 }}>
            <button className="btn" onClick={() => setStep(1)}>{t('common.back')}</button>
            <button className="btn btn-primary" disabled={busy} onClick={finish}>
              {busy ? t('common.loading') : 'Upload + close batch'}
            </button>
          </div>
        </section>
      )}
    </main>
  );
}
