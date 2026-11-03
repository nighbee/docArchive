// src/i18n/index.ts — ru default + kk (plan: kz namespace label is "kk" code, fallback ru)
import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import ruCommon from './ru/common.json';
import ruReview from './ru/review.json';
import ruCases from './ru/cases.json';
import ruAdmin from './ru/admin.json';
import kkCommon from './kz/common.json';

void i18n.use(initReactI18next).init({
  lng: localStorage.getItem('locale') ?? import.meta.env.VITE_DEFAULT_LOCALE ?? 'ru',
  fallbackLng: 'ru',
  ns: ['common', 'review', 'cases', 'admin'],
  defaultNS: 'common',
  resources: {
    ru: { common: ruCommon, review: ruReview, cases: ruCases, admin: ruAdmin },
    // KZ: nav + review actions translated; rest falls back to ru (plan line 123)
    kk: { common: kkCommon, review: ruReview, cases: ruCases, admin: ruAdmin },
  },
  interpolation: { escapeValue: false },
});

export default i18n;
