import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A finished request that changed web pages shows a Preview for each .html or .htm change. The page is
// loaded into an empty sandbox from its own address, where the server sends a policy that allows only inline styles
// and data: pictures and fonts. The mocked route sends that same policy (internal/api/job_file.go, checked by
// internal/web/file_preview_proxy_test.go), so the browser applies it here as it does for real.
// HTML_PREVIEW_SHOTS, when set, saves the result card before and after Preview opens, and the preview panel,
// at both widths and both colour schemes under .local/html-preview-shots.
const shotDir = process.env.HTML_PREVIEW_SHOTS ? resolve(import.meta.dirname, '../../.local/html-preview-shots') : '';
const threadID = 'html-preview-thread';
const jobID = 'html-preview-job';
const created = '2026-01-01T12:00:00Z';
const pageHTML = `<!doctype html><html><head><title>Hours</title><style>h1 { color: rgb(180, 20, 20); }</style></head><body><h1>Opening hours</h1><p style="color: rgb(20, 20, 180)">Open 9 to 5.</p><script>document.body.textContent = 'A script ran'</script></body></html>`;
const externalHTML = '<!doctype html><html><head><link rel="stylesheet" href="https://preview-external.test/site.css"></head><body><h1>Visit</h1><img src="https://preview-external.test/photo.png" alt="Shop"></body></html>';
const policy = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'";
const changes = [
  { path: 'index.html', added: 2, deleted: 0 },
  { path: 'about.htm', added: 1, deleted: 1 },
  { path: 'notes.txt', added: 1, deleted: 0 },
  { path: 'logo.png', added: 0, deleted: 0, binary: true },
];

type Options = { overrides?: Record<string, unknown>; failAbout?: boolean; indexBody?: string };

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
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
  // Without comments an error line arrives late and moves the sheet under the pointer.
  await page.route(`**/ui/api/v1/threads/${threadID}/entries**`, (route: Route) => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.route((url) => url.pathname === `/ui/api/v1/jobs/${jobID}/files`, (route: Route) => {
    const query = new URL(route.request().url()).searchParams;
    const path = query.get('path');
    if (path === 'index.html' && query.get('view') === 'page') {
      return route.fulfill({
        status: 200,
        contentType: 'text/html; charset=utf-8',
        headers: { 'Content-Security-Policy': policy, 'X-Frame-Options': 'SAMEORIGIN' },
        body: indexBody,
      });
    }
    if (path === 'index.html') return route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: indexBody });
    if (path === 'about.htm' && failAbout) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'There is no file to preview for this request.' } } });
    if (path === 'about.htm') return route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: '<p>About us</p>' });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'There is no file to preview for this request.' } } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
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
  const files = changesSection.locator('.html-preview-row');
  await expect(files).toHaveCount(2);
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

test('a Preview shows the page with its own styles in an empty sandbox, and says that nothing loads', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo));
  const row = changesSection.locator('.html-preview-row').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  const panel = row.getByRole('region', { name: 'Preview of index.html' });
  await expect(panel.getByText('Scripts and external files are blocked.', { exact: true })).toBeVisible();
  const frame = panel.locator('iframe.html-preview-frame');
  await expect(frame).toHaveAttribute('sandbox', '');
  await expect(frame).toHaveAttribute('src', `/ui/api/v1/jobs/${jobID}/files?path=index.html&view=page`);
  const shown = page.frameLocator('iframe.html-preview-frame');
  await expect(shown.getByRole('heading', { name: 'Opening hours' })).toHaveCSS('color', 'rgb(180, 20, 20)');
  await expect(shown.getByText('Open 9 to 5.')).toHaveCSS('color', 'rgb(20, 20, 180)');
  await expect(shown.getByText('A script ran')).toHaveCount(0);
  await expect(row.getByRole('button', { name: 'Preview', exact: true })).toHaveAttribute('aria-expanded', 'true');
});

test('an external picture or stylesheet in a changed page is never requested', async ({ page }, testInfo) => {
  const requested: string[] = [];
  await page.route('https://preview-external.test/**', (route: Route) => {
    requested.push(route.request().url());
    return route.fulfill({ status: 200, contentType: 'image/png', body: '' });
  });
  const changesSection = await openChanges(page, await runtime(testInfo), { indexBody: externalHTML });
  const row = changesSection.locator('.html-preview-row').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.frameLocator('iframe.html-preview-frame').getByRole('heading', { name: 'Visit' })).toBeVisible();
  await page.waitForTimeout(500);
  expect(requested).toEqual([]);
});

test('Close hides the preview and returns focus to the Preview button', async ({ page }, testInfo) => {
  const changesSection = await openChanges(page, await runtime(testInfo));
  const row = changesSection.locator('.html-preview-row').filter({ hasText: 'index.html' });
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
  const row = changesSection.locator('.html-preview-row').filter({ hasText: 'about.htm' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(row.locator('[data-message="error"]')).toHaveText('The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.');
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
        const card = page.locator('.thread-block.thread-job').filter({ has: changesSection });
        const row = changesSection.locator('.html-preview-row').filter({ hasText: 'index.html' });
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
  const row = changesSection.locator('.html-preview-row').filter({ hasText: 'index.html' });
  await row.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(row.locator('iframe.html-preview-frame')).toBeVisible();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
});
