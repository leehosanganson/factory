import { expect, test } from './fixture.js';
import type { Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// The Working on list on the Notebooks page, against mocked routes. The list is read only: it links each
// hand-off to its notebook, or to its review when its changes wait for a decision.
async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

const notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
const handOffs = [
  { notebook: 'house-plan', job_id: 'job-running-1', thread_id: 'thread-1', status: 'running', changes_waiting: false, request: 'Price the kitchen tiles' },
  { notebook: 'house-plan', job_id: 'job-queued-1', thread_id: 'thread-3', status: 'queued', changes_waiting: false, request: 'Draft the bathroom list' },
  { notebook: 'house-plan', job_id: 'job-review-1', thread_id: 'thread-2', status: 'succeeded', changes_waiting: true, request: 'Compare two roofers' },
];

// A count summary of every hand-off the list reads, as the server reports it. Omitted counts leave the line out.
type Counts = { total: number; running: number; ready_to_review: number; finished: number; failed: number; partial: boolean };
const mixedCounts: Counts = { total: 4, running: 2, ready_to_review: 1, finished: 0, failed: 1, partial: false };
const summary = (page: import('@playwright/test').Page) => page.locator('.working-summary');

async function serveFolder(route: Route, hand_offs: unknown[], failWorking: () => boolean = () => false, more = false, counts?: Counts) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks } });
  if (path === '/working') {
    if (failWorking()) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
    return route.fulfill({ json: counts ? { hand_offs, more, counts } : { hand_offs, more } });
  }
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
}

async function openNotebooks(page: import('@playwright/test').Page, hand_offs: unknown[], failWorking: () => boolean = () => false, more = false, counts?: Counts) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveFolder(route, hand_offs, failWorking, more, counts));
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
  const running = list.locator('li').filter({ hasText: 'Working' });
  await expect(running.getByRole('link', { name: 'Price the kitchen tiles', exact: true })).toHaveAttribute('href', '#notebook/house-plan');
  await expect(running.locator('.working-notebook')).toHaveText('House renovation plan');
  const queued = list.locator('li').filter({ hasText: 'Queued' });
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
  // A later read adds the queued hand-off and drops the finished one, without a reload.
  await page.route('**/ui/api/v1/folder/notebooks/working**', (route) => route.fulfill({ json: { hand_offs: handOffs.slice(1, 2), more: false } }));
  await expect(page.getByRole('heading', { name: 'Working on (1)', exact: true, level: 2 })).toBeVisible();
  await expect(page.getByRole('list', { name: 'Working on', exact: true }).getByRole('link', { name: 'Draft the bathroom list', exact: true })).toBeVisible({ timeout: 15000 });
  await expect(page.getByRole('link', { name: 'Price the kitchen tiles', exact: true })).toHaveCount(0);
});

test('a failed refresh keeps the last list and says so until Try again works', async ({ page }) => {
  let failing = false;
  await openNotebooks(page, handOffs, () => failing);
  const list = page.getByRole('list', { name: 'Working on', exact: true });
  await expect(page.getByRole('heading', { name: 'Working on (3)', exact: true, level: 2 })).toBeVisible();
  failing = true;
  await expect(page.locator('[data-message="error"]')).toContainText('Could not load what is being worked on.', { timeout: 15000 });
  await expect(list.locator('li')).toHaveCount(3);
  failing = false;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  await expect(list.locator('li')).toHaveCount(3);
});

test('the Working on list does not read while the tab is hidden', async ({ page }) => {
  await page.addInitScript(`
    let hidden = false;
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
    window.__setHidden = (value) => { hidden = value; document.dispatchEvent(new Event('visibilitychange')); };
  `);
  await openNotebooks(page, handOffs);
  // Hide the tab before counting, so a refresh tick that lands while the route is being set up is not counted.
  await page.evaluate('window.__setHidden(true)');
  let reads = 0;
  await page.route('**/ui/api/v1/folder/notebooks/working**', (route) => {
    reads += 1;
    return route.fulfill({ json: { hand_offs: handOffs, more: false } });
  });
  // Two refresh ticks pass while the tab is hidden.
  await page.waitForTimeout(11000);
  expect(reads).toBe(0);
  await page.evaluate('window.__setHidden(false)');
  await expect.poll(() => reads, { timeout: 12000 }).toBeGreaterThan(0);
});

test('the Working on list never has two reads in flight', async ({ page }) => {
  await openNotebooks(page, handOffs);
  let inFlight = 0;
  let maxInFlight = 0;
  let reads = 0;
  await page.route('**/ui/api/v1/folder/notebooks/working**', async (route) => {
    reads += 1;
    inFlight += 1;
    maxInFlight = Math.max(maxInFlight, inFlight);
    // Slower than two refresh ticks, so a tick that does not wait for this read would overlap it.
    await new Promise((resolve) => setTimeout(resolve, 7000));
    inFlight -= 1;
    await route.fulfill({ json: { hand_offs: handOffs, more: false } });
  });
  await expect.poll(() => reads, { timeout: 15000 }).toBeGreaterThan(0);
  await page.waitForTimeout(8000);
  expect(maxInFlight).toBe(1);
});

test('Working on is left out when nothing is being worked on', async ({ page }) => {
  await openNotebooks(page, []);
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: /^Working on/, level: 2 })).toHaveCount(0);
  await expect(page.getByText('Nothing is being worked on right now.', { exact: true })).toHaveCount(0);
});

test('Working on still shows its count line when every hand-off has finished', async ({ page }) => {
  await openNotebooks(page, [], () => false, false, { total: 3, running: 0, ready_to_review: 0, finished: 3, failed: 0, partial: false });
  await expect(page.getByRole('heading', { name: 'Working on (0)', exact: true, level: 2 })).toBeVisible();
  await expect(page.getByText('Nothing is being worked on right now.', { exact: true })).toBeVisible();
});

test('a hand-off without request text is labelled with its notebook name', async ({ page }) => {
  await openNotebooks(page, [{ notebook: 'house-plan', job_id: 'job-blank-1', thread_id: 'thread-4', status: 'queued', changes_waiting: false, request: '' }]);
  const item = page.getByRole('list', { name: 'Working on', exact: true }).locator('li');
  await expect(item.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await expect(item.locator('.working-notebook')).toHaveCount(0);
});

test('the Working on line counts running, finished and failed hand-offs, and links to the failed requests', async ({ page }) => {
  await openNotebooks(page, handOffs, () => false, false, mixedCounts);
  await expect(summary(page)).toHaveText('2 of 4 hand-offs are still running; 1 is ready to review; 1 failed or stopped. See failed requests');
  await expect(summary(page).getByRole('link', { name: 'See failed requests', exact: true })).toHaveAttribute('href', '#threads-title');
});

test('the Working on line says when all hand-offs finished', async ({ page }) => {
  await openNotebooks(page, [], () => false, false, { total: 3, running: 0, ready_to_review: 0, finished: 3, failed: 0, partial: false });
  await expect(summary(page)).toHaveText('All 3 hand-offs finished');
});

test('the Working on line uses the singular verb for one hand-off still running', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(0, 1), () => false, false, { total: 2, running: 1, ready_to_review: 1, finished: 0, failed: 0, partial: false });
  await expect(summary(page)).toHaveText('1 of 2 hand-offs is still running; 1 is ready to review');
});

test('the Working on line uses plural failures when some have failed and none are running', async ({ page }) => {
  await openNotebooks(page, [], () => false, false, { total: 3, running: 0, ready_to_review: 0, finished: 1, failed: 2, partial: false });
  await expect(summary(page)).toHaveText('1 of 3 hand-offs finished; 2 failed or stopped. See failed requests');
});

test('the Working on line says hand-offs are ready to review when none is running', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(2, 3), () => false, false, { total: 3, running: 0, ready_to_review: 2, finished: 1, failed: 0, partial: false });
  await expect(summary(page)).toHaveText('1 of 3 hand-offs finished; 2 are ready to review');
});

test('the Working on line says ready to review when only ready hand-offs are counted', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(2, 3), () => false, false, { total: 2, running: 0, ready_to_review: 2, finished: 0, failed: 0, partial: false });
  await expect(summary(page)).toHaveText('2 of 2 hand-offs are ready to review');
});

test('the Working on line says at least when the count is partial', async ({ page }) => {
  await openNotebooks(page, [], () => false, true, { total: 2, running: 0, ready_to_review: 0, finished: 2, failed: 0, partial: true });
  await expect(summary(page)).toHaveText('At least 2 hand-offs finished');
});

test('the Working on line is left out when there is one hand-off or none', async ({ page }) => {
  await openNotebooks(page, handOffs.slice(0, 1), () => false, false, { total: 1, running: 1, ready_to_review: 0, finished: 0, failed: 0, partial: false });
  await expect(page.getByRole('heading', { name: 'Working on (1)', exact: true, level: 2 })).toBeVisible();
  await expect(summary(page)).toHaveCount(0);
});

test('the Working on line follows the list as hand-offs finish', async ({ page }) => {
  await openNotebooks(page, handOffs, () => false, false, mixedCounts);
  await expect(summary(page)).toHaveText('2 of 4 hand-offs are still running; 1 is ready to review; 1 failed or stopped. See failed requests');
  await page.route('**/ui/api/v1/folder/notebooks/working**', (route) => route.fulfill({
    json: { hand_offs: [], more: false, counts: { total: 3, running: 0, ready_to_review: 0, finished: 3, failed: 0, partial: false } },
  }));
  await expect(summary(page)).toHaveText('All 3 hand-offs finished', { timeout: 15000 });
});

test('the Working on line fits at 390 and 1280, in light and dark', async ({ page }) => {
  const shotDir = resolve(process.cwd(), '..', '.local', 'handoff-count-shots');
  await openNotebooks(page, handOffs, () => false, false, mixedCounts);
  await expect(summary(page)).toBeVisible();
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await checkScreen(page, 'handoff-count', { dark: true, dir: shotDir });
});
