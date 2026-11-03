// src/test/i18n.test.ts — no missing keys ru + kk (plan F0 line 226)
import { describe, it, expect } from 'vitest';
import ruCommon from '../i18n/ru/common.json';
import kkCommon from '../i18n/kz/common.json';
import ruReview from '../i18n/ru/review.json';
import ruCases from '../i18n/ru/cases.json';
import ruAdmin from '../i18n/ru/admin.json';

function keys(o: unknown, prefix = ''): string[] {
  if (typeof o !== 'object' || o === null) return [prefix];
  return Object.entries(o as Record<string, unknown>).flatMap(([k, v]) =>
    keys(v, prefix ? `${prefix}.${k}` : k),
  );
}
function get(o: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((acc, k) => (acc as Record<string, unknown>)?.[k], o);
}

describe('i18n', () => {
  it('ru namespaces are non-empty', () => {
    for (const ns of [ruCommon, ruReview, ruCases, ruAdmin]) {
      expect(keys(ns).length).toBeGreaterThan(3);
    }
  });
  it('kk common covers nav + review actions (fallback ru otherwise)', () => {
    const required = ['nav.review', 'nav.batches', 'nav.cases', 'nav.search', 'auth.submit', 'common.loading'];
    for (const k of required) {
      expect(get(kkCommon, k), `missing kk key ${k}`).toBeDefined();
    }
    // every kk leaf exists in ru (no orphan keys)
    for (const k of keys(kkCommon)) {
      expect(get(ruCommon, k), `kk key without ru fallback: ${k}`).toBeDefined();
    }
  });
});
