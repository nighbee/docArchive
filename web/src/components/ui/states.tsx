// src/components/ui/states.tsx — EmptyState, ErrorState (request-id copy), ConfirmDialog (native dialog), Drawer
import { useEffect, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../api/client';

export function EmptyState({ title, hint, action }: { title: string; hint?: string; action?: ReactNode }) {
  return (
    <section className="card" aria-label={title}>
      <h2>{title}</h2>
      {hint && <p className="muted">{hint}</p>}
      {action}
    </section>
  );
}

export function ErrorState({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  const { t } = useTranslation('common');
  const requestId =
    error instanceof ApiError ? error.requestId : (error as { requestId?: string })?.requestId;
  const message =
    error instanceof ApiError
      ? `${t(`errors.${error.code}`, { defaultValue: t(`errors.${error.code.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())}`, error.detail ?? error.message) })}`
      : t('errors.requestFailed');
  return (
    <div className="banner banner-danger" role="alert">
      <p>{message}</p>
      {requestId && (
        <p>
          <span className="mono">request-id: {requestId}</span>{' '}
          <button
            className="btn"
            onClick={() => navigator.clipboard?.writeText(requestId)}
          >
            {t('common.copy')}
          </button>
        </p>
      )}
      {onRetry && (
        <button className="btn" onClick={onRetry}>
          {t('common.retry')}
        </button>
      )}
    </div>
  );
}

export function ConfirmDialog({
  open,
  title,
  body,
  confirmLabel,
  onConfirm,
  onClose,
  danger,
}: {
  open: boolean;
  title: string;
  body?: string;
  confirmLabel: string;
  onConfirm: () => void;
  onClose: () => void;
  danger?: boolean;
}) {
  const { t } = useTranslation('common');
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (open && !el.open) el.showModal();
    if (!open && el.open) el.close();
  }, [open ]);
  return (
    <dialog ref={ref} className="confirm" aria-labelledby="confirm-title" onClose={onClose}>
      <h2 id="confirm-title">{title}</h2>
      {body && <p className="muted">{body}</p>}
      <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
        <button className="btn" onClick={onClose}>{t('common.cancel')}</button>
        <button className={danger ? 'btn btn-danger' : 'btn btn-primary'} onClick={onConfirm}>
          {confirmLabel}
        </button>
      </div>
    </dialog>
  );
}

export function Drawer({
  open,
  title,
  onClose,
  children,
}: {
  open: boolean;
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation('common');
  if (!open) return null;
  return (
    <div role="dialog" aria-modal="true" aria-label={title} className="card" style={{ position: 'fixed', right: 16, top: 64, width: 380, zIndex: 50 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <h2>{title}</h2>
        <button className="btn" onClick={onClose} aria-label={t('common.close')}>×</button>
      </div>
      {children}
    </div>
  );
}
