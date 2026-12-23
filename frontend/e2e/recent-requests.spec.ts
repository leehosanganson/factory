import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Recent requests on Tasks and schedules is open at the top while a request needs recovery, and otherwise a fold at the bottom. It shows the 10 newest requests first, and Show more requests adds 10 more
// each press, so a long history does not make the page very long. The job listing is mocked with 25 requests, oldest first
// as the server sends them. Each row has the shape the real list sends the operator: the task's first line as title
// on the operator's own requests, and who sent it. The list never carries the task itself.
const total = 25;
const jobs = Array.from({ length: total }, (_, index) => {
  const at = new Date(Date.UTC(2026, 11, 1, 9, index)).toISOString();
  return { id: `00000000-0000-4000-8000-${String(index + 1).padStart(12, '0')}`, status: 'succeeded', created_at: at, updated_at: at, title: `Task number ${index + 1}`, submitter_name: 'Operator' };
});
const label = (n: number) => `Task number ${n}`;

// The list is open only while a request needs recovery.
test.beforeEach(({ page }) => page.route('**/ui/api/v1/operations', (route) => route.fulfill({ json: { recovery_needed: 1, running: 0 } })));

async function runtime(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function openTasks(page: Page) {
  const fixture = await runtime();
  await page.route('**/ui/api/v1/jobs?**', (route: Route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    return route.fulfill({ json: { jobs, has_more: false } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('heading', { name: 'Recent requests', exact: true })).toBeVisible();
}

const panel = (page: Page) => page.locator('.jobs-panel');
const titles = (page: Page) => panel(page).locator('.job-link');

test('Recent requests shows the 10 newest, then 10 more each time Show more requests is pressed', async ({ page }) => {
  await openTasks(page);
  await expect(titles(page)).toHaveCount(10);
  await expect(titles(page).first()).toHaveText(label(25));
  await expect(titles(page).last()).toHaveText(label(16));
  const status = panel(page).locator('[data-message="note"]').filter({ hasText: 'Showing' });
  await expect(status).toHaveText('Showing 10 of 25 requests.');

  const more = panel(page).getByRole('button', { name: 'Show more requests', exact: true });
  await more.click();
  await expect(titles(page)).toHaveCount(20);
  await expect(titles(page).nth(10)).toHaveText(label(15));
  await expect(status).toHaveText('Showing 20 of 25 requests.');
  await expect(more).toBeFocused();

  await more.click();
  await expect(titles(page)).toHaveCount(25);
  await expect(titles(page).last()).toHaveText(label(1));
  await expect(status).toHaveText('Showing 25 of 25 requests.');
  await expect(more).toHaveCount(0);
  await expect(titles(page).nth(20)).toBeFocused();
});

test('on a 360px phone Show more requests is tall enough to tap and the page does not scroll sideways', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 740 });
  await openTasks(page);
  await expect(titles(page)).toHaveCount(10);
  const more = panel(page).getByRole('button', { name: 'Show more requests', exact: true });
  expect((await more.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
});

test('a short history shows every request and no Show more requests button', async ({ page }) => {
  const fixture = await runtime();
  await page.route('**/ui/api/v1/jobs?**', (route: Route) => route.request().method() === 'GET' ? route.fulfill({ json: { jobs: jobs.slice(0, 4), has_more: false } }) : route.fallback());
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(titles(page)).toHaveCount(4);
  await expect(titles(page).first()).toHaveText(label(4));
  await expect(panel(page).getByRole('button', { name: 'Show more requests' })).toHaveCount(0);
  await expect(panel(page).getByText(/^Showing/)).toHaveCount(0);
});

test('each row shows one short time, with both full dates in its tooltip', async ({ page }) => {
  const updated_at = new Date(Date.now() - 12 * 60000).toISOString();
  const created_at = new Date(Date.now() - 90 * 60000).toISOString();
  const fixture = await runtime();
  await page.route('**/ui/api/v1/jobs?**', (route: Route) => route.request().method() === 'GET' ? route.fulfill({ json: { jobs: [{ ...jobs[0], created_at, updated_at }], has_more: false } }) : route.fallback());
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  const time = panel(page).locator('.job-row time');
  await expect(time).toHaveText('12m ago');
  await expect(time).toHaveAttribute('datetime', updated_at);
  const [sent, updated] = await page.evaluate((dates) => dates.map((value) => new Date(value).toLocaleString()), [created_at, updated_at]);
  await expect(time).toHaveAttribute('title', `Sent ${sent} · Updated ${updated}`);
});

test('a request someone else sent is named by who sent it and when, not by its private task', async ({ page }) => {
  const fixture = await runtime();
  const at = new Date(Date.UTC(2026, 11, 2, 9, 30)).toISOString();
  const others = [{ id: '00000000-0000-4000-8000-000000000099', status: 'running', created_at: at, updated_at: at, submitter_name: 'Alice' }, jobs[0]];
  await page.route('**/ui/api/v1/jobs?**', (route: Route) => route.request().method() === 'GET' ? route.fulfill({ json: { jobs: others, has_more: false } }) : route.fallback());
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(titles(page)).toHaveCount(2);
  await expect(titles(page).first()).toHaveText(label(1));
  const shown = await page.evaluate((value) => new Date(value).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }), at);
  await expect(titles(page).last()).toHaveText(`Request by Alice, ${shown}`);
});

test('a finished run reads as the board does: only the newest run of a request carries its state', async ({ page }) => {
  const fixture = await runtime();
  const row = (n: number, fields: object) => ({ ...jobs[n], ...fields });
  const listed = [
    row(0, {}),
    row(1, { request_status: 'needs_answer' }),
    row(2, { request_status: 'done' }),
    row(3, { request_status: 'done', request_closed: true }),
    row(4, { status: 'failed', request_status: 'done' }),
    row(5, { status: 'canceled', request_status: 'done' }),
    row(6, { status: 'running', request_status: 'need_attention' }),
    row(7, { status: 'queued', request_status: 'in_progress' }),
    row(8, { status: 'running', request_status: 'in_progress' }),
  ];
  await page.route('**/ui/api/v1/jobs?**', (route: Route) => route.request().method() === 'GET' ? route.fulfill({ json: { jobs: listed, has_more: false } }) : route.fallback());
  // Opening a run names the same state as its row.
  await page.route(`**/ui/api/v1/jobs/${jobs[1].id}`, (route: Route) => route.fulfill({ json: { ...jobs[1], submitted_by: 'operator', recovery_state: 'not_needed' } }));
  await page.route(`**/ui/api/v1/jobs/${jobs[1].id}/history**`, (route: Route) => route.fulfill({ json: { job_id: jobs[1].id, events: [], truncated: false } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(panel(page).locator('.job-row .status-chip')).toHaveText(['Working', 'Queued', 'Needs you', 'Stopped', 'Run failed', 'Done', 'Ready to review', 'Needs you', 'Done']);
  await panel(page).getByRole('link', { name: label(2), exact: true }).click();
  await expect(page.locator('#detail .detail-grid > div').filter({ hasText: 'Status' }).locator('.detail-value')).toHaveText('Needs you');
});

test.describe('with nothing to recover', () => {
  test.beforeEach(({ page }) => page.route('**/ui/api/v1/operations', (route) => route.fulfill({ json: { recovery_needed: 0, running: 0 } })));

  async function open(page: Page, answer: (route: Route) => Promise<void>) {
    const fixture = await runtime();
    await page.route('**/ui/api/v1/jobs?**', (route: Route) => route.request().method() === 'GET' ? answer(route) : route.fallback());
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    const read = page.waitForResponse('**/ui/api/v1/jobs?**');
    await visitPage(page, 'Tasks and schedules');
    await read;
    await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  }
  const heading = (page: Page) => page.getByRole('heading', { name: /^Recent requests/ });

  test('a run with no ticket can be opened from the fold above Helper sessions, and the list moves to the top when a request needs recovery', async ({ page }) => {
    await page.route(`**/ui/api/v1/jobs/${jobs[1].id}`, (route: Route) => route.fulfill({ json: { ...jobs[1], submitted_by: 'operator', recovery_state: 'not_needed' } }));
    await page.route(`**/ui/api/v1/jobs/${jobs[1].id}/history**`, (route: Route) => route.fulfill({ json: { job_id: jobs[1].id, events: [], truncated: false } }));
    await open(page, (route) => route.fulfill({ json: { jobs: jobs.slice(0, 3), has_more: false } }));
    await expect(heading(page)).toHaveText('Recent requests (3)');
    await expect(titles(page).first()).toBeHidden();
    const order = await page.locator('#jobs-title, #schedules-title, #worker-sessions-title').evaluateAll((found) => found.map((element) => element.id));
    expect(order).toEqual(['schedules-title', 'jobs-title', 'worker-sessions-title']);

    await heading(page).click();
    await titles(page).filter({ hasText: label(2) }).click();
    await expect(page.locator('#detail-title')).toHaveText(label(2));
    await page.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(titles(page).filter({ hasText: label(2) })).toBeFocused();

    await page.route('**/ui/api/v1/operations', (route) => route.fulfill({ json: { recovery_needed: 1, running: 0 } }));
    await page.getByRole('button', { name: 'Refresh', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Requests needing recovery' })).toBeVisible();
    await expect(heading(page)).toHaveCount(1);
    await expect(heading(page)).toHaveText('Recent requests');
    await expect(titles(page).first()).toBeVisible();
  });

  test('the fold has no number while older requests were not read', async ({ page }) => {
    await open(page, (route) => route.fulfill({ json: { jobs, has_more: true } }));
    await expect(heading(page)).toHaveText('Recent requests');
    await expect(titles(page).first()).toBeHidden();
  });

  test('there is no fold without requests', async ({ page }) => {
    await open(page, (route) => route.fulfill({ json: { jobs: [], has_more: false } }));
    await expect(heading(page)).toHaveCount(0);
  });

  test('a list that could not be read says so, with Try again', async ({ page }) => {
    let fail = true;
    await open(page, (route) => fail ? route.fulfill({ status: 500, json: { error: { message: 'raw server text' } } }) : route.fulfill({ json: { jobs: jobs.slice(0, 3), has_more: false } }));
    await expect(panel(page)).toContainText('Factory could not load recent requests.');
    fail = false;
    await panel(page).getByRole('button', { name: 'Try again', exact: true }).click();
    await expect(heading(page)).toHaveText('Recent requests (3)');
    await expect(panel(page)).not.toContainText('Factory could not load');
  });
});
