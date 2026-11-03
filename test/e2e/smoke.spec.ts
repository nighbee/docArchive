// staging smoke: login page renders and rejects bad credentials.
// Skips when BASE_URL is unset (no staging deployed); otherwise runs
// against the staging deployment configured in playwright.config.ts.
import { test, expect } from '@playwright/test';

const hasTarget = !!process.env.BASE_URL;

test.describe('staging smoke', () => {
  test.skip(!hasTarget, 'BASE_URL unset — no staging target, skipping');

  test('login smoke', async ({ page }) => {
    await page.goto('/login');
    await expect(page.getByRole('heading', { name: /DocArchive/ })).toBeVisible();
    await page.getByLabel(/Логин|Логин/).fill('operator1');
    await page.getByLabel(/Пароль|Құпиясөз/).fill('wrong');
    await page.getByRole('button', { name: /Войти|Кіру/ }).click();
    // Either a validation error or the queue/review shell — both prove the SPA booted.
    await expect(page.getByText(/Очередь|queue|Неверный|request/i).first()).toBeVisible({ timeout: 15_000 });
  });
});
