import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

async function runtime(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// Screenshots go to POLISH_SHOTS when set, otherwise to test-results.
async function capture(page: Page, label: string, name: string) {
  const folder = process.env.POLISH_SHOTS ?? 'test-results/polish-shots';
  await mkdir(folder, { recursive: true });
  await page.screenshot({ path: `${folder}/${name}-${label}.png`, fullPage: true });
}

async function openTasks(page: Page, width: number) {
  const fixture = await runtime();
  await page.setViewportSize({ width, height: 844 });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Worker sessions' })).toBeVisible();
}

test('the Tasks and schedules selects are at least 44px tall on a phone', async ({ page }) => {
  await openTasks(page, 390);
  const selects = page.locator('select');
  expect(await selects.count()).toBeGreaterThan(0);
  for (const select of await selects.all()) {
    const box = await select.boundingBox();
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
  await capture(page, 'phone', 'tasks-selects');
});

test('Worker sessions on a phone stack into labelled cards with no clipped cells', async ({ page }) => {
  await openTasks(page, 390);
  const panel = page.getByRole('region', { name: 'Worker sessions' });
  const wrap = panel.locator('.worker-session-table-wrap');
  await expect(panel.getByText('session-latest')).toBeVisible();
  const card = await wrap.boundingBox();
  for (const cell of await panel.locator('.worker-session-table td').all()) {
    const box = await cell.boundingBox();
    expect(box?.x ?? 0).toBeGreaterThanOrEqual(card?.x ?? 0);
    expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual((card?.x ?? 0) + (card?.width ?? 0) + 1);
  }
  const overflow = await wrap.evaluate((el) => el.scrollWidth - el.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  const pageScroll = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(pageScroll).toBeLessThanOrEqual(390);
  await capture(page, 'phone', 'worker-sessions');
});

test('Tasks and schedules on a desktop is captured for the polish record', async ({ page }) => {
  await openTasks(page, 1280);
  await capture(page, 'desktop', 'tasks-worker-sessions');
});
