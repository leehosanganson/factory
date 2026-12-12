import { expect, test } from '@playwright/test';
import type { Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';

// The Working on list on the Notebooks page, against mocked routes. The list is read only: it links each
// hand-off to its notebook, or to its review when its changes wait for a decision.
async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

const notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
const handOffs = [
  { notebook: 'house-plan', job_id: 'job-running-1', thread_id: 'thread-1', status: 'running', changes_waiting: false, kept: false },
  { notebook: 'house-plan', job_id: 'job-review-1', thread_id: 'thread-2', status: 'succeeded', changes_waiting: true, kept: false },
];

async function serveFolder(route: Route, hand_offs: unknown[]) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks } });
  if (path === '/working') return route.fulfill({ json: { hand_offs } });
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
}

async function openNotebooks(page: import('@playwright/test').Page, hand_offs: unknown[]) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveFolder(route, hand_offs));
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
  await expect(page.getByRole('heading', { name: 'Working on', exact: true, level: 2 })).toBeVisible();
  await expect(list.getByRole('link', { name: 'House renovation plan', exact: true })).toHaveAttribute('href', '#notebook/house-plan');
  await expect(list).toContainText('The agent is working on it.');
  const review = list.getByRole('link', { name: 'House renovation plan: changes ready to review', exact: true });
  await expect(review).toHaveAttribute('href', /house-plan.*job-review-1|job-review-1/);
  await checkScreen(page, 'working-on', { dark: true });
});

test('the Working on list says so when nothing is being worked on', async ({ page }) => {
  await openNotebooks(page, []);
  await expect(page.getByText('Nothing is being worked on right now.', { exact: true })).toBeVisible();
});
