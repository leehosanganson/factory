import { colour } from './colours.js';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile, stat } from 'node:fs/promises';
import { mkdirSync } from 'node:fs';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// Downloading one page as Markdown and a whole notebook as a zip, and printing a page, against mocked folder routes.
// NOTEBOOK_EXPORT_SHOTS names a folder for screenshots of the two controls at 1280 and 390, in light and dark.
const shotDir = process.env.NOTEBOOK_EXPORT_SHOTS;
// printShotDir receives the print-media screenshots and the page.pdf() file from the print test.
const printShotDir = process.env.PRINT_SHOTS ?? resolve(process.cwd(), '..', '.local', 'print-shots');
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.\n\n| Item | Contractor | Cost |\n| --- | --- | --- |\n| Cabinets | Lee Joinery | $8,400 |\n';
const created = '2026-12-10T09:00:00Z';
const pageControl = 'Download Markdown (.md)';
const wordControl = 'Download Word (.docx)';

function downloadMenu(page: Page) {
  return page.getByRole('button', { name: 'Page options', exact: true });
}
const wordType = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
const wordBody = Buffer.from('PK\u0003\u0004 word/document.xml');
const notebookControl = 'Download all notes (.zip)';
const printControl = 'Print or save as PDF';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

// serveFolder answers the notebook list, the page list, one page, the page as a Word file and the notebook's zip.
async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
  if (path === '/house-plan/download') {
    return route.fulfill({
      status: 200,
      headers: { 'content-type': 'application/zip', 'content-disposition': 'attachment; filename="house-plan.zip"' },
      body: Buffer.from('PK\u0003\u0004 pages'),
    });
  }
  if (path === '/house-plan/download/plan.docx') {
    return route.fulfill({
      status: 200,
      headers: { 'content-type': wordType, 'content-disposition': `attachment; filename="Renovation plan.docx"; filename*=UTF-8''Renovation%20plan.docx` },
      body: wordBody,
    });
  }
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

async function signIn(page: Page): Promise<Runtime> {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  return runtime;
}

async function openList(page: Page) {
  await signIn(page);
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'House renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByRole('button', { name: notebookControl, exact: true })).toBeVisible();
}

async function openPage(page: Page) {
  await signIn(page);
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(downloadMenu(page)).toBeVisible();
}

test('Download closes on Escape and outside clicks', async ({ page }) => {
  await openPage(page);
  const trigger = downloadMenu(page);
  await trigger.click();
  await expect(trigger).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Preview', exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  await trigger.click();
  await page.getByRole('heading', { level: 1 }).click();
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
});

test('a page downloads as its saved Markdown file', async ({ page }) => {
  await openPage(page);
  await checkScreen(page, 'export-page', { shoot: false });
  await downloadMenu(page).click();
  const control = page.getByRole('button', { name: pageControl, exact: true });
  const [download] = await Promise.all([page.waitForEvent('download'), control.click()]);
  expect(download.suggestedFilename()).toBe('plan.md');
  expect(await readFile(await download.path(), 'utf8')).toBe(pageText);
  if (shotDir) {
    await cropScreen(page, page.locator('.page-tools'), 'export-page', { dir: shotDir, dark: true });
  }
});

test('the page says the Word file is being prepared after its menu closes', async ({ page }) => {
  await openPage(page);
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/download/plan.docx', async (route) => {
    await held;
    await route.fulfill({ status: 200, headers: { 'content-type': wordType, 'content-disposition': 'attachment; filename="plan.docx"' }, body: wordBody });
  });
  await downloadMenu(page).click();
  await page.getByRole('button', { name: wordControl, exact: true }).click();
  await expect(page.getByRole('button', { name: wordControl, exact: true })).toHaveCount(0);
  const status = page.locator('[data-message="note"]').filter({ hasText: 'Preparing the Word file…' });
  await expect(status).toBeVisible();
  await downloadMenu(page).click();
  const formatting = page.locator('.page-tools').getByRole('button', { name: 'Formatting', exact: true });
  if (await formatting.getAttribute('aria-pressed') === 'false') { await formatting.click(); await downloadMenu(page).click(); }
  await formatting.hover();
  await expect(formatting).toHaveCSS('background-color', await colour(page, 'accent-tint'));
  const word = page.getByRole('button', { name: 'Preparing the Word file…' });
  await expect(word).toBeDisabled();
  await word.hover();
  await expect(word).toHaveCSS('color', await colour(page, 'muted'));
  await expect(word).toHaveCSS('background-color', await colour(page, 'button-off'));
  release();
  await expect(status).toHaveCount(0);
});

test('a page downloads as a Word file named after its title, and the menu closes while editing', async ({ page }) => {
  await openPage(page);
  await checkScreen(page, 'export-word', { shoot: false });
  await downloadMenu(page).click();
  const control = page.getByRole('button', { name: wordControl, exact: true });
  const [request, download] = await Promise.all([
    page.waitForRequest((req) => new URL(req.url()).pathname === '/ui/api/v1/folder/notebooks/house-plan/download/plan.docx'),
    page.waitForEvent('download'),
    control.click(),
  ]);
  expect(request.method()).toBe('GET');
  expect(download.suggestedFilename()).toBe('Renovation plan.docx');
  expect(await readFile(await download.path())).toEqual(wordBody);
  await downloadMenu(page).click();
  await expect(control).toBeEnabled();
  const box = await control.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);

  await page.keyboard.press('Escape');
  await expect(page.getByLabel('Page text')).toBeVisible();
  await expect(downloadMenu(page)).toHaveAttribute('aria-expanded', 'false');
  await downloadMenu(page).click();
  await expect(control).toBeVisible();
});

test('a Word file that cannot be made shows the Factory message and saves nothing', async ({ page }) => {
  await openPage(page);
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/download/plan.docx', (route) => route.fulfill({
    status: 413,
    json: { error: { code: 'page_too_large', message: 'This page is too large to download as a Word file. Download it as Markdown (.md) instead.' } },
  }));
  let saved = false;
  page.on('download', () => { saved = true; });
  await downloadMenu(page).click();
  await page.getByRole('button', { name: wordControl, exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toContainText('This page is too large to download as a Word file.');
  await downloadMenu(page).click();
  await expect(page.getByRole('button', { name: wordControl, exact: true })).toBeEnabled();
  expect(saved).toBe(false);
});

test('a notebook downloads as one zip of its pages, and a refusal says why', async ({ page }) => {
  await openList(page);
  await checkScreen(page, 'export-notebook', { shoot: false });
  const control = page.getByRole('button', { name: notebookControl, exact: true });
  const [request, download] = await Promise.all([
    page.waitForRequest((req) => new URL(req.url()).pathname === '/ui/api/v1/folder/notebooks/house-plan/download'),
    page.waitForEvent('download'),
    control.click(),
  ]);
  expect(request.method()).toBe('GET');
  expect(download.suggestedFilename()).toBe('house-plan.zip');
  if (shotDir) {
    await cropScreen(page, control, 'export-notebook', { dir: shotDir, dark: true });
  }
});

test('a zip that cannot be made shows the Factory message and saves nothing', async ({ page }) => {
  await openList(page);
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/download', (route) => route.fulfill({
    status: 404,
    json: { error: { code: 'not_found', message: 'This page no longer exists. Reload the notebook.' } },
  }));
  let saved = false;
  page.on('download', () => { saved = true; });
  await page.getByRole('button', { name: notebookControl, exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toContainText('This page no longer exists. Reload the notebook.');
  await expect(page.getByRole('button', { name: notebookControl, exact: true })).toBeEnabled();
  expect(saved).toBe(false);
});

test('printing another notebook screen keeps the app chrome', async ({ page }) => {
  await signIn(page);
  await expect(page.getByRole('heading', { name: 'Assets', exact: true, level: 1 })).toBeVisible();
  await page.emulateMedia({ media: 'print' });
  await expect(page.getByRole('navigation', { name: 'Pages' })).toBeVisible();
  await expect(page.getByRole('complementary', { name: 'Workspace navigation', includeHidden: true })).toBeVisible();
  await expect(page.getByRole('button', { name: printControl, exact: true })).toHaveCount(0);
  await page.emulateMedia({ media: 'screen' });
});

test('a page prints or saves as PDF from the page tools', async ({ page }) => {
  await page.addInitScript(() => {
    const stub = window as unknown as { __printCalls: number };
    stub.__printCalls = 0;
    window.print = () => { stub.__printCalls += 1; };
  });
  await openPage(page);
  await checkScreen(page, 'print-page', { shoot: false });
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  const control = page.getByRole('button', { name: printControl, exact: true });
  await expect(control).toHaveAttribute('title', 'To make a PDF, choose Save as PDF as the destination in the print dialog.');
  await control.click();
  expect(await page.evaluate(() => (window as unknown as { __printCalls: number }).__printCalls)).toBe(1);

  mkdirSync(printShotDir, { recursive: true });
  // The screen view: the tools and the help line at 1280 and 390, in light and dark, with animations off and focus cleared.
  const help = downloadMenu(page);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ media: 'screen', colorScheme: scheme });
    for (const size of [{ name: '1280', width: 1280, height: 900 }, { name: '390', width: 390, height: 844 }]) {
      await page.setViewportSize({ width: size.width, height: size.height });
      await page.locator('.page-tools').scrollIntoViewIfNeeded();
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      await page.mouse.move(0, 0);
      const tools = await page.locator('.page-tools').boundingBox();
      const note = await help.boundingBox();
      if (!tools || !note) throw new Error('The page tools or the help line is not laid out');
      await page.screenshot({
        path: `${printShotDir}/screen-${scheme}-${size.name}.png`,
        animations: 'disabled',
        clip: { x: 0, y: tools.y - 12, width: size.width, height: note.y + note.height - tools.y + 24 },
      });
    }
  }
  await page.emulateMedia({ media: 'screen', colorScheme: 'light' });

  // The print view: the app chrome is gone, and the title, text and table remain.
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.emulateMedia({ media: 'print' });
  await expect(page.getByRole('navigation', { name: 'Pages' })).toBeHidden();
  await expect(page.getByRole('complementary', { name: 'Workspace navigation', includeHidden: true })).toBeHidden();
  await expect(page.locator('.page-tools')).toBeHidden();
  await expect(page.getByRole('button', { name: printControl, exact: true })).toBeHidden();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.locator('.page-body').getByText('The kitchen needs new cabinets.')).toBeVisible();
  await expect(page.locator('.page-body table')).toBeVisible();
  await expect(page.getByRole('cell', { name: '$8,400' })).toBeVisible();
  await page.screenshot({ path: `${printShotDir}/print-media-1280.png`, fullPage: true, animations: 'disabled' });
  await page.emulateMedia({ media: 'screen' });

  // Printing includes draft edits, not the app chrome.
  await page.getByLabel('Page text').fill('Draft paragraph');
  await page.emulateMedia({ media: 'print' });
  await expect(page.getByRole('navigation', { name: 'Pages' })).toBeHidden();
  await expect(page.getByLabel('Page text')).toBeHidden();
  await expect(page.locator('.page-body')).toContainText('Draft paragraph');
  await page.emulateMedia({ media: 'screen' });
  await page.getByLabel('Page text').fill('Printable page');
  await page.emulateMedia({ media: 'print' });

  const pdfPath = `${printShotDir}/page.pdf`;
  await page.pdf({ path: pdfPath, format: 'A4', printBackground: true });
  expect((await stat(pdfPath)).size).toBeGreaterThan(0);
  expect((await readFile(pdfPath)).subarray(0, 5).toString('latin1')).toBe('%PDF-');
  await page.emulateMedia({ media: 'screen' });
});

