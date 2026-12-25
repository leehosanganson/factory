import { expect } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { resolve } from 'node:path';
import { expectNoBannedNotebookWords } from './notebook-wording.js';

// Shared checks for the History and hand-off screens: no sideways scroll, 44px tap targets, the wording scan and
// screenshots at desktop and phone widths. Screenshots go to NOTEBOOK_SHOT_DIR, or to .local/notebooks-cd in the checkout.
export const screenshotDir = process.env.NOTEBOOK_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'notebooks-cd');
export const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];

export async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

// settle waits for two animation frames, so a screenshot taken right after a viewport or colour-scheme change shows
// the new layout fully painted, not a part of the page still blank from the previous frame.
export async function settle(page: Page) {
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
}

const notebookTargets = '.notebook-page button, .notebook-page a.icon-action, .notebook-page a.back-link, .notebook-page a.page-action, .notebook-page a.notebook-link, .notebook-page a.page-link, .notebook-page select, .notebook-page input';

// Desktop header controls use the compact size.
export async function expectTapTargets(page: Page, selector = notebookTargets) {
  const targets = await page.evaluate((selector) => Array.from(document.querySelectorAll<HTMLElement>(selector)).filter(element => element.getClientRects().length > 0).map((element) => ({
    label: element.textContent?.trim() || element.id || element.tagName,
    height: element.getBoundingClientRect().height,
    minimum: window.innerWidth >= 941 && element.closest('.page-head') ? 30 : 44,
  })), selector);
  expect(targets.length).toBeGreaterThan(0);
  for (const target of targets) expect(target.height, target.label).toBeGreaterThanOrEqual(target.minimum);
}

// checkScreen runs the layout, wording and (for notebook screens) tap target checks at both widths, and saves a
// screenshot per width when the state is named. A scope limits the wording scan to one region.
// tap: 'phone' checks the tap targets at the phone width only, for a screen with compact desktop controls.
// dark also repeats the checks and screenshots in the dark color scheme, saved as <state>-dark-<width>.png.
export async function checkScreen(page: Page, state: string, options: { tap?: boolean | 'phone'; shoot?: boolean; scope?: string; dir?: string; dark?: boolean } = {}) {
  const { tap = true, shoot = true, scope, dir = screenshotDir, dark = false } = options;
  const schemes: { label: string; scheme: 'light' | 'dark' }[] = [{ label: '', scheme: 'light' }];
  if (dark) schemes.push({ label: 'dark-', scheme: 'dark' });
  for (const { label, scheme } of schemes) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const size of widths) {
      await page.setViewportSize({ width: size.width, height: size.height });
      await settle(page);
      await expectNoHorizontalScroll(page);
      if (tap === true || (tap && size.width < 941)) await expectTapTargets(page);
      await expectNoBannedNotebookWords(page, scope);
      if (shoot) {
        mkdirSync(dir, { recursive: true });
        await page.screenshot({ path: `${dir}/${state}-${label}${size.name}.png`, fullPage: true, animations: 'disabled' });
      }
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
}

// cropScreen saves a screenshot of one region at each width, in light and, with dark, in the dark color scheme.
// It is named <state>-crop-<width>.png, or <state>-crop-dark-<width>.png, in the same directory as checkScreen.
export async function cropScreen(page: Page, region: Locator, state: string, options: { dir?: string; dark?: boolean } = {}) {
  const { dir = screenshotDir, dark = false } = options;
  const schemes: { label: string; scheme: 'light' | 'dark' }[] = [{ label: '', scheme: 'light' }];
  if (dark) schemes.push({ label: 'dark-', scheme: 'dark' });
  for (const { label, scheme } of schemes) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const size of widths) {
      await page.setViewportSize({ width: size.width, height: size.height });
      await region.scrollIntoViewIfNeeded();
      await settle(page);
      mkdirSync(dir, { recursive: true });
      await region.screenshot({ path: `${dir}/${state}-crop-${label}${size.name}.png` });
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
}
