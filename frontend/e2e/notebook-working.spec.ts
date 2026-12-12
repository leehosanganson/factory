import { expect, test } from '@playwright/test';
import type { Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// The Working on list on the Notebooks page, against mocked routes. The list is read only: it links each
// hand-off to its notebook, or to its review when its changes wait for a decision.
async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

const notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
const handOffs = [
  { notebook: 'house-plan', job_id: 'job-running-1', thread_id: 'thread-1', status: 'running', changes_waiting: false, request: 'Price the kitchen tiles' },
  { notebook: 'house-plan', job_id: 'job-queued-1', thread_id: 'thread-3', status: 'queued', changes_waiting: false, request: 'Draft the bathroom list' },
  { notebook: 'house-plan', job_id: 'job-review-1', thread_id: 'thread-2', status: 'succeeded', changes_waiting: true, request: 'Compare two roofers' },
];

async function serveFolder(route: Route, hand_offs: unknown[], failWorking: () => boolean = () => false, more = false) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks } });
  if (path === '/working') {
    if (failWorking()) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
    return route.fulfill({ json: { hand_offs, more } });
  }
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
}

async function openNotebooks(page: import('@playwright/test').Page, hand_offs: unknown[], failWorking: () => boolean = () => false, more = false) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveFolder(route, hand_offs, failWorking, more));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
}

test('the Working on list shows active hand-offs and the changes that wait for review', async ({ page }) => {
  await openNotebooks(page, handOffs);
  const list = page.getByRole('list', { name: 'Working on', exact: true });
  await expect(page.getByRole('heading', { name: 'Working on (3)', exact: true, level: 2 })).toBeVisible();
  const running = list.locator('li').filter({ hasText: 'Working on it' });
  await expect(running.getByRole('link', { name: 'Price the kitchen tiles', exact: true })).toHaveAttribute('href', '#notebook/house-plan');
  await expect(running.locator('.working-notebook')).toHaveText('House renovation plan');
  const queued = list.locator('li').filter({ hasText: 'Waiting for a helper to pick it up.' });
  await expect(queued.getByRole('link', { name: 'Draft the bathroom list', exact: true })).toBeVisible();
  const review = list.locator('li').filter({ hasText: 'Ready to review' }).getByRole('link', { name: 'Compare two roofers', exact: true });
  await expect(review).toHaveAttribute('href', /house-plan.*job-review-1|job-review-1/);
  // Each hand-off names its own request, so rows for one notebook can be told apart.
  await expect(list.getByRole('link')).toHaveCount(3);
  await expect(list.locator('.working-notebook')).toHaveCount(3);
  await checkScreen(page, 'working-on', { dark: true });
  await cropScreen(page, page.locator('.working-on'), 'working-on', { dark: true });
});

test('the Working on heading counts the hand-offs, and marks a list that is cut short', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(0, 2), () => false, true);
  await expect(page.getByRole('heading', { name: 'Working on (2+)', exact: true, level: 2 })).toBeVisible();
});

test('the Working on list refreshes while the page is open', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(0, 1));
  await expect(page.getByRole('heading', { name: 'Working on (1)', exact: true, level: 2 })).toBeVisible();
  // A later read adds the queued hand-off and drops the finished one, without a reload.
  await page.route('**/ui/api/v1/folder/notebooks/working**', (route) => route.fulfill({ json: { hand_offs: handOffs.slice(1, 2), more: false } }));
  await expect(page.getByRole('heading', { name: 'Working on (1)', exact: true, level: 2 })).toBeVisible();
  await expect(page.getByRole('list', { name: 'Working on', exact: true }).getByRole('link', { name: 'Draft the bathroom list', exact: true })).toBeVisible({ timeout: 15000 });
  await expect(page.getByRole('link', { name: 'Price the kitchen tiles', exact: true })).toHaveCount(0);
});

test('the Working on list can be tried again after it fails to load', async ({ page }) => {
  let failing = true;
  await openNotebooks(page, handOffs, () => failing);
  await expect(page.getByRole('alert')).toContainText('Could not load what is being worked on.');
  failing = false;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('list', { name: 'Working on', exact: true })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('the Working on list says so when nothing is being worked on', async ({ page }) => {
  await openNotebooks(page, []);
  await expect(page.getByRole('heading', { name: 'Working on (0)', exact: true, level: 2 })).toBeVisible();
  await expect(page.getByText('Nothing is being worked on right now.', { exact: true })).toBeVisible();
});

test('a hand-off without request text is labelled with its notebook name', async ({ page }) => {
  await openNotebooks(page, [{ notebook: 'house-plan', job_id: 'job-blank-1', thread_id: 'thread-4', status: 'queued', changes_waiting: false, request: '' }]);
  const item = page.getByRole('list', { name: 'Working on', exact: true }).locator('li');
  await expect(item.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await expect(item.locator('.working-notebook')).toHaveCount(0);
});
