// src/components/ui/AppShell.tsx
// Assumptions: sidebar filtered by scopes; topbar user/locale/network/SSE status (plan §7.2/§8).
import { NavLink, Outlet, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useAuth } from '../../auth/context';
import { hasScope } from '../../app/guards';
import { useLocale } from '../../hooks/useLocale';
import { useOnline } from '../../hooks/useEvents';

interface NavItem {
  to: string;
  labelKey: string;
  scope: string;
}

const NAV: NavItem[] = [
  { to: '/review', labelKey: 'nav.review', scope: 'review:read' },
  { to: '/batches', labelKey: 'nav.batches', scope: 'batches:read' },
  { to: '/cases', labelKey: 'nav.cases', scope: 'cases:read' },
  { to: '/search', labelKey: 'nav.search', scope: 'search:read' },
  { to: '/exports', labelKey: 'nav.exports', scope: 'exports:read' },
  { to: '/dashboard', labelKey: 'nav.dashboard', scope: 'stats:read' },
  { to: '/admin/schemas', labelKey: 'nav.schemas', scope: 'schemas:manage' },
  { to: '/admin/users', labelKey: 'nav.users', scope: 'users:manage' },
  { to: '/admin/api-keys', labelKey: 'nav.apiKeys', scope: 'apikeys:manage' },
  { to: '/audit', labelKey: 'nav.audit', scope: 'audit:read' },
];

export default function AppShell() {
  const { t } = useTranslation('common');
  const { user, logout } = useAuth();
  const { locale, setLocale } = useLocale();
  const online = useOnline();
  const navigate = useNavigate();

  const visible = NAV.filter((n) => {
    // admin must not see document content (plan line 32/65)
    if (user?.role === 'admin' && ['/review', '/documents', '/cases'].some((p) => n.to.startsWith(p))) {
      return n.to.startsWith('/admin') || n.to === '/dashboard' || n.to === '/audit';
    }
    return hasScope(user?.scopes, n.scope);
  });

  async function onLogout() {
    await logout();
    navigate('/login', { replace: true });
  }

  return (
    <div className="shell">
      <a className="skip-link" href="#main">{t('a11y.skipToContent')}</a>
      <aside className="sidebar" aria-label={t('nav.title')}>
        <strong>{t('app.title')}</strong>
        <nav>
          {visible.map((n) => (
            <NavLink key={n.to} to={n.to} className={({ isActive }) => (isActive ? 'active' : '')}>
              {t(n.labelKey)}
            </NavLink>
          ))}
        </nav>
      </aside>
      <div>
        <header className="topbar">
          <span className="muted" data-testid="sse-status" role="status">
            {online ? t('status.online') : t('status.offline')}
          </span>
          <span className="spacer" />
          <span className="actions" style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
            <label className="muted" htmlFor="locale">{t('locale.label')}</label>
            <select
              id="locale"
              value={locale}
              onChange={(e) => setLocale(e.target.value as 'ru' | 'kk')}
              aria-label={t('locale.label')}
            >
              <option value="ru">RU</option>
              <option value="kk">KZ</option>
            </select>
            <span aria-label={t('user.label')}>{user?.login} · {user?.role}</span>
            <button className="btn" onClick={onLogout}>{t('auth.logout')}</button>
          </span>
        </header>
        {!online && (
          <div className="net-banner" role="alert">
            {t('status.offlineBanner')}
          </div>
        )}
        <main id="main">
          <Outlet />
        </main>
      </div>
    </div>
  );
}
