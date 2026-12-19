import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

test('a sign-in refused for too many attempts says when to try again', async ({ page }) => {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.route('**/ui/login', (route) => route.fulfill({ status: 429, headers: { 'Retry-After': '180', 'Content-Type': 'text/plain; charset=utf-8' }, body: 'Too many sign-in attempts. Try again in 3 minutes.\n' }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill('any value');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Too many sign-in attempts. Try again in 3 minutes.');
});
