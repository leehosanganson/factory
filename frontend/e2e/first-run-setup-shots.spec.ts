import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { mockAISetup } from './ai-setup-mocks.js';

// Screenshots of the first-run AI setup states at 1280 and 390, in light and dark: the not-ready draft with its
// disabled Send, the setup panel in place, and the draft ready to send after setup. Saved only when
// FIRST_RUN_SETUP_SHOTS names a folder, e.g. .local/review/first-run-setup.
const folder = process.env.FIRST_RUN_SETUP_SHOTS;
test.skip(!folder, 'screenshots are saved only when FIRST_RUN_SETUP_SHOTS names a folder');

const widths = [1280, 390];
const schemes = ['light', 'dark'] as const;
const task = 'Tidy the footer links';

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shoot(page: Page, name: string) {
  mkdirSync(folder!, { recursive: true });
  // The whole request board, so the setup card is judged at its real width beside the other lanes.
  await page.locator('section.threads-panel').screenshot({ path: `${folder}/${name}.png` });
}

for (const scheme of schemes) {
  for (const width of widths) {
    test(`first-run AI setup ${scheme} at ${width}`, async ({ page }) => {
      const { url, token } = await fixture();
      await page.emulateMedia({ colorScheme: scheme });
      await page.setViewportSize({ width, height: 1000 });
      await mockAISetup(page);
      await page.goto(url);
      await page.getByLabel('Access token').fill(token);
      await page.getByRole('button', { name: 'Sign in' }).click();
      await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
      await page.locator('.board-toolbar').getByRole('button', { name: 'New request' }).click();
      await page.getByLabel('Project', { exact: true }).selectOption('fixture');
      await page.getByLabel('Task', { exact: true }).fill(task);
      await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
      await page.locator('.drafts-tray summary').click();
      await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
      await shoot(page, `not-ready-${scheme}-${width}`);

      await page.getByRole('button', { name: 'Finish AI model setup here', exact: true }).click();
      await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
      await shoot(page, `setup-in-place-${scheme}-${width}`);

      await page.getByRole('region', { name: 'AI model settings', exact: true }).getByRole('button', { name: 'Save, test and use this model' }).click();
      await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeEnabled({ timeout: 15000 });
      await shoot(page, `ready-to-send-${scheme}-${width}`);
    });
  }
}
