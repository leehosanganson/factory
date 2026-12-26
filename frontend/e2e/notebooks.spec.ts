import { visitPage } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { chooseOption, openAccount } from './controls.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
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
const staleText = 'This page changed while you were editing. Your text is kept below. Reload to see the newest version, then Save to replace it with your text.';
const unavailableText = "Factory cannot reach its notebooks now. Ask an admin to check that Factory's helper is running.";
const leaveText = 'Your unsaved text stays in this tab until you save or discard it.';
const discardText = 'The text you typed here is removed.';
// Every confirm is a layer in the page, never a native browser dialog.
const confirmLayer = (page: Page, title: string) => page.getByRole('dialog', { name: title, exact: true });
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
  'See [the council](https://example.com/council) for the rules.',
  '',
  '## Next steps',
  '',
  '### Contractors',
  '',
  'Call two contractors this week.',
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
  const path = dashboardRuntimeFile(test.info());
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

// Assets, the project sheet and notebook headers use compact controls on desktop.
async function expectTapTargets(page: Page) {
  // Controls hidden by the layout (display: none) are not tap targets, so they are left out.
  const heights = await page.evaluate(() => Array.from(document.querySelectorAll<HTMLElement>('.everything-page .page-head button, .project-form button, .project-form input, .notebook-page button, .notebook-page a.icon-action, .notebook-page a.back-link, .notebook-page a.notebook-link, .notebook-page a.page-link, .notebook-page select, .notebook-page input')).filter((element) => element.getClientRects().length > 0).map((element) => ({
    label: element.textContent?.trim() || element.id || element.tagName,
    height: element.getBoundingClientRect().height,
    minimum: window.innerWidth >= 941 && element.closest('.page-head, .project-form') ? 30 : 44,
  })));
  expect(heights.length).toBeGreaterThan(0);
  for (const target of heights) expect(target.height, target.label).toBeGreaterThanOrEqual(target.minimum);
}

// checkAt runs the layout, tap target and wording checks at each width. Named screen states also save
// a screenshot per width; the other checks pass shoot as false.
async function checkAt(page: Page, state: string, shoot = true, scope?: string) {
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await expectTapTargets(page);
    await expectNoBannedNotebookWords(page, scope);
    if (shoot) await shot(page, `${state}-${size.name}`);
  }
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

async function open(page: Page, mock: Mock, answer: (route: Route) => unknown = (route) => serveNotebooks(route, mock)) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => answer(route));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await expect(page.getByRole('heading', { name: 'Assets', exact: true, level: 1 })).toBeVisible();
}

async function openPlan(page: Page) {
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

test('reading width and phone toolbar insets', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, freshMock());
  await openPlan(page);
  const text = page.getByLabel('Page text');
  expect((await text.boundingBox())!.width).toBeLessThanOrEqual(760);

  await page.setViewportSize({ width: 390, height: 844 });
  const toolbar = (await page.locator('.page-tools').boundingBox())!;
  const first = (await page.getByRole('link', { name: 'Back to pages' }).boundingBox())!;
  const last = (await page.getByRole('button', { name: 'Page options' }).boundingBox())!;
  const left = first.x - toolbar.x;
  const right = toolbar.x + toolbar.width - last.x - last.width;
  expect(left).toBeGreaterThan(0);
  expect(Math.abs(left - right)).toBeLessThanOrEqual(2);
});

test('lists notebooks, creates one from a template, and opens it', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await checkAt(page, 'list', true, '.everything-page');
  await page.getByRole('button', { name: 'Add an asset' }).click();
  await page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'New notebook', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'New notebook', exact: true, level: 2 })).toBeVisible();
  await page.getByRole('button', { name: 'Create notebook', exact: true }).click();
  await expect(page.getByText('Give the notebook a title.')).toBeVisible();
  await checkAt(page, 'new-notebook', true, '.project-form');
  await page.getByRole('textbox', { name: 'Title', exact: true }).fill('Garden plan');
  await chooseOption(page.getByLabel('Start from'), { label: 'Product research' });
  await page.getByRole('button', { name: 'Create notebook', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Garden plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Welcome', exact: true })).toBeVisible();
  expect(mock.created).toEqual(['Garden plan|product-research']);
});

test('New notebook offers Compare options, and creates from it', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await page.getByRole('button', { name: 'Add an asset' }).click();
  await page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true }).click();
  await page.getByRole('textbox', { name: 'Title', exact: true }).fill('Kettle choice');
  await chooseOption(page.getByLabel('Start from'), { label: 'Compare options' });
  await page.getByRole('button', { name: 'Create notebook', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Kettle choice', exact: true, level: 1 })).toBeVisible();
  expect(mock.created).toEqual(['Kettle choice|compare-options']);
});

test('a page renders from Markdown, hides the repeated title, and keeps each block source lines', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const blocks = await page.$$eval('.markdown [data-line-start]', (elements) => elements.map((element) => ({
    tag: element.tagName.toLowerCase(),
    start: (element as HTMLElement).dataset.lineStart,
    end: (element as HTMLElement).dataset.lineEnd,
  })));
  // Line 1 is the page title, which the page heading already shows, so the read view leaves it out.
  expect(blocks.find((block) => block.start === '1')).toBeUndefined();
  expect(blocks).toEqual(expect.arrayContaining([
    { tag: 'p', start: '3', end: '3' },
    { tag: 'ul', start: '5', end: '6' },
    { tag: 'li', start: '5', end: '5' },
    { tag: 'li', start: '6', end: '6' },
    { tag: 'ol', start: '8', end: '9' },
    { tag: 'blockquote', start: '11', end: '11' },
    { tag: 'pre', start: '13', end: '15' },
    { tag: 'h3', start: '19', end: '19' },
    { tag: 'h4', start: '21', end: '21' },
  ]));
  const markdown = page.locator('.markdown');
  await expect(markdown.locator('h1')).toHaveCount(0);
  await expect(markdown.locator('p').first().locator('strong')).toHaveText('cabinets');
  await expect(markdown.locator('p').first().locator('em')).toHaveText('careful');
  await expect(markdown.locator('code').first()).toHaveText('code');
  await expect(markdown.locator('pre code')).toHaveText('const budget = 4000;');
  const council = markdown.getByRole('link', { name: 'the council', exact: true });
  await expect(council).toHaveAttribute('href', 'https://example.com/council');
  await expect(council).toHaveAttribute('target', '_blank');
  await expect(council).toHaveAttribute('rel', 'noopener noreferrer');
  const linkColor = await council.evaluate((element) => getComputedStyle(element).color);
  const bodyColor = await page.getByRole('heading', { level: 1 }).evaluate((element) => getComputedStyle(element).color);
  expect(linkColor).not.toBe(bodyColor);
  await checkAt(page, 'rendered-page');
});

test('the rendered page refuses unsafe links and stays bounded on unusual input', async ({ page }) => {
  const mock = freshMock();
  const long = 'x'.repeat(20000);
  mock.notebooks['render-checks'] = {
    title: 'Render checks',
    pages: {
      'links.md': '# Link checks\n\n[bad](JaVaScRiPt:alert(1)) and [plain](http:foo) and [ok](https://example.com/a) and [nested [brackets]](https://example.com/n).',
      'stress.md': [
        '# Stress checks',
        '',
        `[${'['.repeat(20000)}`,
        '',
        `${'*a '.repeat(5000)}end`,
        '',
        `# a${' '.repeat(20000)}x`,
        '',
        `# ${' '.repeat(20000)}\u2028y`,
        '',
        `- ${' '.repeat(20000)}\u2028y`,
        '',
        `1. ${' '.repeat(20000)}\ry`,
        '',
        `* ${' '.repeat(20000)}\u00a0y`,
        '',
        `${'`'.repeat(5000)}x`,
        '',
        `${'> '.repeat(40)}deep text`,
        '',
        long,
      ].join('\n'),
    },
    skipped: [],
  };
  await open(page, mock);
  await page.getByRole('link', { name: 'Render checks', exact: true }).click();
  await page.getByRole('link', { name: 'Link checks', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const markdown = page.locator('.markdown');
  await expect(markdown).toContainText('bad (JaVaScRiPt:alert(1))');
  await expect(markdown).toContainText('plain (http:foo)');
  const hrefs = await markdown.locator('a').evaluateAll((links) => links.map((link) => link.getAttribute('href')));
  // Brackets inside a link label do not make a link; the text stays as written.
  expect(hrefs).toEqual(['https://example.com/a']);
  await expect(markdown).toContainText('[nested [brackets]](https://example.com/n).');
  await checkAt(page, 'links', false);

  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await page.getByRole('link', { name: 'Stress checks', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Stress checks', exact: true, level: 1 })).toBeVisible();
  const stress = page.locator('.markdown');
  await expect(stress).toContainText('deep text');
  // Quotes nest at most eight levels. A deeper > stays as ordinary text.
  await expect(stress.locator('blockquote blockquote blockquote blockquote blockquote blockquote blockquote blockquote blockquote')).toHaveCount(0);
  await expect(stress).toContainText('> > >');
  await expectNoHorizontalScroll(page);
  await expectNoBannedNotebookWords(page);
});

// A pipe table, as the house renovation template's Budget page writes one, shows as a table with a header row.
// It keeps its source lines, honours column alignment and escaped pipes, and a wide table scrolls in its own frame.
test('a page shows a Markdown table as a table, and a wide one scrolls inside its frame', async ({ page }) => {
  const mock = freshMock();
  mock.notebooks['house-plan'].pages['budget.md'] = [
    '# Budget',
    'Estimated costs.',
    '| Item | Estimate | Paid |',
    '| --- | ---: | :---: |',
    '| Materials | 4,000 | **yes** |',
    '| Tiles \\| grout | 600 |',
    '| Permits | | no | extra |',
    '',
    'After the table.',
    '',
    `| ${Array.from({ length: 12 }, (_, n) => `Column ${n + 1} long heading`).join(' | ')} |`,
    `|${' --- |'.repeat(12)}`,
    `| ${Array.from({ length: 12 }, (_, n) => `value ${n + 1}`).join(' | ')} |`,
    '',
    'a | b',
    'not a delimiter',
    '',
    '- list | item',
    '| --- | --- |',
  ].join('\n');
  await open(page, mock);
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Budget', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
  const markdown = page.locator('.markdown');
  // The text line just above a table stays a paragraph; the table starts on its own line.
  await expect(markdown.locator('p').first()).toHaveText('Estimated costs.');
  const tables = markdown.getByRole('table');
  await expect(tables).toHaveCount(2);
  const budget = tables.first();
  await expect(budget.getByRole('columnheader')).toHaveText(['Item', 'Estimate', 'Paid']);
  const rows = budget.locator('tbody tr');
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0).getByRole('cell')).toHaveText(['Materials', '4,000', 'yes']);
  await expect(rows.nth(0).locator('strong')).toHaveText('yes');
  // An escaped pipe stays in its cell, a short row gets an empty cell, and an extra cell is dropped.
  await expect(rows.nth(1).getByRole('cell')).toHaveText(['Tiles | grout', '600', '']);
  await expect(rows.nth(2).getByRole('cell')).toHaveText(['Permits', '', 'no']);
  expect(await rows.nth(0).getByRole('cell').nth(1).evaluate((cell) => getComputedStyle(cell).textAlign)).toBe('right');
  expect(await rows.nth(0).getByRole('cell').nth(2).evaluate((cell) => getComputedStyle(cell).textAlign)).toBe('center');
  const frame = markdown.locator('.markdown-table').first();
  await expect(frame).toHaveAttribute('data-line-start', '3');
  await expect(frame).toHaveAttribute('data-line-end', '7');
  await expect(markdown.getByText('After the table.', { exact: true })).toBeVisible();
  // A pipe with no delimiter row under it is ordinary text.
  await expect(markdown.locator('p').nth(2)).toHaveText('a | b not a delimiter');
  // A list item that holds a pipe stays a list item, even with a dashes row under it, and no third table appears.
  await expect(markdown.getByRole('listitem')).toHaveText(['list | item']);
  await expect(markdown.locator('p').last()).toHaveText('| --- | --- |');
  await expect(tables).toHaveCount(2);
  // A wide table keeps whole words in its cells and scrolls inside its frame, at both widths.
  const wide = markdown.locator('.markdown-table').nth(1);
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    expect(await wide.evaluate((element) => element.scrollWidth > element.clientWidth)).toBe(true);
    const heading = wide.getByRole('columnheader').first();
    const lineHeight = await heading.evaluate((cell) => parseFloat(getComputedStyle(cell).lineHeight));
    const box = await heading.boundingBox();
    expect(box && box.height).toBeLessThan(lineHeight * 4 + 20);
  }
  await expect(wide).toHaveAttribute('tabindex', '0');
  await checkAt(page, 'table');
});

const scrollCue = 'Scroll sideways to see more columns';
const tableShotDir = resolve(process.cwd(), '..', '.local', 'table-cue-shots');

// The four long headings need more width than a phone frame but fit a desktop one; the two-column table fits both.
async function openScrollCueBudget(page: Page) {
  const mock = freshMock();
  const headers = ['Materials', 'Contractors', 'Electrician', 'Plumbing', 'Inspections'];
  mock.notebooks['house-plan'].pages['budget.md'] = [
    '# Budget',
    '| Item | Cost |',
    '| --- | --- |',
    '| Tiles | 600 |',
    '',
    `| ${headers.join(' | ')} |`,
    `|${' --- |'.repeat(headers.length)}`,
    `| ${headers.map((_, n) => `${n + 1}00`).join(' | ')} |`,
  ].join('\n');
  await open(page, mock);
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Budget', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
}

test('a wide table shows a scroll cue on a phone, a narrow table shows none, and the cue follows the width', async ({ page }) => {
  await openScrollCueBudget(page);
  const markdown = page.locator('.markdown');
  const narrow = markdown.locator('.markdown-table').first();
  const wide = markdown.locator('.markdown-table').nth(1);
  const cue = markdown.getByText(scrollCue, { exact: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(cue).toHaveCount(1);
  await expect(wide.locator('xpath=following-sibling::*[1]')).toHaveText(scrollCue);
  await expect(wide).toHaveAttribute('aria-describedby', /.+/);
  await expect(cue).toHaveAttribute('id', (await wide.getAttribute('aria-describedby')) ?? '');
  await expect(narrow).not.toHaveAttribute('aria-describedby');
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(cue).toHaveCount(0);
  await expect(wide).not.toHaveAttribute('aria-describedby');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(cue).toHaveCount(1);
  await checkAt(page, 'table-cue', false);
});

test('a wide table stays keyboard scrollable, and the scroll cue is not printed', async ({ page }) => {
  await openScrollCueBudget(page);
  await page.setViewportSize({ width: 390, height: 844 });
  const wide = page.locator('.markdown .markdown-table').nth(1);
  const cue = page.locator('.markdown').getByText(scrollCue, { exact: true });
  // A click focuses the frame; the arrow keys then scroll it sideways, as they would for a keyboard user.
  await wide.click({ position: { x: 40, y: 20 } });
  await expect(wide).toBeFocused();
  for (let press = 0; press < 10; press++) await page.keyboard.press('ArrowRight');
  await expect.poll(() => wide.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  await expect(cue).toBeVisible();
  await page.emulateMedia({ media: 'print' });
  await expect(cue).toBeHidden();
  await page.emulateMedia({ media: 'screen' });
  await expect(cue).toBeVisible();
});

test('the scroll cue is captured at 390 in light and dark and at 1280 in light, for review', async ({ page }) => {
  await openScrollCueBudget(page);
  const shoot = async (name: string) => {
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    mkdirSync(tableShotDir, { recursive: true });
    await page.screenshot({ path: `${tableShotDir}/${name}.png`, fullPage: true, animations: 'disabled' });
  };
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.locator('.markdown').getByText(scrollCue, { exact: true })).toBeVisible();
    await shoot(`390-${scheme}`);
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(page.locator('.markdown').getByText(scrollCue, { exact: true })).toHaveCount(0);
  await shoot('1280-light');
});

test('the notebook list shows skipped files with their plain reason', async ({ page }) => {
  await open(page, freshMock());
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  const skipped = page.getByRole('list', { name: 'Skipped files' });
  await expect(page.getByRole('heading', { name: 'Not shown', exact: true })).toBeVisible();
  await expect(skipped).toContainText('archive.md');
  await expect(skipped).toContainText('This file is larger than 256 KB.');
  await checkAt(page, 'page-list');
});

test('saving an edited page sends its base hash and shows the new text', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  // Opening the editor shows no banner or notice, only the text and the actions.
  await expect(page.locator('[data-message="note"]')).toHaveCount(0);
  await checkAt(page, 'editor');
  await page.getByLabel('Page text').fill('New kitchen plan.');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved.' })).toBeVisible();
  await expectPageValue(page.getByLabel('Page text'), 'New kitchen plan.');
  expect(mock.saves).toEqual([{ file: 'plan.md', baseHash: sha(planText), content: '# Renovation plan\n\nNew kitchen plan.' }]);
});

test('a stale save keeps the typed text and offers Reload beside Cancel', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  const typed = 'My notes on the cabinets, typed while away.';
  await page.getByLabel('Page text').fill(typed);
  // Someone else changes the page after this person opened it.
  mock.notebooks['house-plan'].pages['plan.md'] = '# Renovation plan\n\nChanged by someone else.';
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText(staleText);
  await expectPageValue(page.getByLabel('Page text'), typed);
  await checkAt(page, 'stale');
  await page.getByRole('button', { name: 'Reload', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Latest version' })).toContainText('Changed by someone else.');
  await expectPageValue(page.getByLabel('Page text'), typed);
  await expect(page.getByRole('button', { name: 'Reload', exact: true })).toHaveCount(0);
  await checkAt(page, 'latest-version');
});

test('save errors from the server show a plain message and keep the text', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  // A 503 unavailable answer is retried, so it is answered on every attempt of one save; the other answers are not retried.
  const failures = [
    { status: 503, code: 'notebook_unavailable', message: unavailableText, attempts: 3 },
    { status: 504, code: 'notebook_timeout', message: 'Saving took too long. Your text is kept. Try Save again.', attempts: 1 },
    { status: 409, code: 'notebook_busy', message: 'Another save is still running for this notebook. Try Save again in a moment.', attempts: 1 },
  ];
  let next = 0;
  let answered = 0;
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages/plan.md', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    const failure = failures[next];
    answered += 1;
    if (answered === failure.attempts) {
      next += 1;
      answered = 0;
    }
    return route.fulfill({ status: failure.status, json: { error: { code: failure.code, message: failure.message } } });
  });
  const typed = 'A plan I want to keep.';
  await page.getByLabel('Page text').fill(typed);
  for (const failure of failures) {
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.locator('[data-message="error"]')).toHaveText(failure.message, { timeout: 15_000 });
    await expectPageValue(page.getByLabel('Page text'), typed);
    await expect(page.getByRole('button', { name: 'Reload', exact: true })).toHaveCount(0);
  }
  await checkAt(page, 'save-error', false);
});

test('unsaved text asks before Cancel or leaving the page', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Half a thought');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Discard edits', exact: true }).click();
  const discard = confirmLayer(page, 'Discard your edits?');
  await expect(discard).toContainText(discardText);
  // Discarding is destructive, so Cancel has focus first.
  await expect(discard.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
  await discard.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(discard).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Page options', exact: true })).toBeFocused();
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Discard edits', exact: true }).click();
  await expect(discard).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(discard).toHaveCount(0);
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  const leave = confirmLayer(page, 'Leave this page?');
  await expect(leave).toContainText(leaveText);
  await page.keyboard.press('Escape');
  await expect(leave).toHaveCount(0);
  // Both dismissed: the editor still holds the text and the page is still open.
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought');
});

test('unsaved text survives leaving the page and is offered again on return', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Half a thought, typed before going back.');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await confirmLayer(page, 'Leave this page?').getByRole('button', { name: 'Leave', exact: true }).click();
  await expect(page.getByRole('list', { name: 'Pages' })).toBeVisible();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const offer = page.getByRole('region', { name: 'Unsaved text from earlier' });
  await expect(offer).toContainText('You have unsaved text from earlier.');
  await checkAt(page, 'restore-offer');
  await offer.getByRole('button', { name: 'Restore it', exact: true }).click();
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought, typed before going back.');
});

test('opening the editor keeps an offered draft visible until it is restored or discarded', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Kept for later.');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await confirmLayer(page, 'Leave this page?').getByRole('button', { name: 'Leave', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const offer = page.getByRole('region', { name: 'Unsaved text from earlier' });
  await expect(offer).toBeVisible();
  await expect(page.getByLabel('Page text')).not.toBeEditable();
  await expect(page.getByRole('button', { name: 'Edit page', exact: true })).toHaveCount(0);
  // Closing the menu without choosing a draft action leaves the offer in place.
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.keyboard.press('Escape');
  await expect(offer).toBeVisible();
  await reopen(page);
  await expect(page.getByRole('region', { name: 'Unsaved text from earlier' })).toBeVisible();
  await checkAt(page, 'restore-offer');
  await page.getByRole('region', { name: 'Unsaved text from earlier' }).getByRole('button', { name: 'Restore it', exact: true }).click();
  await expectPageValue(page.getByLabel('Page text'), 'Kept for later.');
});

test('a discarded draft is not offered again', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Something to throw away.');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await confirmLayer(page, 'Leave this page?').getByRole('button', { name: 'Leave', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const offer = page.getByRole('region', { name: 'Unsaved text from earlier' });
  await offer.getByRole('button', { name: 'Discard it', exact: true }).click();
  await expect(offer).toHaveCount(0);
  await reopen(page);
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Unsaved text from earlier' })).toHaveCount(0);
});

test('Sign out keeps the page open while unsaved text is not confirmed', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Keep me.');
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  const prompt = confirmLayer(page, 'Leave this page?');
  await expect(prompt).toContainText(leaveText);
  await prompt.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(prompt).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await expectPageValue(page.getByLabel('Page text'), 'Keep me.');
});

test('the notebook screens pass the wording and layout checks at both widths', async ({ page }) => {
  await open(page, freshMock());
  await checkAt(page, 'wording', false, '.everything-page');
  await page.getByRole('button', { name: 'Add an asset' }).click();
  await page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true }).click();
  await expectNoBannedNotebookWords(page, '.project-form');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expectNoBannedNotebookWords(page);
});

test('a notebook list that cannot load says so, and Try again loads it', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  let failing = true;
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => (failing && route.request().method() === 'GET'
    ? route.fulfill({ status: 500, body: 'unreadable' })
    : serveNotebooks(route, mock)));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  const alert = page.locator('[data-message="error"]').filter({ has: page.getByRole('button', { name: 'Try again', exact: true }) });
  await expect(alert).toBeVisible();
  failing = false;
  await alert.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await expect(alert).toHaveCount(0);
});

test('a notebook call answered unavailable once is retried, and the list and page load with no error', async ({ page }) => {
  const mock = freshMock();
  const seen = new Set<string>();
  // The first GET of the notebook list and of the page is refused as unavailable, as when the Worker has just restarted.
  await open(page, mock, (route) => {
    const request = route.request();
    const key = `${request.method()} ${new URL(request.url()).pathname}`;
    if (request.method() === 'GET' && !seen.has(key)) {
      seen.add(key);
      return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: unavailableText } } });
    }
    return serveNotebooks(route, mock);
  });
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await openPlan(page);
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  expect(seen.size).toBeGreaterThanOrEqual(2);
});

test('repeated unavailable answers end in the plain message after the bounded retries', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  let failing = false;
  let pageCalls = 0;
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const request = route.request();
    if (failing && request.method() === 'GET' && new URL(request.url()).pathname.endsWith('/house-plan/pages')) {
      pageCalls += 1;
      return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: unavailableText } } });
    }
    return serveNotebooks(route, mock);
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await expect(page.getByRole('link', { name: 'House renovation plan', exact: true })).toBeVisible();
  await expect(page.locator('.every-row time').first()).toBeVisible();
  failing = true;
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: unavailableText })).toBeVisible({ timeout: 15_000 });
  // One call and two retries, about six seconds in all, and no further attempts after the message.
  expect(pageCalls).toBe(3);
  await page.waitForTimeout(500);
  expect(pageCalls).toBe(3);
});

// The editor preview: a formatted copy of the draft beside the text on a wide screen, and a Write / Preview switch on a phone.
const editorShotDir = resolve(process.cwd(), '..', '.local', 'review', 'notebook-editor-preview');
const editorShotText = [
  '# Renovation plan',
  '',
  '## Kitchen',
  '',
  'The kitchen needs new **cabinets** and *careful* planning, with `code` too.',
  '',
  '- Order cabinets',
  '- Book the electrician',
  '',
  '> Ask the builder about timing.',
].join('\n');
const previewPane = (page: Page) => page.getByRole('region', { name: 'Preview', exact: true });

test('the editor shows a formatted preview beside the text on a wide screen, and it follows typing', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, freshMock());
  await openPlan(page);
  await expect(page.getByLabel('Page text')).toHaveAccessibleDescription('Select text to format it. Add a date like @2026-12-18, or a date and time like @2026-12-18 14:30, to a line to see it on This week. Type / to insert a picture, heading, list or table, and [[ to link to a page. Control+Alt+O (Command+Option+O on a Mac) opens the page outline. Control+Enter opens the link at the cursor, and Alt with an arrow key moves its block.');
  await expect(page.getByRole('button', { name: 'Preview', exact: true })).toBeHidden();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const preview = previewPane(page);
  await expect(preview).toBeVisible();
  await page.getByLabel('Page text').fill('# Garden notes\n\n- Buy soil\n- Plant **beans** with `care`');
  await expect(preview.getByRole('heading', { name: 'Garden notes', exact: true })).toBeVisible();
  await expect(preview.getByRole('listitem')).toHaveCount(2);
  await expect(preview.locator('strong', { hasText: 'beans' })).toBeVisible();
  await expect(preview.locator('code', { hasText: 'care' })).toBeVisible();
  await expectNoHorizontalScroll(page);
});

test('the preview shows text as text, so raw HTML in a page is not injected', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill('Notes <img src=x alt="injected"> and <b>bold</b>');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const preview = previewPane(page);
  await expect(preview).toContainText('<img src=x alt="injected">');
  await expect(preview.locator('img')).toHaveCount(0);
  await expect(preview.locator('b')).toHaveCount(0);
});

test('on a phone the editor switches between Write and Preview by keyboard, keeps the typed text, and saves', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = freshMock();
  await open(page, mock);
  await openPlan(page);
  const write = page.getByRole('button', { name: 'Write', exact: true });
  const preview = page.getByRole('button', { name: 'Preview', exact: true });
  await expect(page.getByLabel('Page text')).toBeVisible();
  await expect(previewPane(page)).toBeHidden();
  const typed = '# Kitchen\n\n- Oak cabinets\n- **Tiles** by May';
  await page.getByLabel('Page text').fill(typed);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await expect(preview).toHaveAttribute('aria-pressed', 'false');
  await preview.focus();
  await page.keyboard.press('Enter');
  await expect(previewPane(page)).toBeVisible();
  await expect(page.getByLabel('Page text')).toBeHidden();
  await expect(previewPane(page).getByRole('heading', { name: 'Kitchen', exact: true })).toBeVisible();
  await expect(previewPane(page).getByRole('listitem')).toHaveCount(2);
  await expectNoHorizontalScroll(page);
  await expectTapTargets(page);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await write.focus();
  await page.keyboard.press('Space');
  await expect(previewPane(page)).toBeHidden();
  await expectPageValue(page.getByLabel('Page text'), typed);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved.' })).toBeVisible();
  expect(mock.saves).toEqual([{ file: 'plan.md', baseHash: sha(planText), content: '# Renovation plan\n\n' + typed }]);
});

test('the editor with its preview is captured at 1280 and 390, in light and dark, for review', async ({ page }) => {
  await open(page, freshMock());
  await openPlan(page);
  await page.getByLabel('Page text').fill(editorShotText.replace(/^# Renovation plan\n+/, ''));
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const shoot = async (name: string) => {
    await expectNoBannedNotebookWords(page);
    mkdirSync(editorShotDir, { recursive: true });
    // animations: 'disabled' finishes the short colour transitions, so a toggle is captured in its settled state.
    await page.screenshot({ path: `${editorShotDir}/${name}.png`, fullPage: true, animations: 'disabled' });
  };
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 1280, height: 900 });
    await expect(previewPane(page)).toBeVisible();
    await expectNoHorizontalScroll(page);
    await shoot(`1280-${scheme}`);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await page.getByRole('button', { name: 'Write', exact: true }).click();
    await expectNoHorizontalScroll(page);
    await shoot(`390-write-${scheme}`);
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await page.getByRole('button', { name: 'Preview', exact: true }).click();
    await expectNoHorizontalScroll(page);
    await shoot(`390-preview-${scheme}`);
  }
  await page.emulateMedia({ colorScheme: 'light' });
});
