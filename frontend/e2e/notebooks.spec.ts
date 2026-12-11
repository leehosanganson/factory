import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import type { Runtime } from './runtime.js';
import { expectNoBannedNotebookWords } from './notebook-wording.js';

// The notebook screens against mocked /ui/api/v1/folder/notebooks routes. The mock keeps files
// in memory and checks base hashes the way the Worker does, so a stale save is refused for real.
// Screenshots go to NOTEBOOK_SHOT_DIR, or to .local/notebooks-b in the checkout.
const shotDir = process.env.NOTEBOOK_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'notebooks-b');
const created = '2026-12-10T09:00:00Z';
const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];
const planText = [
  '# Renovation plan',
  '',
  'The kitchen needs new **cabinets** and *careful* planning, with `code` too.',
  '',
  '- Order cabinets',
  '- Book the electrician',
  '',
  '1. Measure the room',
  '2. Get two quotes',
  '',
  '> Ask the builder about timing.',
  '',
  '```',
  'const budget = 4000;',
  '```',
  '',
  'See [the council](https://example.com/council) and [the bad link](javascript:alert(1)).',
].join('\n');

type Notebook = { title: string; pages: Record<string, string>; skipped: { file: string; problem: string }[] };
type Mock = { notebooks: Record<string, Notebook>; saves: { file: string; baseHash: string; content: string }[]; created: string[] };

const sha = (content: string) => createHash('sha256').update(content).digest('hex');

function freshMock(): Mock {
  return {
    notebooks: {
      'house-plan': {
        title: 'House renovation plan',
        pages: { 'plan.md': planText, 'budget.md': '# Budget\n\nKeep the total under 40,000.' },
        skipped: [{ file: 'archive.md', problem: 'This file is larger than 256 KB.' }],
      },
    },
    saves: [],
    created: [],
  };
}

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shot(page: Page, name: string) {
  mkdirSync(shotDir, { recursive: true });
  await page.screenshot({ path: `${shotDir}/${name}.png`, fullPage: true });
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

// The controls and links on a notebook screen are at least 44px tall, measured in one evaluate.
async function expectTapTargets(page: Page) {
  const heights = await page.evaluate(() => Array.from(document.querySelectorAll<HTMLElement>('.notebook-page button, .notebook-page a.notebook-link, .notebook-page a.page-link, .notebook-page select, .notebook-page input')).map((element) => ({
    label: element.textContent?.trim() || element.id || element.tagName,
    height: element.getBoundingClientRect().height,
  })));
  expect(heights.length).toBeGreaterThan(0);
  for (const target of heights) expect(target.height, target.label).toBeGreaterThanOrEqual(44);
}

function pageInfo(file: string, content: string) {
  const heading = /^# (.+)$/m.exec(content);
  return { file, title: heading ? heading[1] : file, hash: sha(content), size: Buffer.byteLength(content), updated_at: created };
}

// The mock answers the notebook routes from the in-memory store, as the Worker would.
async function serveNotebooks(route: Route, mock: Mock) {
  const request = route.request();
  const path = new URL(request.url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts.length === 0 && request.method() === 'GET') {
    const notebooks = Object.entries(mock.notebooks).map(([name, notebook]) => ({ name, title: notebook.title }));
    return route.fulfill({ json: { notebooks } });
  }
  if (parts.length === 0 && request.method() === 'POST') {
    const body = request.postDataJSON() as { title: string; template: string };
    const name = body.title.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
    mock.created.push(`${body.title}|${body.template}`);
    mock.notebooks[name] = { title: body.title, pages: { 'welcome.md': '# Welcome\n\nStart writing here.' }, skipped: [] };
    return route.fulfill({ status: 201, json: { name, title: body.title } });
  }
  const notebook = mock.notebooks[parts[0]];
  if (!notebook) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This notebook is not in your projects folder.' } } });
  if (parts[1] === 'pages' && parts.length === 2) {
    const pages = Object.entries(notebook.pages).map(([file, content]) => pageInfo(file, content));
    return route.fulfill({ json: { pages, truncated: false, skipped: notebook.skipped } });
  }
  const file = parts[2];
  const content = notebook.pages[file];
  if (parts[1] !== 'pages' || content === undefined) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
  if (request.method() === 'GET') return route.fulfill({ json: { page: pageInfo(file, content), content } });
  const body = request.postDataJSON() as { content: string; base_hash: string };
  mock.saves.push({ file, baseHash: body.base_hash, content: body.content });
  if (body.base_hash !== sha(content)) {
    return route.fulfill({ status: 409, json: { error: { code: 'page_changed', message: 'This page changed while you were editing. Reload it to see the new version.' } } });
  }
  notebook.pages[file] = body.content;
  return route.fulfill({ json: { page: pageInfo(file, body.content) } });
}

async function open(page: Page, mock: Mock) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebooks(route, mock));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
}

async function openPlan(page: Page) {
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

test('lists notebooks, creates one from a template, and opens it', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'New notebook', exact: true }).click();
  await page.getByLabel('Notebook title').fill('Garden plan');
  await page.getByLabel('Start from').selectOption({ label: 'Product research' });
  await page.getByRole('button', { name: 'Create notebook', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Garden plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Welcome', exact: true })).toBeVisible();
  expect(mock.created).toEqual(['Garden plan|product-research']);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectTapTargets(page);
    await expectNoBannedNotebookWords(page);
  }
});

test('a page renders from Markdown with each block carrying its source lines', async ({ page }) => {
  await open(page, freshMock());
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  const blocks = await page.$$eval('.markdown [data-line-start]', (elements) => elements.map((element) => ({
    tag: element.tagName.toLowerCase(),
    start: (element as HTMLElement).dataset.lineStart,
    end: (element as HTMLElement).dataset.lineEnd,
  })));
  expect(blocks).toEqual(expect.arrayContaining([
    { tag: 'h2', start: '1', end: '1' },
    { tag: 'p', start: '3', end: '3' },
    { tag: 'ul', start: '5', end: '6' },
    { tag: 'li', start: '5', end: '5' },
    { tag: 'li', start: '6', end: '6' },
    { tag: 'ol', start: '8', end: '9' },
    { tag: 'blockquote', start: '11', end: '11' },
    { tag: 'pre', start: '13', end: '15' },
  ]));
  const markdown = page.locator('.markdown');
  await expect(markdown.locator('p').first().locator('strong')).toHaveText('cabinets');
  await expect(markdown.locator('p').first().locator('em')).toHaveText('careful');
  await expect(markdown.locator('code').first()).toHaveText('code');
  await expect(markdown.locator('pre code')).toHaveText('const budget = 4000;');
  const council = markdown.getByRole('link', { name: 'the council', exact: true });
  await expect(council).toHaveAttribute('href', 'https://example.com/council');
  await expect(council).toHaveAttribute('target', '_blank');
  await expect(council).toHaveAttribute('rel', 'noopener noreferrer');
  // A javascript link is shown as text with its address, and is not a link.
  await expect(markdown.locator('a')).toHaveCount(1);
  await expect(markdown).toContainText('the bad link (javascript:alert(1))');
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectTapTargets(page);
    await expectNoBannedNotebookWords(page);
    await shot(page, `page-${size.name}`);
  }
});

test('the notebook list shows skipped files with their plain reason', async ({ page }) => {
  await open(page, freshMock());
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  const skipped = page.getByRole('list', { name: 'Skipped files' });
  await expect(skipped).toContainText('Skipped');
  await expect(skipped).toContainText('archive.md');
  await expect(skipped).toContainText('This file is larger than 256 KB.');
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectNoBannedNotebookWords(page);
    await shot(page, `list-${size.name}`);
  }
});

test('saving an edited page sends its base hash and shows the new text', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  await page.getByRole('button', { name: 'Edit page', exact: true }).click();
  await page.getByLabel('Page text').fill('# Renovation plan\n\nNew kitchen plan.');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved.' })).toBeVisible();
  await expect(page.getByText('New kitchen plan.', { exact: true })).toBeVisible();
  expect(mock.saves).toEqual([{ file: 'plan.md', baseHash: sha(planText), content: '# Renovation plan\n\nNew kitchen plan.' }]);
});

test('a stale save keeps the typed text and offers Reload', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  await page.getByRole('button', { name: 'Edit page', exact: true }).click();
  const typed = 'My notes on the cabinets, typed while away.';
  await page.getByLabel('Page text').fill(typed);
  // Someone else changes the page after this person opened it.
  mock.notebooks['house-plan'].pages['plan.md'] = '# Renovation plan\n\nChanged by someone else.';
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('alert')).toHaveText('This page changed while you were editing. Reload it to see the new version.');
  await expect(page.getByLabel('Page text')).toHaveValue(typed);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectNoBannedNotebookWords(page);
    await shot(page, `stale-${size.name}`);
  }
  await page.getByRole('button', { name: 'Reload', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Latest version' })).toContainText('Changed by someone else.');
  await expect(page.getByLabel('Page text')).toHaveValue(typed);
  await expect(page.getByRole('button', { name: 'Reload', exact: true })).toHaveCount(0);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectNoBannedNotebookWords(page);
    await shot(page, `editor-${size.name}`);
  }
});

test('unsaved text asks before Cancel or leaving the page', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByRole('button', { name: 'Edit page', exact: true }).click();
  await page.getByLabel('Page text').fill('Half a thought');
  const asked: string[] = [];
  page.on('dialog', (dialog) => {
    asked.push(dialog.message());
    void dialog.dismiss();
  });
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  expect(asked).toEqual(['Discard your unsaved text?', 'You have unsaved text on this page. Leave without saving?']);
  // Both dismissed: the editor still holds the text and the page is still open.
  await expect(page.getByLabel('Page text')).toHaveValue('Half a thought');
});

test('the notebook screens pass the wording and layout checks at both widths', async ({ page }) => {
  await open(page, freshMock());
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectTapTargets(page);
    await expectNoBannedNotebookWords(page);
    await shot(page, `list-${size.name}`);
  }
  await page.getByRole('button', { name: 'New notebook', exact: true }).click();
  await expectNoBannedNotebookWords(page);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expectNoBannedNotebookWords(page);
});
