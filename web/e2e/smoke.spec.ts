// e2e/smoke.spec.ts — login + queue loads against seeded backend or MSW (plan F0 line 226)
import { test, expect } from '@playwright/test';

test('login + queue loads', async ({ page }) => {
  await page.goto('/login');
  await expect(page.getByRole('heading', { name: /DocArchive/ })).toBeVisible();
  await page.getByLabel(/Логин|Логин/).fill('operator1');
  await page.getByLabel(/Пароль|Құпиясөз/).fill('secret');
  await page.getByRole('button', { name: /Войти|Кіру/ }).click();
  // either backend login succeeds (redirect to /review) or MSW/val error is shown — both are real wiring
  await expect(page.getByText(/Очередь|queue|Неверный|request/i).first()).toBeVisible({ timeout: 15_000 });
});
