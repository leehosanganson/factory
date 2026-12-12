import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import type { Runtime } from './runtime.js';

// A finished request reads top-down as what was asked, its status once, the agent's reply, how it was checked,
// what changed, the main action, and then the follow-up controls. The threads are mocked; the sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const threadID = 'finished-order-thread';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
const firstPage = '**/ui/api/v1/threads?limit=50';
const detailPage = `**/ui/api/v1/threads/${threadID}`;

type Job = Record<string, unknown>;

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function openThread(page: Page, fixture: Runtime, jobs: Job[], status = 'done') {
  const thread = { id: threadID, title: 'Fix the footer', status, created_at: created, updated_at: created };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(detailPage, (route) => route.fulfill({ json: { thread, jobs } }));
  await page.goto(fixture.url);
  const token = page.getByLabel('Access token', { exact: true });
  const requests = page.getByRole('heading', { name: 'Requests', exact: true });
  await expect(token.or(requests)).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

const attempt = (id: string, extra: Record<string, unknown>): Job => ({
  id, created_at: created, updated_at: created, changes, specification: { repository: 'site', task: 'Fix the footer' }, ...extra,
});

// top returns where a visible element sits on the page, so the test reads the layout the owner sees top-down.
async function top(locator: Locator): Promise<number> {
  const box = await locator.boundingBox();
  if (!box) throw new Error('element is not laid out');
  return box.y;
}

test('a finished request reads what was asked, status, reply, checks, what changed, then the main action', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('finished-once', {
    status: 'succeeded',
    download: true,
    reply: 'Updated the footer links.',
  })]);
  const result = page.locator('.thread-result');
  await expect(result.locator('p.status')).toHaveText('Request status: Finished');
  await expect(result.locator('.status')).toHaveCount(1);
  const headings = await result.locator('h3').allTextContents();
  expect(headings.indexOf('What you asked for')).toBeLessThan(headings.indexOf("Agent's reply"));
  expect(headings.indexOf("Agent's reply")).toBeLessThan(headings.indexOf('What changed'));
  const download = result.getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  const save = result.getByRole('button', { name: 'Save for reuse', exact: true });
  const goal = result.locator('form[aria-label="Request goal"]');
  const followUp = page.getByRole('heading', { name: 'Continue this request', exact: true });
  await expect(goal).toBeVisible();
  const changed = result.getByRole('heading', { name: 'What changed', exact: true });
  expect(await top(changed)).toBeLessThan(await top(download));
  expect(await top(download)).toBeLessThan(await top(save));
  expect(await top(save)).toBeLessThan(await top(goal));
  expect(await top(goal)).toBeLessThan(await top(followUp));
});

test('a single finished attempt shows its status only once, in the request status line', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('single', { status: 'succeeded', download: true, reply: 'Done.' })]);
  await expect(page.locator('.thread-job')).toHaveCount(1);
  await expect(page.locator('.thread-job .status')).toHaveCount(0);
  await expect(page.locator('.thread-result .status')).toHaveCount(1);
  await expect(page.locator('.thread-result .status')).toHaveText('Request status: Finished');
});

test('a multi-attempt request still shows each attempt status', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [
    attempt('first-attempt', { status: 'succeeded', download: true, reply: 'First pass.' }),
    attempt('second-attempt', { status: 'failed', reply: 'Second pass did not finish.' }),
  ]);
  const jobs = page.locator('.thread-job');
  await expect(jobs).toHaveCount(2);
  await expect(jobs.nth(0).locator('.status')).toHaveText('Finished');
  await expect(jobs.nth(1).locator('.status')).toHaveText('Failed');
  await expect(jobs.nth(1)).toContainText('Second pass did not finish.');
});

test('a failed request keeps its status and the follow-up controls', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('failed-once', { status: 'failed', reply: 'The build broke.' })], 'failed');
  const result = page.locator('.thread-result');
  await expect(result.locator('p.status')).toHaveText('Request status: Failed');
  await expect(result.getByText('The build broke.')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toBeVisible();
});

const screenshotDir = resolve(process.cwd(), '..', '.local', 'review', 'finished-request');

// shot writes the whole request result at phone and desktop widths in light and dark colors.
async function shot(page: Page, name: string) {
  await mkdir(screenshotDir, { recursive: true });
  for (const [label, viewport] of [['1280', { width: 1280, height: 900 }], ['390', { width: 390, height: 844 }]] as const) {
    await page.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.locator('.thread-result').screenshot({ path: join(screenshotDir, `${name}-${label}-${scheme}.png`) });
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: 1280, height: 900 });
}

test('screenshots of a finished request without GitHub and a failed request', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('shot-finished', { status: 'succeeded', download: true, reply: 'Updated the footer links.' })]);
  await shot(page, 'finished-no-github');
  const second = await page.context().newPage();
  await openThread(second, fixture, [attempt('shot-failed', { status: 'failed', reply: 'The build broke.' })], 'failed');
  await shot(second, 'failed');
});
