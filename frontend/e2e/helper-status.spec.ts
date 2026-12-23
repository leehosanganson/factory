import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The helper line reads the operator-only harness snapshot. It is on the page only when the helper is in trouble: under
// Requests needing recovery while a request needs it, and otherwise alone. These mocks pin each state it can be in.
const harnessURL = '**/ui/api/v1/harness';
const operationsURL = '**/ui/api/v1/operations';
const panelName = 'Requests needing recovery';
const shotsDir = process.env.FACTORY_HELPER_SHOTS_DIR;

const sentences = {
  stale: "Factory's helper, the program that carries out requests, has not checked in for 6 minutes. Check that its process is still running.",
  contactNotConfirmed: /^Factory's helper, the program that carries out requests, checked in \d+ seconds ago, but its AI model settings are not confirmed yet\. Open AI model settings\.$/,
  inProcessNotReady: "Factory's helper, the program that carries out requests, is part of this server, but AI model setup is not finished, so requests cannot be sent yet. Finish setup in AI model settings.",
  unreadable: 'Factory could not read whether its helper is running. Try Refresh.',
};

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function openTasks(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
}

const line = (page: Page) => page.locator('main .helper-status');

function snapshot(overrides: Record<string, unknown>) {
  return { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_models: [], saved_keys: [], api_key_providers: [], agents: [], execution_ready: false, helper_mode: 'separate', ...overrides };
}

const recentCheckIn = () => new Date(Date.now() - 20_000).toISOString();
const oldCheckIn = () => new Date(Date.now() - 6 * 60_000 - 500).toISOString();

const states = {
  running: { recovery: 0, harness: () => snapshot({ worker_online: true, helper_checked_at: recentCheckIn() }) },
  stale: { recovery: 0, harness: () => snapshot({ worker_online: false, helper_checked_at: oldCheckIn() }) },
  contactNotConfirmed: { recovery: 0, harness: () => snapshot({ worker_online: false, helper_checked_at: new Date(Date.now() - 5_000).toISOString() }) },
  neverReported: { recovery: 0, harness: () => snapshot({ worker_online: false, helper_checked_at: null }) },
  inProcessReady: { recovery: 0, harness: () => snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process', execution_ready: true }) },
  inProcessNotReady: { recovery: 0, harness: () => snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process', execution_ready: false }) },
  runningWithRecovery: { recovery: 2, harness: () => snapshot({ worker_online: true, helper_checked_at: recentCheckIn() }) },
  staleWithRecovery: { recovery: 2, harness: () => snapshot({ worker_online: false, helper_checked_at: oldCheckIn() }) },
  neverReportedWithRecovery: { recovery: 1, harness: () => snapshot({ worker_online: false, helper_checked_at: null }) },
  inProcessReadyWithRecovery: { recovery: 1, harness: () => snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process', execution_ready: true }) },
} as const;

async function mockState(page: Page, name: keyof typeof states) {
  const state = states[name];
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: state.recovery, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: state.harness() }));
}

for (const name of ['running', 'inProcessReady', 'neverReported'] as const) {
  test(`a helper that is not in trouble is not mentioned while nothing needs recovery: ${name}`, async ({ page }) => {
    const fixture = await runtime();
    await mockState(page, name);
    const read = page.waitForResponse(harnessURL);
    await openTasks(page, fixture);
    await read;
    await expect(page.getByRole('region', { name: panelName })).toHaveCount(0);
    await expect(line(page)).toHaveCount(0);
  });
}

for (const name of ['runningWithRecovery', 'inProcessReadyWithRecovery', 'neverReportedWithRecovery'] as const) {
  test(`a helper that is not in trouble is not mentioned beside requests to recover: ${name}`, async ({ page }) => {
    const fixture = await runtime();
    await mockState(page, name);
    const read = page.waitForResponse(harnessURL);
    await openTasks(page, fixture);
    await read;
    await expect(page.getByRole('region', { name: panelName })).toBeVisible();
    await expect(line(page)).toHaveCount(0);
  });
}

test('with requests to recover, a helper in trouble is named beside them', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'staleWithRecovery');
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText(sentences.stale);
});

test('a recent check-in that the settings do not confirm is not called stale', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'contactNotConfirmed');
  await openTasks(page, fixture);
  const row = line(page);
  await expect(row).toHaveText(sentences.contactNotConfirmed);
  await expect(row).not.toContainText('has not checked in');
  await expect(row.getByRole('link', { name: 'Open AI model settings' })).toHaveAttribute('href', '#harness');
});

test('a helper that has not checked in for minutes is named as stale, with a plain next step', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'stale');
  await openTasks(page, fixture);
  await expect(line(page)).toHaveText(sentences.stale);
});

test('an in-process helper that is not set up links to AI model settings', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'inProcessNotReady');
  await openTasks(page, fixture);
  const row = line(page);
  await expect(row).toHaveText(sentences.inProcessNotReady);
  await expect(row.getByRole('link', { name: 'Finish setup in AI model settings' })).toHaveAttribute('href', '#harness');
});

test('a helper status that cannot be read says so and does not claim a state', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ status: 503, json: { error: { message: 'private diagnostic' } } }));
  await openTasks(page, fixture);
  await expect(line(page)).toHaveText(sentences.unreadable);
  await expect(page.locator('main')).not.toContainText('private diagnostic');
});

// Opt-in screenshots of every state with a helper line at phone and desktop widths in both schemes, plus one with requests needing recovery.
const shotNames = {
  stale: 'stale',
  contactNotConfirmed: 'contact-not-confirmed',
  inProcessNotReady: 'in-process-not-ready',
  staleWithRecovery: 'stale-recovery-2',
} satisfies Partial<Record<keyof typeof states, string>>;

for (const scheme of ['light', 'dark'] as const) {
  for (const [width, height] of [[1280, 900], [390, 844]] as const) {
    for (const name of Object.keys(shotNames) as (keyof typeof shotNames)[]) {
      test(`helper line ${name} at ${width}px ${scheme}`, async ({ page }) => {
        test.skip(!shotsDir, 'Screenshot capture is opt-in');
        await page.setViewportSize({ width, height });
        await page.emulateMedia({ colorScheme: scheme });
        const fixture = await runtime();
        await mockState(page, name);
        await openTasks(page, fixture);
        const panel = page.locator('main section').filter({ has: line(page) });
        await expect(line(page)).toBeVisible();
        await mkdir(shotsDir!, { recursive: true });
        await panel.screenshot({ path: join(shotsDir!, `helper-status-${shotNames[name]}-${width}-${scheme}.png`) });
      });
    }
  }
}
