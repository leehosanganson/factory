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

  const trigger = page.getByRole('button', { name: 'Your account' });
  await trigger.press('Enter');
  await expect(page.getByRole('link', { name: 'Agents', exact: true })).toBeFocused();
  const theme = page.getByRole('radiogroup', { name: 'Theme' });
  const canvas = page.locator('body');
  const dark = 'rgb(14, 15, 17)';
  const light = 'rgb(252, 252, 253)';
  await expect(theme.getByLabel('System')).toBeChecked();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Keyboard shortcuts' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(theme.getByLabel('System')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(theme.getByLabel('Dark')).toBeChecked();
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();
  await expect(canvas).toHaveCSS('background-color', dark);
  await reopen(page);
  await trigger.press('Space');
  await expect(theme.getByLabel('Dark')).toBeChecked();
  await expect(canvas).toHaveCSS('background-color', dark);

  await page.emulateMedia({ colorScheme: 'dark' });
  await theme.getByLabel('Light').check();
  await expect(canvas).toHaveCSS('background-color', light);
  await theme.getByLabel('System').check();
  await expect(canvas).toHaveCSS('background-color', dark);
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(canvas).toHaveCSS('background-color', light);
});
