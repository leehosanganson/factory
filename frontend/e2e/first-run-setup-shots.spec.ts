import { expect, test } from './fixture.js';
import { chooseProject } from './controls.js';
import type { Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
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
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shoot(page: Page, name: string) {
  mkdirSync(folder!, { recursive: true });
  // The whole request board, so the setup card is judged at its real width beside the other lanes.
  await page.getByRole('region', { name: 'Your requests', exact: true }).screenshot({ path: `${folder}/${name}.png` });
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
      await page.getByRole('button', { name: 'New request' }).click();
      await chooseProject(page, 'fixture');
      await page.getByLabel('Request', { exact: true }).fill(task);
      await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
      await page.locator('.drafts-tray summary').click();
      await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
      await shoot(page, `not-ready-${scheme}-${width}`);

      await page.getByRole('button', { name: 'Finish AI model setup here', exact: true }).click();
      await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
      await shoot(page, `setup-in-place-${scheme}-${width}`);

      await page.getByRole('region', { name: 'AI model settings', exact: true }).getByRole('button', { name: 'Use this model' }).click();
      await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeEnabled({ timeout: 15000 });
      await shoot(page, `ready-to-send-${scheme}-${width}`);
    });
  }
}
