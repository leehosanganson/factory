import { expect, test } from '@playwright/test';
import type { Locator, Page, Route } from '@playwright/test';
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

// spanClip is the page-coordinate box from the top of one element to the bottom of another, across the width of a
// panel, so a tall opened table can be shot in readable pieces at a phone width.
async function spanClip(top: Locator, bottom: Locator, panel: Locator, viewportWidth: number, margin = 12) {
  const start = await top.evaluate((el) => el.getBoundingClientRect().top + window.scrollY);
  const end = await bottom.evaluate((el) => el.getBoundingClientRect().bottom + window.scrollY);
  const box = await panel.evaluate((el) => {
    const rect = el.getBoundingClientRect();
    return { left: rect.left, width: rect.width };
  });
  const x = Math.max(0, box.left - margin);
  return { x, y: Math.max(0, start - margin), width: Math.min(box.width + 2 * margin, viewportWidth - x), height: end - start + 2 * margin };
}

// schedulesAndHelpersClip is the page-coordinate box that holds the Schedules panel and the Helper sessions panel, with a margin.
async function schedulesAndHelpersClip(page: Page) {
  return page.evaluate(() => {
    const rects = ['section.schedules-panel', 'section.worker-sessions-panel'].map((selector) => {
      const rect = document.querySelector(selector)!.getBoundingClientRect();
      return { top: rect.top + window.scrollY, bottom: rect.bottom + window.scrollY, left: rect.left, right: rect.right };
    });
    const margin = 16;
    const x = Math.max(0, Math.min(...rects.map((rect) => rect.left)) - margin);
    const y = Math.max(0, Math.min(...rects.map((rect) => rect.top)) - margin);
    const right = Math.min(window.innerWidth, Math.max(...rects.map((rect) => rect.right)) + margin);
    // Extra room below the panel keeps the folded control clear of the crop edge.
    const bottom = Math.max(...rects.map((rect) => rect.bottom)) + margin * 4;
    return { x, y, width: right - x, height: bottom - y };
  });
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

      // The fixture has a schedule and many helper sessions, both below the first screen. Shoot them as one full-page crop.
      const helpers = page.getByRole('region', { name: 'Helper sessions' });
      await expect(page.locator('section.schedules-panel .schedule-row').first()).toBeAttached();
      await expect(helpers.locator('summary')).toContainText(/Helper sessions \(\d+\+?\)/);
      await page.screenshot({ path: `${dir}/tasks-schedules-helpers-${width}-${scheme}.png`, fullPage: true, clip: await schedulesAndHelpersClip(page) });
      await helpers.locator('summary').click();
      await expect(helpers.locator('.worker-session-table')).toBeVisible();
      await page.screenshot({ path: `${dir}/tasks-schedules-helpers-open-${width}-${scheme}.png`, fullPage: true, clip: await schedulesAndHelpersClip(page) });
      if (width === 390) {
        // The opened table is tall at a phone width, so it is also shot in two readable pieces: the top rows and the bottom with paging.
        const rows = helpers.locator('.worker-session-table tbody tr');
        const topClip = await spanClip(helpers.locator('summary'), rows.nth(2), helpers, width);
        await page.screenshot({ path: `${dir}/tasks-helpers-open-top-${width}-${scheme}.png`, fullPage: true, clip: topClip });
        const bottomClip = await spanClip(rows.last(), helpers.getByRole('button', { name: 'Load older sessions', exact: true }), helpers, width);
        await page.screenshot({ path: `${dir}/tasks-helpers-open-bottom-${width}-${scheme}.png`, fullPage: true, clip: bottomClip });
      }

      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
      const list = page.locator('section.working-on');
      await expect(list.getByRole('list', { name: 'Working on', exact: true })).toBeVisible();
      await list.screenshot({ path: `${dir}/working-on-${width}-${scheme}.png` });
    });
  }
}
