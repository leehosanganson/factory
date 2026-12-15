import { visitPage } from './navigation.js';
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
function shots() {
  return process.env.POLISH_SHOTS ?? 'test-results/polish-shots';
}

async function capture(page: Page, label: string, name: string) {
  await mkdir(shots(), { recursive: true });
  await page.screenshot({ path: `${shots()}/${name}-${label}.png` });
}

async function openTasks(page: Page, width: number) {
  await mkdir(shots(), { recursive: true });
  const fixture = await runtime();
  await page.setViewportSize({ width, height: 844 });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('region', { name: 'Helper sessions' })).toBeVisible();
}

test('the Tasks and schedules selects are at least 44px tall on a phone', async ({ page }) => {
  await openTasks(page, 390);
  const selects = page.locator('select:visible');
  expect(await selects.count()).toBeGreaterThan(0);
  for (const select of await selects.all()) {
    const box = await select.boundingBox();
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
  await page.locator('form', { has: page.locator('select') }).first().screenshot({ path: `${shots()}/tasks-selects-phone.png` });
});

test('Helper sessions on a phone stack into labelled cards with no clipped cells', async ({ page }) => {
  await openTasks(page, 390);
  const panel = page.getByRole('region', { name: 'Helper sessions' });
  await panel.locator('summary').click();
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
  await expect(panel.getByRole('table')).toHaveCount(1);
  await expect(panel.getByRole('rowgroup')).toHaveCount(2);
  await expect(panel.getByRole('columnheader')).toHaveCount(6);
  expect(await panel.getByRole('row').count()).toBeGreaterThanOrEqual(2);
  expect(await panel.getByRole('cell').count()).toBeGreaterThanOrEqual(6);
  // A taller viewport keeps the first three cards inside the captured area, which a 844px phone viewport would cut.
  await page.setViewportSize({ width: 390, height: 1200 });
  await panel.evaluate((el) => el.scrollIntoView({ block: 'start' }));
  const top = await panel.boundingBox();
  const third = await panel.locator('.worker-session-table tbody tr').nth(2).boundingBox();
  await page.screenshot({ path: `${shots()}/worker-sessions-phone.png`, clip: { x: top?.x ?? 0, y: top?.y ?? 0, width: top?.width ?? 390, height: (third?.y ?? 0) + (third?.height ?? 0) - (top?.y ?? 0) } });
});

test('Helper sessions start folded away, below the schedules', async ({ page }) => {
  await openTasks(page, 390);
  const panel = page.getByRole('region', { name: 'Helper sessions' });
  const summary = panel.locator('summary');
  await expect(summary).toContainText(/Helper sessions \(\d+\+?\)/);
  await expect(panel.locator('details')).not.toHaveAttribute('open', '');
  await expect(panel.locator('.worker-session-table')).toBeHidden();
  const box = await summary.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  // The chevron marker is drawn with a border, so a visible border width shows it is there.
  expect(await summary.evaluate((el) => getComputedStyle(el, '::after').borderBottomWidth)).toBe('2px');
  const schedules = await page.getByRole('region', { name: 'Schedules', exact: true }).boundingBox();
  expect(schedules?.y ?? 0).toBeLessThan(box?.y ?? 0);
  await summary.click();
  await expect(panel.locator('.worker-session-table')).toBeVisible();
  const pageScroll = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(pageScroll).toBeLessThanOrEqual(390);
});

test('Tasks and schedules on a desktop is captured for the polish record', async ({ page }) => {
  await openTasks(page, 1280);
  await page.getByRole('region', { name: 'Helper sessions' }).locator('summary').click();
  await page.getByRole('region', { name: 'Helper sessions' }).evaluate((el) => el.scrollIntoView({ block: 'start' }));
  await page.getByRole('region', { name: 'Helper sessions' }).screenshot({ path: `${shots()}/tasks-worker-sessions-desktop.png` });
});
