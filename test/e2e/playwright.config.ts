import { defineConfig, devices } from '@playwright/test';

// Staging e2e: mirrors web/playwright.config.ts but targets the staging
// deployment via BASE_URL (default: pilot https://docai.local).
// Run: BASE_URL=https://staging.docai.local npx playwright test -c test/e2e/playwright.config.ts
const baseURL = process.env.BASE_URL ?? 'https://docai.local';

export default defineConfig({
  testDir: './',
  timeout: 30_000,
  use: {
    baseURL,
    trace: 'on-first-retry',
  },
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'] } },
    { name: 'firefox', use: { ...devices['Desktop Firefox'] } },
  ],
});
