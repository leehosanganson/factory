import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// A phone is 390px wide. The page must not scroll sideways, and buttons must be
// large enough to tap with a thumb (at least 44px tall).
test.use({ viewport: { width: 390, height: 844 } });

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function expectNoSidewaysScroll(page: Page) {
  const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
}

async function expectTapSized(control: Locator) {
  await expect(control).toBeVisible();
  const box = await control.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
}

test('the sign-in page fits a phone and its controls are tap-sized', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await expectNoSidewaysScroll(page);
  const token = page.getByLabel('Access token');
  const box = await token.boundingBox();
  expect(box?.width ?? 0).toBeGreaterThan(280);
  await expectTapSized(token);
  await expectTapSized(page.getByRole('button', { name: 'Sign in' }));
});

test('the Requests page fits a phone without sideways scrolling and its key buttons are tap-sized', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expectNoSidewaysScroll(page);
  await expectTapSized(page.getByRole('button', { name: 'Refresh', exact: true }));
});
