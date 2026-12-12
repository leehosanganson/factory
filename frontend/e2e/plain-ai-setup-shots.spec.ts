import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Screenshot-only checks for the AI service and model setup, with and without the helper's reported list.
// They run only when E2E_TOUR names a folder; E2E_SHOT_STATE prefixes the file names (for example before or after).
const folder = process.env.E2E_TOUR;
const prefix = process.env.E2E_SHOT_STATE || 'shot';
test.skip(!folder, 'screenshots are saved only when E2E_TOUR names a folder');

const unsaved = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
const reported = [{ provider: 'anthropic', model: 'sonnet' }, { provider: 'openai', model: 'gpt-5' }];
const desktop = { width: 1280, height: 900 };
const phone = { width: 390, height: 844 };

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function open(page: Page, runtime: Runtime, workerModels: { provider: string; model: string }[], scheme: 'light' | 'dark', viewport: { width: number; height: number }) {
  await page.emulateMedia({ colorScheme: scheme });
  await page.setViewportSize(viewport);
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), execution_ready: false } });
  });
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings: unsaved, worker_online: true, execution_ready: false, worker_models: workerModels } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.reload();
}

for (const [state, workerModels] of [['reported', reported], ['none', []]] as const) {
  for (const scheme of ['light', 'dark'] as const) {
    for (const viewport of [desktop, phone]) {
      test(`AI model setup ${state} ${scheme} at ${viewport.width}`, async ({ page }) => {
        const runtime = await fixture();
        await open(page, runtime, workerModels, scheme, viewport);
        await expect(page.getByRole('heading', { name: 'Next step: choose an AI model' })).toBeVisible();
        await page.screenshot({ path: `${folder}/${prefix}-${state}-${scheme}-${viewport.width}-setup.png`, fullPage: true });

        await page.locator('a[href="#harness"]').first().click();
        const section = page.getByRole('region', { name: 'AI model settings', exact: true });
        await expect(section.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
        await section.screenshot({ path: `${folder}/${prefix}-${state}-${scheme}-${viewport.width}-settings.png` });
      });
    }
  }
}
