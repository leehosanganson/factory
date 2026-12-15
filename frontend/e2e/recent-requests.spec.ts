import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Recent requests on Tasks and schedules shows the 10 newest requests first, and Show more requests adds 10 more
// each press, so a long history does not make the page very long. The job listing is mocked with 25 requests, oldest first
// as the server sends them.
const total = 25;
const jobs = Array.from({ length: total }, (_, index) => {
  const at = new Date(Date.UTC(2026, 11, 1, 9, index)).toISOString();
  return { id: `00000000-0000-4000-8000-${String(index + 1).padStart(12, '0')}`, status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'fixture', task: `Task number ${index + 1}\nMore detail` } };
});
const label = (n: number) => `Task number ${n}`;

async function runtime(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Recent requests', exact: true })).toBeVisible();
}

const panel = (page: Page) => page.locator('.jobs-panel');
const titles = (page: Page) => panel(page).locator('.job-link');

test('Recent requests shows the 10 newest, then 10 more each time Show more requests is pressed', async ({ page }) => {
  await openTasks(page);
  await expect(titles(page)).toHaveCount(10);
  await expect(titles(page).first()).toHaveText(label(25));
  await expect(titles(page).last()).toHaveText(label(16));
  const status = panel(page).getByRole('status').filter({ hasText: 'Showing' });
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
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(titles(page)).toHaveCount(4);
  await expect(titles(page).first()).toHaveText(label(4));
  await expect(panel(page).getByRole('button', { name: 'Show more requests' })).toHaveCount(0);
  await expect(panel(page).getByText(/^Showing/)).toHaveCount(0);
});
