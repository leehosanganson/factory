import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Screenshots for the phone layout tidy: the top navigation, the Tasks and schedules page top, and the
// Working on list, at 1280 and 390 wide in light and dark. They are written only when TIDY_SHOT_DIR is set.
const shotDir = process.env.TIDY_SHOT_DIR;

async function runtime(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

const notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
const handOffs = [
  { notebook: 'house-plan', job_id: 'job-running-1', thread_id: 'thread-1', status: 'running', changes_waiting: false, request: 'Price the kitchen tiles and list two suppliers near the old house' },
  { notebook: 'house-plan', job_id: 'job-queued-1', thread_id: 'thread-3', status: 'queued', changes_waiting: false, request: 'Draft the bathroom list' },
  { notebook: 'house-plan', job_id: 'job-review-1', thread_id: 'thread-2', status: 'succeeded', changes_waiting: true, request: 'Compare two roofers' },
];

async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks } });
  if (path === '/working') return route.fulfill({ json: { hand_offs: handOffs } });
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
}

async function signIn(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`tidy screenshots at ${width} wide, ${scheme}`, async ({ page }) => {
      test.skip(!shotDir, 'TIDY_SHOT_DIR is not set');
      const fixture = await runtime();
      const dir = `${shotDir}`;
      await mkdir(dir, { recursive: true });
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.emulateMedia({ colorScheme: scheme });
      await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
      await signIn(page, fixture);

      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
      await expect(page.getByRole('region', { name: 'Helper sessions' }).locator('summary')).toBeVisible();
      await page.locator('header.topbar').screenshot({ path: `${dir}/nav-${width}-${scheme}.png` });
      await page.screenshot({ path: `${dir}/tasks-${width}-${scheme}.png` });

      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
      const list = page.locator('section.working-on');
      await expect(list.getByRole('list', { name: 'Working on', exact: true })).toBeVisible();
      await list.screenshot({ path: `${dir}/working-on-${width}-${scheme}.png` });
    });
  }
}
