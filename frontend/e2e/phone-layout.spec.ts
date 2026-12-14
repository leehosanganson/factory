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

// The top navigation wraps onto more rows at a phone width, so every label stays whole and inside the screen.
const pageLinks = ['Requests', 'Goals', 'Notebooks', 'This week', 'Tasks and schedules', 'Settings'];
for (const scheme of ['light', 'dark'] as const) {
  test(`the top navigation fits a phone with whole labels on every page, ${scheme}`, async ({ page }) => {
    const fixture = await runtime();
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    const nav = page.locator('nav[aria-label="Pages"]');
    for (const label of pageLinks) {
      await nav.getByRole('link', { name: label, exact: true }).click();
      await expect(nav.locator('a[aria-current="page"]')).toHaveText(label);
      await expectNoSidewaysScroll(page);
      expect(await nav.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
      for (const link of await nav.getByRole('link').all()) {
        const box = await link.boundingBox();
        expect(box?.x ?? -1).toBeGreaterThanOrEqual(0);
        expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(390);
        expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
      }
    }
  });
}

// A phone browser zooms in when a field with text under 16px gets focus, which hides the rest of the form.
async function expectFieldsAtLeast16px(page: Page) {
  const small = await page.evaluate(() => [...document.querySelectorAll('input, textarea, select')]
    .filter((el) => !['checkbox', 'radio', 'hidden', 'file'].includes((el as HTMLInputElement).type) && (el as HTMLElement).offsetParent !== null)
    .map((el) => ({ name: el.getAttribute('aria-label') || el.id || el.tagName, size: parseFloat(getComputedStyle(el).fontSize) }))
    .filter((field) => field.size < 16));
  expect(small).toEqual([]);
}

test('form fields on a phone use text large enough that the browser does not zoom in', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await expectFieldsAtLeast16px(page);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  const nav = page.locator('nav[aria-label="Pages"]');
  for (const label of pageLinks) {
    await nav.getByRole('link', { name: label, exact: true }).click();
    await expect(nav.locator('a[aria-current="page"]')).toHaveText(label);
    await page.waitForLoadState('networkidle');
    await expectFieldsAtLeast16px(page);
  }
});

test('page links and the brand are at least 44px wide and tall on a phone', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Settings', exact: true })).toBeVisible();
  const links = [page.locator('.topbar .brand'), ...await page.locator('nav[aria-label="Pages"]').getByRole('link').all()];
  expect(links).toHaveLength(pageLinks.length + 1);
  for (const link of links) {
    const box = await link.boundingBox();
    expect(box?.width ?? 0).toBeGreaterThanOrEqual(44);
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
});
