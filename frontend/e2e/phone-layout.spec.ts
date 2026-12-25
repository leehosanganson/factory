import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A phone is 390px wide. The page must not scroll sideways, and buttons must be
// large enough to tap with a thumb (at least 44px tall).
test.use({ viewport: { width: 390, height: 844 } });

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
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

test('the Board fits a phone without sideways scrolling and its key buttons are tap-sized', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expectNoSidewaysScroll(page);
  await expectTapSized(page.getByRole('button', { name: 'Refresh', exact: true }));
});

const pageLinks = ['Inbox', 'Board', 'Assets', 'Calendar', 'Goals', 'Schedules', 'Settings'];
const pageIDs: Record<string, string> = { Board: 'requests', Assets: 'everything', Notebooks: 'everything', Schedules: 'operations', 'This week': 'digest' };
for (const scheme of ['light', 'dark'] as const) {
  test(`the drawer fits a phone with whole labels on every page, ${scheme}`, async ({ page }) => {
    const fixture = await runtime();
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    const nav = page.getByRole('complementary', { name: 'Workspace navigation' });
    const menu = page.getByRole('button', { name: 'More', exact: true });
    await menu.click();
    for (const label of pageLinks) {
      await nav.getByRole('link', { name: label, exact: true }).click();
      await menu.click();
      await expect(nav.locator('a[aria-current="page"]')).toHaveText(label);
      await expectNoSidewaysScroll(page);
      expect(await nav.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
      await expect(page.locator('.menu-drawer')).toHaveCSS('translate', 'none');
      for (const link of await nav.locator('a:not(.brand)').all()) {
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
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  for (const label of [...pageLinks, 'Notebooks', 'This week']) {
    await visitPage(page, label);
    await expect(page.locator('main h1')).toBeVisible();
    await expect(page.locator('main [data-page]')).toHaveAttribute('data-page', pageIDs[label] ?? label.toLowerCase());
    await page.waitForLoadState('networkidle');
    await expectFieldsAtLeast16px(page);
  }
});

test('page links and the brand are at least 44px wide and tall on a phone', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('complementary', { name: 'Workspace navigation' }).getByRole('link', { name: 'Settings', exact: true })).toBeVisible();
  // The project links arrive a moment after the page links.
  const projects = page.getByRole('navigation', { name: 'Projects' }).getByRole('link');
  await expect(projects.first()).toBeVisible();
  const links = await page.getByRole('complementary', { name: 'Workspace navigation' }).getByRole('link').all();
  expect(links).toHaveLength(pageLinks.length + 1 + await projects.count());
  for (const link of links) {
    const box = await link.boundingBox();
    expect(box?.width ?? 0).toBeGreaterThanOrEqual(44);
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
});
