import { test, expect } from '@playwright/test';
import { readFile } from 'node:fs/promises';

test('configured password login preserves roles and sign-out login mode', async ({ page }) => {
  test.skip(process.env.FACTORY_E2E_PASSWORD_LOGIN !== '1', 'Dedicated password fixture');
  const runtime = JSON.parse(await readFile(test.info().config.metadata.dashboardRuntimeFile, 'utf8'));
  await page.goto(runtime.url);
  await expect(page.getByLabel('Username', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Access token', { exact: true })).toHaveCount(0);
  await page.getByLabel('Username', { exact: true }).fill('owner');
  await page.getByLabel('Password', { exact: true }).fill('wrong password');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('Username or password was not accepted.');
  await page.getByLabel('Password', { exact: true }).fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Tasks and schedules', exact: true })).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByLabel('Username', { exact: true })).toBeVisible();
  await page.reload();
  await page.getByLabel('Username', { exact: true }).fill('operator');
  await page.getByLabel('Password', { exact: true }).fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
});
