import { chooseOption } from './controls.js';
import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Screenshot-only checks for the setup pickers, the schedule form and a finished request.
// They run only when E2E_TOUR names a folder; E2E_SHOT_STATE prefixes the file names (for example before or after).
const folder = process.env.E2E_TOUR;
const prefix = process.env.E2E_SHOT_STATE || 'shot';
test.skip(!folder, 'screenshots are saved only when E2E_TOUR names a folder');

const workerModels = [{ provider: 'local', model: 'safe-model' }, { provider: 'litellm', model: 'chatgpt/gpt-6-astra' }];
const threadID = 'picker-shot-thread';
const created = '2026-12-09T10:00:00Z';
const changes = [{ path: 'hello.txt', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+hello from e2e\n' }];

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shoot(page: Page, name: string, viewport: { width: number; height: number }, locator?: ReturnType<Page['locator']>) {
  await page.setViewportSize(viewport);
  const path = `${folder}/${prefix}-${name}-${viewport.width}.png`;
  // The element is captured alone when one is given; otherwise the whole page is.
  if (locator) await locator.screenshot({ path });
  else await page.screenshot({ path, fullPage: true });
}

const desktop = { width: 1280, height: 900 };
const phone = { width: 390, height: 844 };

test('new request dialog, desktop and phone', async ({ page }) => {
  const runtime = await fixture();
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('button', { name: 'New request' }).click();
  const dialog = page.getByRole('dialog', { name: 'New request' });
  await shoot(page, 'new-request', desktop, dialog);
  await shoot(page, 'new-request', phone, dialog);
});

test('AI model settings card before and after the pickers, desktop and phone', async ({ page }) => {
  const runtime = await fixture();
  const settings = { revision: 1, validation: 1, provider: 'litellm', model: 'chatgpt/gpt-6-astra', status: 'passed', confirmed: true, checked_at: created };
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: true, worker_models: workerModels } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitSettings(page, 'ai-model');
  const region = page.getByRole('region', { name: 'AI model settings', exact: true });
  await expect(region.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
  await shoot(page, 'ai-settings', desktop, region);
  await shoot(page, 'ai-settings', phone, region);
});

test('schedule form before and after the time label change, desktop and phone', async ({ page }) => {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/schedules', (route) => route.fulfill({ json: { schedules: [] } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const form = page.locator('.schedule-form').first();
  await chooseOption(form.getByLabel('How often'), 'weekdays');
  await shoot(page, 'schedule-form', desktop, form);
  await shoot(page, 'schedule-form', phone, form);
});

test('finished request before and after the helper text change, desktop and phone', async ({ page }) => {
  const runtime = await fixture();
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = {
    id: 'picker-shot-job', status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task: 'create hello.txt containing "hello from e2e"' }, reply: 'Created hello.txt.',
    download: true, changes, verification: { checks: [] },
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  const review = page.getByRole('dialog', { name: 'Request review', exact: true });
  await expect(review.getByRole('heading', { level: 2 })).toBeVisible();
  await shoot(page, 'finished-request', desktop, review);
  await shoot(page, 'finished-request', phone, review);
});
