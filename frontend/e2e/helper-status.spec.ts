import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// The helper line under Requests needing recovery reads the operator-only harness snapshot. These mocks pin each state the line can show.
const harnessURL = '**/ui/api/v1/harness';
const operationsURL = '**/ui/api/v1/operations';
const panelName = 'Requests needing recovery';
const shotsDir = process.env.FACTORY_HELPER_SHOTS_DIR;

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function openTasks(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('region', { name: panelName })).toBeVisible();
}

function snapshot(overrides: Record<string, unknown>) {
  return { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_models: [], saved_keys: [], api_key_providers: [], agents: [], execution_ready: false, helper_mode: 'separate', ...overrides };
}

test('a helper that checked in recently is named as running, with its age', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  const checkedAt = new Date(Date.now() - 20_000).toISOString();
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: snapshot({ worker_online: true, helper_checked_at: checkedAt }) }));
  await openTasks(page, fixture);
  const panel = page.getByRole('region', { name: panelName });
  await expect(panel.locator('.helper-status')).toHaveText(/^Factory's helper is running\. It last checked in \d+ seconds ago\.$/);
  await expect(panel).not.toContainText('does not show whether');
});

test('a helper that has not checked in for minutes is named as stale, and requests may wait', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  const checkedAt = new Date(Date.now() - 6 * 60_000 - 500).toISOString();
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: snapshot({ worker_online: false, helper_checked_at: checkedAt }) }));
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText("Factory's helper has not checked in for 6 minutes. Requests may wait until it checks in again.");
});

test('a separate helper that has never checked in is named neutrally, not as a fault', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: snapshot({ worker_online: false, helper_checked_at: null }) }));
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText('Factory has not had a report from a separate helper since this server started. Requests may wait until one checks in.');
});

test('an in-process helper is described as part of this server, not as a check-in', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process' }) }));
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText("Factory's helper runs inside this server, so it takes requests whenever Factory is running.");
});

test('a helper status that cannot be read says so and does not claim a state', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ status: 503, json: { error: { message: 'private diagnostic' } } }));
  await openTasks(page, fixture);
  const panel = page.getByRole('region', { name: panelName });
  await expect(panel.locator('.helper-status')).toHaveText('Factory could not read whether its helper is running. Try Refresh.');
  await expect(panel).not.toContainText('private diagnostic');
});

// Opt-in screenshots of the helper line in its running and stale states, at phone and desktop widths in both schemes.
const shotStates = {
  running: () => snapshot({ worker_online: true, helper_checked_at: new Date(Date.now() - 20_000).toISOString() }),
  inProcess: () => snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process' }),
  stale: () => snapshot({ worker_online: false, helper_checked_at: new Date(Date.now() - 6 * 60_000 - 500).toISOString() }),
} as const;

for (const scheme of ['light', 'dark'] as const) {
  for (const [width, height] of [[1280, 900], [390, 844]] as const) {
    for (const name of ['running', 'stale', 'inProcess'] as const) {
      test(`helper line ${name} at ${width}px ${scheme}`, async ({ page }) => {
        test.skip(!shotsDir, 'Screenshot capture is opt-in');
        await page.setViewportSize({ width, height });
        await page.emulateMedia({ colorScheme: scheme });
        const fixture = await runtime();
        await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
        await page.route(harnessURL, (route: Route) => route.fulfill({ json: shotStates[name]() }));
        await openTasks(page, fixture);
        const panel = page.getByRole('region', { name: panelName });
        await expect(panel.locator('.helper-status')).toBeVisible();
        await mkdir(shotsDir!, { recursive: true });
        await panel.screenshot({ path: join(shotsDir!, `helper-status-${name === 'inProcess' ? 'in-process' : name}-${width}-${scheme}.png`) });
      });
    }
  }
}
