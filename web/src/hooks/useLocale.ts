// src/hooks/useLocale.ts + src/hooks/useDebouncedValue.ts
import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';

export type Locale = 'ru' | 'kk';

export function useLocale() {
  const { i18n } = useTranslation();
  const [locale, setLocaleState] = useState<Locale>(
    (localStorage.getItem('locale') as Locale) || (i18n.language as Locale) || 'ru',
  );
  const setLocale = useCallback(
    (l: Locale) => {
      setLocaleState(l);
      localStorage.setItem('locale', l);
      document.documentElement.lang = l === 'kk' ? 'kk' : 'ru';
      void i18n.changeLanguage(l);
    },
    [i18n],
  );
  useEffect(() => {
    document.documentElement.lang = locale === 'kk' ? 'kk' : 'ru';
  }, [locale]);
  return { locale, setLocale };
}

export function useDebouncedValue<T>(value: T, delay = 300): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setDebounced(value), delay);
    return () => clearTimeout(id);
  }, [value, delay]);
  return debounced;
}

export function formatAlmaty(iso: string | null | undefined, locale: string): string {
  if (!iso) return '—';
  try {
    return new Intl.DateTimeFormat(locale, {
      timeZone: 'Asia/Almaty',
      dateStyle: 'medium',
      timeStyle: 'short',
    }).format(new Date(iso));
  } catch {
    return iso;
  }
}
