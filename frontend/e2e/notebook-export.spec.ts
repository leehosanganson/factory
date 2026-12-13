import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// Downloading one page as Markdown and a whole notebook as a zip, against mocked folder routes.
// NOTEBOOK_EXPORT_SHOTS names a folder for screenshots of the two controls at 1280 and 390, in light and dark.
const shotDir = process.env.NOTEBOOK_EXPORT_SHOTS;
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.\n';
const created = '2026-12-10T09:00:00Z';
const pageControl = 'Download this page (.md)';
const notebookControl = 'Download the whole notebook (.zip)';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

// serveFolder answers the notebook list, the page list, one page and the notebook's zip.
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
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

async function signIn(page: Page): Promise<Runtime> {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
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
  await expect(page.getByRole('button', { name: pageControl, exact: true })).toBeVisible();
}

test('a page downloads as its saved Markdown file', async ({ page }) => {
  await openPage(page);
  await checkScreen(page, 'export-page', { shoot: false });
  const control = page.getByRole('button', { name: pageControl, exact: true });
  const [download] = await Promise.all([page.waitForEvent('download'), control.click()]);
  expect(download.suggestedFilename()).toBe('plan.md');
  expect(await readFile(await download.path(), 'utf8')).toBe(pageText);
  if (shotDir) {
    await cropScreen(page, page.locator('.page-tools'), 'export-page', { dir: shotDir, dark: true });
  }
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
    await cropScreen(page, page.locator('.notebook-download'), 'export-notebook', { dir: shotDir, dark: true });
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
  await expect(page.getByRole('alert')).toContainText('This page no longer exists. Reload the notebook.');
  await expect(page.getByRole('button', { name: notebookControl, exact: true })).toBeEnabled();
  expect(saved).toBe(false);
});
