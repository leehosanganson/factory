import { chooseOption, nativeField } from './controls.js';
import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Element crops of the AI service section, plus option-text checks, for the AI service and model setup.
// Native select lists cannot be captured open, so the option texts are asserted instead.
// They run only when E2E_TOUR names a folder; each file is written there as crop-<name>.png.
const folder = process.env.E2E_TOUR;
test.skip(!folder, 'screenshots are saved only when E2E_TOUR names a folder');

const unsaved = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
const reported = [{ provider: 'anthropic', model: 'sonnet' }, { provider: 'openai', model: 'gpt-5' }];
// Tall viewports keep each section inside the viewport, so its crop has one background.
const desktop = { width: 1280, height: 1800 };
const phone = { width: 390, height: 1800 };

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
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
  await reopen(page);
}

async function openSettings(page: Page) {
  await visitSettings(page, 'ai-model');
  const section = page.getByRole('region', { name: 'AI model settings', exact: true });
  await expect(section.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
  return section;
}

const service = (page: Page) => page.getByLabel('AI service name', { exact: true });
const model = (page: Page) => page.getByLabel('Model', { exact: true });

for (const scheme of ['light', 'dark'] as const) {
  for (const viewport of [desktop, phone]) {
    test(`AI model setup reported ${scheme} at ${viewport.width}`, async ({ page }) => {
      const runtime = await fixture();
      await open(page, runtime, reported, scheme, viewport);
      const section = await openSettings(page);
      // The helper's first reported service is preselected, so its Model list is filtered and shows names alone.
      await expect(nativeField(service(page)).locator('option')).toHaveText(['Anthropic', 'OpenAI', 'Other (type a name)']);
      await expect(nativeField(model(page)).locator('option')).toHaveText(['sonnet', 'Type a different model…']);
      await section.locator('form.harness-form').screenshot({ path: `${folder}/crop-reported-${scheme}-${viewport.width}-settings.png` });

      await chooseOption(service(page), 'openai');
      await expect(nativeField(model(page)).locator('option')).toHaveText(['gpt-5', 'Type a different model…']);
    });

    test(`AI model setup none ${scheme} at ${viewport.width}`, async ({ page }) => {
      const runtime = await fixture();
      await open(page, runtime, [], scheme, viewport);
      const section = await openSettings(page);
      await expect(nativeField(service(page)).locator('option')).toHaveText(['Choose a service', 'Anthropic', 'OpenAI', 'Google', 'Other (type a name)']);
      await expect(page.getByLabel('Model name', { exact: true })).toBeVisible();
      await section.locator('form.harness-form').screenshot({ path: `${folder}/crop-none-${scheme}-${viewport.width}-settings.png` });
    });
  }

}

for (const viewport of [desktop, phone]) {
  test(`AI model setup none other light at ${viewport.width}`, async ({ page }) => {
    const runtime = await fixture();
    await open(page, runtime, [], 'light', viewport);
    const section = await openSettings(page);
    await chooseOption(service(page), 'other');
    await expect(page.getByLabel('Other AI service name', { exact: true })).toBeVisible();
    await section.locator('form.harness-form').screenshot({ path: `${folder}/crop-none-other-light-${viewport.width}-settings.png` });
  });
}

test('AI model setup next step panel at 390', async ({ page }) => {
  const runtime = await fixture();
  await open(page, runtime, reported, 'light', phone);
  const panel = page.locator('.setup-summary');
  await expect(panel.getByRole('link', { name: 'Choose an AI model' })).toBeVisible();
  await panel.screenshot({ path: `${folder}/crop-next-step-light-390.png` });
});
