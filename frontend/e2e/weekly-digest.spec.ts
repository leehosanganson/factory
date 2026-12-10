import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// The digest is computed on the server; these specs mock /ui/api/v1/digest so each week's content is fixed.
const thisWeek = {
  truncated: false,
  week_start: '2026-12-07',
  week_end: '2026-12-14',
  previous_week_start: '2026-11-30',
  next_week_start: '2026-12-14',
  timezone: 'UTC',
  counts: { finished: 1, needs_attention: 1, in_progress: 1, waiting: 1 },
  finished: [{ id: 'req-done', status: 'done', created_at: '2026-12-01T09:00:00Z', finished_at: '2026-12-09T10:00:00Z', title: 'Ship the login page', project: 'widget', pull_request: { url: 'https://github.com/acme/widget/pull/42', number: 42, state: 'open' } }],
  needs_attention: [{ id: 'req-answer', status: 'needs_answer', created_at: '2026-12-08T09:00:00Z', title: 'Pick a database', needs_answer: true }],
  in_progress: [{ id: 'req-work', status: 'in_progress', created_at: '2026-12-08T09:00:00Z', title: 'Refactor billing' }],
  waiting: [{ id: 'req-wait', status: 'in_progress', created_at: '2026-12-09T08:00:00Z', title: 'Update the docs' }],
};

const emptyWeek = {
  truncated: false,
  week_start: '2026-11-30',
  week_end: '2026-12-07',
  previous_week_start: '2026-11-23',
  next_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: { finished: 0, needs_attention: 0, in_progress: 0, waiting: 0 },
  finished: [],
  needs_attention: [],
  in_progress: [],
  waiting: [],
};

// openDigest signs in with the fixture token and opens This week; failFirst makes the first digest request fail with a 500.
async function openDigest(page: Page, respond: (weekStart: string | null) => object, failFirst = false) {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const requests: (string | null)[] = [];
  await page.route('**/ui/api/v1/digest**', (route: Route) => {
    const weekStart = new URL(route.request().url()).searchParams.get('week_start');
    requests.push(weekStart);
    if (failFirst && requests.length === 1) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    return route.fulfill({ json: respond(weekStart) });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'This week', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'What got done' })).toBeVisible();
  return requests;
}

test.describe('weekly digest', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 } });

  test('lists finished, needing attention, in progress and waiting requests with counts', async ({ page }) => {
    await openDigest(page, (weekStart) => (weekStart === '2026-11-30' ? emptyWeek : thisWeek));
    await expect(page.locator('.digest-counts')).toHaveText('1 finished, 1 need you, 1 in progress, 1 waiting to start');
    const finished = page.locator('#digest-finished').locator('..');
    await expect(finished.getByText('Ship the login page')).toBeVisible();
    await expect(finished).toContainText('Project widget');
    await expect(finished).toContainText('Finished Dec 9, 2026');
    await expect(finished.getByRole('link', { name: 'Pull request #42' })).toHaveAttribute('href', 'https://github.com/acme/widget/pull/42');
    await expect(finished).not.toContainText(/\b(open|merged)\b/i);
    const attention = page.locator('#digest-needs-attention').locator('..');
    await expect(attention.getByText('Pick a database')).toBeVisible();
    await expect(attention).toContainText('Needs your answer');
    await expect(page.locator('#digest-in-progress').locator('..').getByText('Refactor billing')).toBeVisible();
    await expect(page.locator('#digest-waiting-to-start').locator('..').getByText('Update the docs')).toBeVisible();
    const shotDir = process.env.DIGEST_SHOT_DIR;
    if (shotDir) await page.locator('.digest-panel').screenshot({ path: join(shotDir, 'digest-desktop.png') });
  });

  test('previous and this week move through the weeks and show the week dates', async ({ page }) => {
    const requests = await openDigest(page, (weekStart) => (weekStart === '2026-11-30' ? emptyWeek : thisWeek));
    await expect(page.locator('.digest-week')).toContainText('Dec 7, 2026');
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toContainText('Nov 30, 2026');
    await expect(page.locator('.digest-counts')).toHaveText('0 finished, 0 need you, 0 in progress');
    await expect(page.getByText('Nothing happened in this week')).toBeVisible();
    const shotDir = process.env.DIGEST_SHOT_DIR;
    if (shotDir) await page.locator('.digest-panel').screenshot({ path: join(shotDir, 'digest-previous-week.png') });
    await page.getByRole('button', { name: 'This week' }).click();
    await expect(page.locator('.digest-week')).toContainText('Dec 7, 2026');
    await expect(page.locator('.digest-counts')).toHaveText('1 finished, 1 need you, 1 in progress, 1 waiting to start');
    expect(requests).toContain('2026-11-30');
    expect(requests.slice(-1)[0]).toBeNull();
  });

  test('copy as text puts titles and pull request links on the clipboard', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page, () => thisWeek);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.getByRole('status').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('1 finished, 1 need you, 1 in progress, 1 waiting to start');
    expect(text).toContain('Ship the login page');
    expect(text).toContain('https://github.com/acme/widget/pull/42');
    expect(text).toContain('Pick a database');
    expect(text).toContain('Refactor billing');
    expect(text).toContain('Update the docs');
  });

  test('a truncated scan says older requests may be missing', async ({ page }) => {
    await openDigest(page, () => ({ ...thisWeek, truncated: true }));
    await expect(page.getByText('Only the most recent requests were checked')).toBeVisible();
  });

  test('an empty week says so plainly', async ({ page }) => {
    await openDigest(page, () => emptyWeek);
    await expect(page.getByText('Nothing happened in this week')).toBeVisible();
    await expect(page.locator('.digest-counts')).toHaveText('0 finished, 0 need you, 0 in progress');
    await expect(page.locator('.digest-list')).toHaveCount(0);
    const shotDir = process.env.DIGEST_SHOT_DIR;
    if (shotDir) await page.locator('.digest-panel').screenshot({ path: join(shotDir, 'digest-empty-week.png') });
  });

  test('a failed load offers a retry', async ({ page }) => {
    await openDigest(page, () => thisWeek, true);
    await expect(page.getByRole('alert')).toContainText('Could not load this week');
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect(page.locator('.digest-counts')).toHaveText('1 finished, 1 need you, 1 in progress, 1 waiting to start');
  });
});

test.describe('weekly digest on a phone', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 390, height: 844 } });

  test('stacks without horizontal scroll and keeps tap targets at least 44px', async ({ page }) => {
    await openDigest(page, () => thisWeek);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    for (const name of ['Previous week', 'This week', 'Next week', 'Copy as text']) {
      const box = await page.getByRole('button', { name, exact: true }).boundingBox();
      expect(box?.height ?? 0, name).toBeGreaterThanOrEqual(44);
    }
    const link = page.getByRole('link', { name: 'Pull request #42' });
    expect((await link.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    const shotDir = process.env.DIGEST_SHOT_DIR;
    if (shotDir) await page.locator('.digest-panel').screenshot({ path: join(shotDir, 'digest-phone.png') });
  });
});
