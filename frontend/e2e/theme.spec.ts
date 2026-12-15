import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

test('Theme overrides the system, persists on reload and can follow system changes again', async ({ page }, testInfo) => {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const { url, token }: Runtime = JSON.parse(await readFile(path, 'utf8'));
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  const theme = page.getByRole('combobox', { name: 'Theme' });
  const canvas = page.locator('body');
  const dark = 'rgb(20, 22, 25)';
  const light = 'rgb(250, 251, 252)';
  await expect(theme).toHaveValue('system');
  await theme.selectOption('dark');
  await expect(canvas).toHaveCSS('background-color', dark);
  await page.reload();
  await expect(theme).toHaveValue('dark');
  await expect(canvas).toHaveCSS('background-color', dark);

  await page.emulateMedia({ colorScheme: 'dark' });
  await theme.selectOption('light');
  await expect(canvas).toHaveCSS('background-color', light);
  await theme.selectOption('system');
  await expect(canvas).toHaveCSS('background-color', dark);
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(canvas).toHaveCSS('background-color', light);
});
