// src/pages/admin/Keys.tsx — create (secret once + copy/download) + revoke confirm (plan §16.2)
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { api, ApiError } from '../../api/client';
import { ConfirmDialog } from '../../components/ui/states';
import { useToasts } from '../../components/ui/Toasts';

export default function KeysPage() {
  const { t } = useTranslation('admin');
  const toasts = useToasts();
  const [name, setName] = useState('');
  const [secret, setSecret] = useState<string | null>(null);
  const [revokeId, setRevokeId] = useState<string | null>(null);
  const [keyId, setKeyId] = useState('');

  async function create() {
    try {
      const res = await api.post<{ id: string; key: string }>(`/api-keys`, { name, scopes: ['cases:read'] });
      setSecret(res.key);
    } catch (e) {
      toasts.push(e instanceof ApiError ? e.code : 'failed', 'danger');
    }
  }

  return (
    <main className="page">
      <h1>{t('keys.title')}</h1>
      <section className="card">
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="name" aria-label="name" />
        <button className="btn btn-primary" disabled={!name.trim()} onClick={create}>{t('keys.create')}</button>
        {secret && (
          <div className="banner banner-warn" role="alert">
            {t('keys.once')}: <code className="mono">{secret}</code>{' '}
            <button className="btn" onClick={() => navigator.clipboard?.writeText(secret)}>Copy</button>
          </div>
        )}
      </section>
      <section className="card">
        <h2>{t('keys.revoke')}</h2>
        <input value={keyId} onChange={(e) => setKeyId(e.target.value)} placeholder="key id" aria-label="key id" />
        <button className="btn btn-danger" disabled={!keyId} onClick={() => setRevokeId(keyId)}>{t('keys.revoke')}</button>
      </section>
      <ConfirmDialog
        open={!!revokeId}
        title={t('keys.revoke')}
        danger
        confirmLabel={t('keys.revoke')}
        onConfirm={async () => {
          await api.del(`/api-keys/${revokeId}`);
          toasts.push('revoked', 'success');
          setRevokeId(null);
          setKeyId('');
        }}
        onClose={() => setRevokeId(null)}
      />
    </main>
  );
}
