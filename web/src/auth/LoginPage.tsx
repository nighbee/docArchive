// src/auth/LoginPage.tsx
// Assumptions: RHF + zod; 423 lockout countdown, caps-lock hint, provider select.
import { useEffect, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { zodResolver } from '@hookform/resolvers/zod';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import { useAuth, defaultRouteFor } from './context';
import { ApiError } from '../api/client';

const schema = z.object({
  login: z.string().min(1),
  password: z.string().min(1),
  provider: z.enum(['local', 'ldap']),
});
type Form = z.infer<typeof schema>;

export default function LoginPage() {
  const { t } = useTranslation('common');
  const auth = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const [capsOn, setCapsOn] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);
  const [lockoutUntil, setLockoutUntil] = useState<number | null>(null);
  const [now, setNow] = useState(Date.now());

  const { register, handleSubmit, formState } = useForm<Form>({
    resolver: zodResolver(schema),
    defaultValues: { login: '', password: '', provider: 'local' },
  });

  useEffect(() => {
    if (lockoutUntil == null) return;
    const id = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(id);
  }, [lockoutUntil]);

  const locked = lockoutUntil != null && now < lockoutUntil;
  const lockSecs = lockoutUntil != null ? Math.max(0, Math.ceil((lockoutUntil - now) / 1000)) : 0;

  async function onSubmit(values: Form) {
    setServerError(null);
    try {
      const me = await auth.login(values.login, values.password, values.provider);
      const next = (location.state as { from?: string } | null)?.from ?? defaultRouteFor(me.role);
      navigate(next, { replace: true });
    } catch (e) {
      if (e instanceof ApiError) {
        // branch on machine code, never message text
        if (e.code === 'account_locked' || e.status === 423) {
          const retryAfter = (e as unknown as { retryAfter?: number }).retryAfter;
          const secs = typeof retryAfter === 'number' ? retryAfter : 60;
          setLockoutUntil(Date.now() + secs * 1000);
          setServerError(t('auth.locked'));
        } else if (e.code === 'invalid_credentials' || e.status === 401) {
          setServerError(t('auth.invalid'));
        } else if (e.code === 'rate_limited' || e.status === 429) {
          setServerError(t('errors.rateLimited'));
        } else {
          setServerError(`${t('errors.requestFailed')} (${e.code}${e.requestId ? ` · ${e.requestId}` : ''})`);
        }
      } else {
        setServerError(t('errors.network'));
      }
    }
  }

  return (
    <main className="login-wrap">
      {/* skip link for keyboard users */}
      <a className="skip-link" href="#login-form">{t('a11y.skipToForm')}</a>
      <section className="login-card" aria-labelledby="login-title">
        <h1 id="login-title">{t('app.title')}</h1>
        <p className="muted">{t('app.tagline')}</p>
        <form
          id="login-form"
          onSubmit={handleSubmit(onSubmit)}
          noValidate
          aria-describedby={serverError ? 'login-error' : undefined}
        >
          <label htmlFor="login">{t('auth.login')}</label>
          <input id="login" autoComplete="username" {...register('login')} />
          {formState.errors.login && <span className="field-error">{t('auth.required')}</span>}

          <label htmlFor="password">{t('auth.password')}</label>
          <input
            id="password"
            type="password"
            autoComplete="current-password"
            {...register('password')}
            onKeyUp={(e) => setCapsOn(e.getModifierState?.('CapsLock') ?? false)}
            aria-describedby={capsOn ? 'caps-hint' : undefined}
          />
          {capsOn && <span id="caps-hint" className="hint" role="status">{t('auth.capsLock')}</span>}
          {formState.errors.password && <span className="field-error">{t('auth.required')}</span>}

          <label htmlFor="provider">{t('auth.provider')}</label>
          <select id="provider" {...register('provider')}>
            <option value="local">{t('auth.local')}</option>
            <option value="ldap">{t('auth.ldap')}</option>
          </select>

          {serverError && (
            <div id="login-error" className="banner banner-danger" role="alert">
              {serverError}
            </div>
          )}
          {locked && (
            <div className="banner banner-warn" role="status">
              {t('auth.lockedCountdown', { seconds: lockSecs })}
            </div>
          )}

          <button type="submit" className="btn btn-primary" disabled={formState.isSubmitting || locked}>
            {formState.isSubmitting ? t('common.loading') : t('auth.submit')}
          </button>
        </form>
      </section>
    </main>
  );
}
