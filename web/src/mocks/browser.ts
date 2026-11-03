// src/mocks/browser.ts — opt-in MSW for offline dev (VITE_USE_MSW=true)
import { setupWorker } from 'msw/browser';
import { handlers } from './handlers';

export const worker = setupWorker(...handlers);
