import { expect, test } from '@playwright/test';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import type { Runtime } from './runtime.js';

// A finished request that changed web pages shows a Preview for each .html or .htm change. The page is
// loaded into an empty sandbox with a policy that blocks every request except inline styles and data: pictures
// and fonts, so the mocked responses below are the only content the preview sees.
// HTML_PREVIEW_SHOTS, when set, saves the result card before and after Preview opens, and the preview panel,
// at both widths and both colour schemes under .local/html-preview-shots.
const shotDir = process.env.HTML_PREVIEW_SHOTS ? resolve(import.meta.dirname, '../../.local/html-preview-shots') : '';
const threadID = 'html-preview-thread';
const jobID = 'html-preview-job';
const created = '2026-01-01T12:00:00Z';
const pageHTML = '<!doctype html><html><head><title>Hours</title></head><body><h1>Opening hours</h1><p>Open 9 to 5.</p></body></html>';
const externalHTML = '<!doctype html><html><head><link rel="stylesheet" href="https://preview-external.test/site.css"></head><body><h1>Visit</h1><img src="https://preview-external.test/photo.png" alt="Shop"></body></html>';
const policy = '<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'; img-src data:; font-src data:">';
const changes = [
  { path: 'index.html', added: 2, deleted: 0 },
  { path: 'about.htm', added: 1, deleted: 1 },
  { path: 'notes.txt', added: 1, deleted: 0 },
  { path: 'logo.png', added: 0, deleted: 0, binary: true },
];

type Options = { overrides?: Record<string, unknown>; failAbout?: boolean; indexBody?: string };

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// openChanges signs in as the submitter, opens the mocked request and returns its change list.
// The file route answers only for paths in the change list, and fails for about.htm when failAbout is set.
async function openChanges(page: Page, fixture: Runtime, { overrides = {}, failAbout = false, indexBody = pageHTML }: Options = {}) {
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = {
    id: jobID, status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task: 'Update the opening hours page' }, reply: 'Synthetic reply.',
    download: true, changes, verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] },
    ...overrides,
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route: Route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route((url) => url.pathname === `/ui/api/v1/jobs/${jobID}/files`, (route: Route) => {
    const path = new URL(route.request().url()).searchParams.get('path');
    if (path === 'index.html') return route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: indexBody });
    if (path === 'about.htm' && failAbout) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'There is no file to preview for this request.' } } });
    if (path === 'about.htm') return route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: '<p>About us</p>' });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'There is no file to preview for this request.' } } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  return page.locator('.job-changes');
}

// cardShot saves a viewport capture clipped to the result card. The viewport is tall enough for the whole card,
// so the sandboxed frame paints in the capture; an element capture of a tall card can drop its contents.
async function cardShot(page: Page, card: Locator, name: string, scheme: string) {
  if (!shotDir) return;
  mkdirSync(shotDir, { recursive: true });
  await card.evaluate((element) => element.scrollIntoView({ block: 'start' }));
  await page.mouse.move(0, 0);
  const box = await card.boundingBox();
  if (!box) throw new Error('The result card has no box');
  const viewport = page.viewportSize();
  const height = Math.min(box.height, (viewport?.height ?? 0) - box.y);
  await page.screenshot({ path: join(shotDir, `${name}-${viewport?.width ?? 0}-${scheme}.png`), clip: { x: box.x, y: Math.max(0, box.y), width: box.width, height } });
}

async function shot(page: Page, target: Locator, name: string, scheme: string) {
  if (!shotDir) return;
  mkdirSync(shotDir, { recursive: true });
  await target.scrollIntoViewIfNeeded();
  await page.mouse.move(0, 0);
  await target.screenshot({ path: join(shotDir, `${name}-${page.viewportSize()?.width ?? 0}-${scheme}.png`) });
}

test('only changed .html and .htm pages get a Preview button', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo));
  await expect(changesSection.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
  const files = changesSection.locator('.changed-files > li');
  await expect(files).toHaveCount(4);
  await expect(files.filter({ hasText: 'index.html' }).getByRole('button', { name: 'Preview', exact: true })).toHaveCount(1);
  await expect(files.filter({ hasText: 'about.htm' }).getByRole('button', { name: 'Preview', exact: true })).toHaveCount(1);
  await expect(files.filter({ hasText: 'notes.txt' }).getByRole('button', { name: 'Preview', exact: true })).toHaveCount(0);
  await expect(files.filter({ hasText: 'logo.png' }).getByRole('button', { name: 'Preview', exact: true })).toHaveCount(0);
  await expect(changesSection.getByRole('button', { name: 'Preview', exact: true })).toHaveCount(2);
});

test('no Preview is offered when the request has no downloadable change', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo), { overrides: { download: false } });
  await expect(changesSection.locator('.changed-files')).toBeVisible();
  await expect(changesSection.getByRole('button', { name: 'Preview', exact: true })).toHaveCount(0);
});

test('a Preview loads the page into an empty sandbox with the policy and the nothing-loads note', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo));
  const row = changesSection.locator('.changed-files > li').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  const panel = row.getByRole('region', { name: 'Preview of index.html' });
  await expect(panel.getByText('Preview: index.html', { exact: true })).toBeVisible();
  await expect(panel.getByText('Preview of the changed page. Scripts are off, and nothing loads from other files or websites, so some pictures or styles may not show.', { exact: true })).toBeVisible();
  const frame = panel.locator('iframe.html-preview-frame');
  await expect(frame).toHaveAttribute('sandbox', '');
  await expect(frame).toHaveAttribute('srcdoc', /<h1>Opening hours<\/h1>/);
  await expect(page.frameLocator('iframe.html-preview-frame').getByRole('heading', { name: 'Opening hours' })).toBeVisible();
  const srcdoc = await frame.getAttribute('srcdoc');
  expect(srcdoc?.startsWith(policy)).toBe(true);
  await expect(row.getByRole('button', { name: 'Preview', exact: true })).toHaveAttribute('aria-expanded', 'true');
});

test('an external picture or stylesheet in a changed page is never requested', async ({ page }, testInfo) => {
  const requested: string[] = [];
  await page.route('https://preview-external.test/**', (route: Route) => {
    requested.push(route.request().url());
    return route.fulfill({ status: 200, contentType: 'image/png', body: '' });
  });
  const changesSection = await openChanges(page, await runtime(testInfo), { indexBody: externalHTML });
  const row = changesSection.locator('.changed-files > li').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  const frame = row.locator('iframe.html-preview-frame');
  await expect(frame).toHaveAttribute('srcdoc', /<h1>Visit<\/h1>/);
  await page.waitForTimeout(500);
  expect(requested).toEqual([]);
});

test('Close hides the preview and returns focus to the Preview button', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo));
  const row = changesSection.locator('.changed-files > li').filter({ hasText: 'index.html' });
  const previewButton = row.getByRole('button', { name: 'Preview', exact: true });
  await previewButton.click();
  await expect(row.locator('iframe.html-preview-frame')).toBeVisible();
  await row.getByRole('button', { name: 'Close preview', exact: true }).click();
  await expect(row.locator('iframe')).toHaveCount(0);
  await expect(previewButton).toBeFocused();
  await expect(previewButton).toHaveAttribute('aria-expanded', 'false');
});

test('a page that cannot be loaded shows a plain error and no preview', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo), { failAbout: true });
  const row = changesSection.locator('.changed-files > li').filter({ hasText: 'about.htm' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(row.getByRole('alert')).toHaveText('The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.');
  await expect(row.locator('iframe')).toHaveCount(0);
});

for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test.describe(`${width}px ${scheme}`, () => {
      test.use({ viewport: { width, height: 900 }, colorScheme: scheme });

      test('saves the result card before and after Preview, and the panel alone', async ({ page }, testInfo) => {
        test.skip(!shotDir, 'HTML_PREVIEW_SHOTS is not set');
        const changesSection = await openChanges(page, await runtime(testInfo));
        await page.setViewportSize({ width, height: 2000 });
        const card = page.locator('article.thread-job').filter({ has: changesSection });
        const row = changesSection.locator('.changed-files > li').filter({ hasText: 'index.html' });
        await expect(row.getByRole('button', { name: 'Preview', exact: true })).toBeVisible();
        await cardShot(page, card, 'html-preview-card-closed', scheme);
        await row.getByRole('button', { name: 'Preview', exact: true }).click();
        await expect(row.locator('iframe.html-preview-frame')).toBeVisible();
        await expect(page.frameLocator('iframe.html-preview-frame').getByRole('heading', { name: 'Opening hours' })).toBeVisible();
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(overflow).toBeLessThanOrEqual(0);
        await cardShot(page, card, 'html-preview-card-open', scheme);
        await shot(page, row.getByRole('region', { name: 'Preview of index.html' }), 'html-preview', scheme);
      });
    });
  }
}

test('the preview panel leaves no horizontal page scroll at 390px', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 900 });
  const changesSection = await openChanges(page, await runtime(testInfo));
  const row = changesSection.locator('.changed-files > li').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(row.locator('iframe.html-preview-frame')).toBeVisible();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
});
