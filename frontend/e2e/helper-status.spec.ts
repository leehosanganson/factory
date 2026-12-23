import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The helper line under Requests needing recovery reads the operator-only harness snapshot. These mocks pin each state the line can show.
const harnessURL = '**/ui/api/v1/harness';
const operationsURL = '**/ui/api/v1/operations';
const panelName = 'Requests needing recovery';
const shotsDir = process.env.FACTORY_HELPER_SHOTS_DIR;

// With nothing wrong and nothing to recover, one short line is enough.
const ready = "Factory's helper is ready.";
const sentences = {
  running: /^Factory's helper, the program that carries out requests, is running\. It checked in \d+ seconds ago\.$/,
  stale: "Factory's helper, the program that carries out requests, has not checked in for 6 minutes. Check that its process is still running.",
  neverReported: 'Factory has had no check-in from a separate helper, the program that carries out requests, since this server started. Not every helper checks in here; open a request under Recent requests to see whether it ran.',
  contactNotConfirmed: /^Factory's helper, the program that carries out requests, checked in \d+ seconds ago, but its AI model settings are not confirmed yet\. Open AI model settings\.$/,
  inProcessReady: "Factory's helper, the program that carries out requests, is part of this server and takes requests while Factory is running.",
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
  await expect(page.getByRole('region', { name: panelName })).toBeVisible();
}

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
  neverReportedWithRecovery: { recovery: 1, harness: () => snapshot({ worker_online: false, helper_checked_at: null }) },
  inProcessReadyWithRecovery: { recovery: 1, harness: () => snapshot({ worker_online: false, helper_checked_at: null, helper_mode: 'in_process', execution_ready: true }) },
} as const;

async function mockState(page: Page, name: keyof typeof states) {
  const state = states[name];
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: state.recovery, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ json: state.harness() }));
}

for (const name of ['running', 'inProcessReady'] as const) {
  test(`a helper that is well gets one short line: ${name}`, async ({ page }) => {
    const fixture = await runtime();
    await mockState(page, name);
    await openTasks(page, fixture);
    await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText(ready);
  });
}

test('a helper that never checked in gets one short neutral line while nothing needs recovery', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'neverReported');
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText('No helper has checked in yet. That is normal for some helpers.');
});

test('with requests to recover, a helper that checked in recently is named as running, with its age', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'runningWithRecovery');
  await openTasks(page, fixture);
  const panel = page.getByRole('region', { name: panelName });
  await expect(panel.locator('.helper-status')).toHaveText(sentences.running);
  await expect(panel).not.toContainText('does not show whether');
});

test('a recent check-in that the settings do not confirm is not called stale', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'contactNotConfirmed');
  await openTasks(page, fixture);
  const row = page.getByRole('region', { name: panelName }).locator('.helper-status');
  await expect(row).toHaveText(sentences.contactNotConfirmed);
  await expect(row).not.toContainText('has not checked in');
  await expect(row.getByRole('link', { name: 'Open AI model settings' })).toHaveAttribute('href', '#harness');
});

test('a helper that has not checked in for minutes is named as stale, with a plain next step', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'stale');
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText(sentences.stale);
});

test('a separate helper that has never checked in is named neutrally, not as a fault', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'neverReportedWithRecovery');
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText(sentences.neverReported);
});

test('an in-process helper that can take requests is described as part of this server', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'inProcessReadyWithRecovery');
  await openTasks(page, fixture);
  await expect(page.getByRole('region', { name: panelName }).locator('.helper-status')).toHaveText(sentences.inProcessReady);
});

test('an in-process helper that is not set up links to AI model settings', async ({ page }) => {
  const fixture = await runtime();
  await mockState(page, 'inProcessNotReady');
  await openTasks(page, fixture);
  const row = page.getByRole('region', { name: panelName }).locator('.helper-status');
  await expect(row).toHaveText(sentences.inProcessNotReady);
  await expect(row.getByRole('link', { name: 'Finish setup in AI model settings' })).toHaveAttribute('href', '#harness');
});

test('a helper status that cannot be read says so and does not claim a state', async ({ page }) => {
  const fixture = await runtime();
  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } }));
  await page.route(harnessURL, (route: Route) => route.fulfill({ status: 503, json: { error: { message: 'private diagnostic' } } }));
  await openTasks(page, fixture);
  const panel = page.getByRole('region', { name: panelName });
  await expect(panel.locator('.helper-status')).toHaveText(sentences.unreadable);
  await expect(panel).not.toContainText('private diagnostic');
});

// Opt-in screenshots of every helper state at phone and desktop widths in both schemes, plus one with requests needing recovery.
const shotNames: Record<keyof typeof states, string> = {
  running: 'running',
  stale: 'stale',
  contactNotConfirmed: 'contact-not-confirmed',
  neverReported: 'never-reported',
  inProcessReady: 'in-process-ready',
  inProcessNotReady: 'in-process-not-ready',
  runningWithRecovery: 'running-recovery-2',
  neverReportedWithRecovery: 'never-reported-recovery-1',
  inProcessReadyWithRecovery: 'in-process-ready-recovery-1',
};

for (const scheme of ['light', 'dark'] as const) {
  for (const [width, height] of [[1280, 900], [390, 844]] as const) {
    for (const name of Object.keys(shotNames) as (keyof typeof states)[]) {
      test(`helper line ${name} at ${width}px ${scheme}`, async ({ page }) => {
        test.skip(!shotsDir, 'Screenshot capture is opt-in');
        await page.setViewportSize({ width, height });
        await page.emulateMedia({ colorScheme: scheme });
        const fixture = await runtime();
        await mockState(page, name);
        await openTasks(page, fixture);
        const panel = page.getByRole('region', { name: panelName });
        await expect(panel.locator('.helper-status')).toBeVisible();
        await mkdir(shotsDir!, { recursive: true });
        await panel.screenshot({ path: join(shotsDir!, `helper-status-${shotNames[name]}-${width}-${scheme}.png`) });
      });
    }
  }
}
