import { visitPage } from './navigation.js';
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen, expectNoHorizontalScroll, settle } from './notebook-screens.js';

// Downloading one table of a saved notebook page as a CSV file, made in the browser, against mocked folder routes.
const twoTables = [
  '# Supplier comparison',
  '',
  'Two quotes for the kitchen.',
  '',
  '| Supplier | Notes | Price |',
  '| --- | --- | --- |',
  '| Lee Joinery, Ltd | Says "fast" | 8400 |',
  '| [Northwood](https://example.com/northwood) | **Oak fronts** included | -12 |',
  '| Café Müller | =SUM(A1) | -3.5 |',
  '',
  '## Next steps',
  '',
  '| Task | Owner |',
  '| --- | --- |',
  '| @mention plan | +44 team |',
  '| Fit cabinets |',
  '',
].join('\n');
const oneTable = '# Supplier comparison\n\n| Item | Cost |\n| --- | --- |\n| Cabinets | $8,400 |\n';
const bom = '﻿';
const firstCsv = `${bom}Supplier,Notes,Price\r\n"Lee Joinery, Ltd","Says ""fast""",8400\r\nNorthwood,Oak fronts included,-12\r\nCafé Müller,'=SUM(A1),-3.5\r\n`;
const secondCsv = `${bom}Task,Owner\r\n'@mention plan,'+44 team\r\nFit cabinets,\r\n`;
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const anyCsvButton = /as CSV$/;

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// openPage signs in and opens suppliers.md, whose saved text is content.
async function openPage(page: Page, content = twoTables) {
  const info = { file: 'suppliers.md', title: 'Supplier comparison', hash: sha(content), size: Buffer.byteLength(content), updated_at: created };
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: info, content } });
  });
  const runtime = await fixture();
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Supplier comparison', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Supplier comparison', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
}

async function download(page: Page, name: string): Promise<{ file: string; bytes: Buffer }> {
  const [saved] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name, exact: true }).click()]);
  return { file: saved.suggestedFilename(), bytes: await readFile(await saved.path()) };
}

test('each table on a page downloads as its own CSV file, with quoting, a BOM and formula guards', async ({ page }) => {
  await openPage(page);
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(2);

  const first = await download(page, 'Download table 1 as CSV');
  expect(first.file).toBe('suppliers-table-1.csv');
  expect(first.bytes.subarray(0, 3)).toEqual(Buffer.from([0xef, 0xbb, 0xbf]));
  expect(first.bytes).toEqual(Buffer.from(firstCsv, 'utf8'));

  const second = await download(page, 'Download table 2 as CSV');
  expect(second.file).toBe('suppliers-table-2.csv');
  expect(second.bytes).toEqual(Buffer.from(secondCsv, 'utf8'));
});

test('a page with one table says Download as CSV', async ({ page }) => {
  await openPage(page, oneTable);
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(1);
  const only = await download(page, 'Download as CSV');
  expect(only.file).toBe('suppliers-table-1.csv');
  expect(only.bytes).toEqual(Buffer.from(`${bom}Item,Cost\r\nCabinets,"$8,400"\r\n`, 'utf8'));
});

test('the CSV buttons stay out of copied text, the print view and the editor', async ({ page }) => {
  await page.addInitScript(() => {
    const copied: Record<string, string>[] = [];
    (window as unknown as { __copied: Record<string, string>[] }).__copied = copied;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        write: async (items: ClipboardItem[]) => {
          for (const item of items) {
            const out: Record<string, string> = {};
            for (const type of item.types) out[type] = await (await item.getType(type)).text();
            copied.push(out);
          }
        },
      },
    });
  });
  await openPage(page);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Copy formatted text', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied.' })).toBeVisible();
  const copied = await page.evaluate(() => (window as unknown as { __copied: Record<string, string>[] }).__copied);
  expect(copied[0]['text/html']).toContain('Lee Joinery, Ltd');
  expect(copied[0]['text/html']).not.toContain('CSV');
  expect(copied[0]['text/html']).not.toContain('<button');
  expect(copied[0]['text/plain']).toContain('Fit cabinets');
  expect(copied[0]['text/plain']).not.toContain('CSV');

  await page.emulateMedia({ media: 'print' });
  await expect(page.locator('.page-body table')).toHaveCount(2);
  await expect(page.locator('.page-body table').first()).toBeVisible();
  // The buttons are still in the page, but print hides them, so they leave the accessibility tree too.
  await expect(page.locator('.page-body .markdown-table-csv')).toHaveCount(2);
  for (const button of await page.locator('.page-body .markdown-table-csv').all()) await expect(button).toBeHidden();
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(0);
  await page.emulateMedia({ media: 'screen' });
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(2);

  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Write', exact: true }).click();
  await expect(page.getByLabel('Page text')).toBeVisible();
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(0);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Preview' }).locator('table')).toHaveCount(2);
  await expect(page.getByRole('region', { name: 'Preview' }).locator('table').first()).toBeVisible();
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(2);
  await page.getByLabel('Page text').focus();
  await expect(page.getByRole('button', { name: anyCsvButton })).toHaveCount(2);
});

test('the CSV buttons fit a 360px phone in light and dark, and pass the screen checks', async ({ page }) => {
  await openPage(page);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 360, height: 780 });
    await settle(page);
    await expectNoHorizontalScroll(page);
    for (const button of await page.getByRole('button', { name: anyCsvButton }).all()) {
      const box = await button.boundingBox();
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
      expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(360);
    }
    const results = await new AxeBuilder({ page }).include('.page-body').withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations.map((violation) => `${violation.id}: ${violation.help}`)).toEqual([]);
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.getByRole('button', { name: 'Download table 2 as CSV', exact: true }).scrollIntoViewIfNeeded();
  await checkScreen(page, 'export-csv', { dark: true });
});
