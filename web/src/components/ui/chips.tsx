// src/components/ui/chips.tsx — ConfidenceBadge, FieldStatusChip, DocTypeChip, OutcomeChip, StatusDot
// a11y: color never sole signal — text label always present.
import { useTranslation } from 'react-i18next';
import type { components } from '../../api/schema';

type Conf = number | null | undefined;

export function confidenceTone(v: Conf): 'success' | 'warn' | 'danger' {
  if (v == null) return 'warn';
  if (v >= 0.85) return 'success';
  if (v >= 0.6) return 'warn';
  return 'danger';
}

/** Confidence with number + label (screen-reader friendly). */
export function ConfidenceBadge({ value }: { value: Conf }) {
  const { t } = useTranslation('common');
  const tone = confidenceTone(value);
  const pct = value == null ? '—' : `${Math.round(value * 100)}%`;
  return (
    <span className="chip conf" data-tone={tone} title={t('confidence.hint')}>
      {pct} · {t(`confidence.${tone}`)}
    </span>
  );
}

type FieldStatus = components['schemas']['FieldStatus'];
export function FieldStatusChip({ status }: { status: FieldStatus }) {
  const { t } = useTranslation('review');
  const tone = status === 'corrected' || status === 'confirmed' ? 'success' : status === 'missing' ? 'danger' : status === 'low_confidence' ? 'warn' : 'accent';
  return <span className="chip" data-tone={tone}>{t(`fieldStatus.${status}`)}</span>;
}

export function DocTypeChip({ type }: { type: string }) {
  const { t } = useTranslation('common');
  return <span className="chip" data-tone="accent">{t(`docType.${type}`, type)}</span>;
}

export function OutcomeChip({ outcome }: { outcome: string }) {
  const { t } = useTranslation('cases');
  const tone = outcome === 'recognized' ? 'success' : outcome === 'rejected' ? 'danger' : 'warn';
  return <span className="chip" data-tone={tone}>{t(`outcome.${outcome}`, outcome)}</span>;
}

const STATUS_COLORS: Record<string, string> = {
  uploaded: '#5B6470',
  ocr_done: '#0B5FFF',
  classified: '#0B5FFF',
  extracted: '#0B5FFF',
  in_review: '#B7791F',
  approved: '#12805C',
  indexed: '#12805C',
  failed: '#C4320A',
  open: '#B7791F',
  processing: '#0B5FFF',
  completed: '#12805C',
  completed_with_errors: '#B7791F',
};

export function StatusDot({ status, label }: { status: string; label?: string }) {
  const { t } = useTranslation('common');
  const text = label ?? t(`status.${status}`, status);
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
      <span className="dot" style={{ background: STATUS_COLORS[status] ?? '#5B6470' }} aria-hidden="true" />
      <span>{text}</span>
    </span>
  );
}
