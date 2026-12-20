import { expect, test, reopen } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

test('Theme overrides the system, persists on reload and can follow system changes again', async ({ page }, testInfo) => {
  const path = dashboardRuntimeFile(testInfo);
  const { url, token }: Runtime = JSON.parse(await readFile(path, 'utf8'));
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  const theme = page.getByRole('combobox', { name: 'Theme' });
  const canvas = page.locator('body');
  const dark = 'rgb(14, 15, 17)';
  const light = 'rgb(252, 252, 253)';
  await expect(theme).toHaveValue('system');
  await theme.selectOption('dark');
  await expect(canvas).toHaveCSS('background-color', dark);
  await reopen(page);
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
