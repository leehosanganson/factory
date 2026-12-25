import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { pageTitle } from '../src/page-names.js';
import { changeType, pageType, splitHead, typeHead, type PageType } from '../src/page-types.js';
import { expect, test } from './fixture.js';
import { LiveMock } from './live-mock.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { expectPageValue, pageValue, placePageCursor } from './page-editor.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A page's type is kept in the page itself. The notebook is a mock that keeps its pages by file name, as the folder does.
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const root = '/ui/api/v1/folder/notebooks';
const day = (n: number) => `2026-12-${String(n).padStart(2, '0')}T09:00:00Z`;

const apply = (page: string, type: PageType) => {
  const { from, to, insert } = changeType(page, type);
  return page.slice(0, from) + insert + page.slice(to);
};

test('the browser reads a page head as the server does', async () => {
  const pages = JSON.parse(await readFile(new URL('../../internal/projectsfolder/testdata/page-heads.json', import.meta.url), 'utf8')) as { name: string; content: string; type: string; text: string }[];
  expect(pages.length).toBeGreaterThan(10);
  for (const page of pages) {
    expect(pageType(page.content), page.name).toBe(page.type);
    const [head, text] = splitHead(page.content);
    expect(text, page.name).toBe(page.text);
    expect(head + text, page.name).toBe(page.content);
  }
});

test('a new type changes only the type', () => {
  const text = '# Paint\n\nBlue.\n';
  expect(typeHead('note') + text).toBe(text);
  expect(apply(text, 'decision')).toBe('---\ntype: decision\n---\n' + text);
  expect(apply('---\ntype: decision\n---\n' + text, 'research')).toBe('---\ntype: research\n---\n' + text);
  expect(apply('---\ntype: decision\n---\n' + text, 'note')).toBe(text);
  const more = '---\r\nowner: Ana\r\ntype: "Decision"\r\ntags:\r\n  - type: colour\r\n---\r\n# Paint\r\n';
  expect(apply(more, 'research')).toBe(more.replace('"Decision"', 'research'));
  expect(apply(more, 'note')).toBe(more.replace('"Decision"', 'note'));
  // Lines between two dividers that name no type are text of the page, so the type gets a head of its own.
  const divided = ['---\nWe chose blue.\n---\n', '---\nTODO: buy paint\n---\n', '---\ntype: recipe\n---\n'];
  for (const page of divided) expect(apply(page, 'decision')).toBe('---\ntype: decision\n---\n' + page);
  // Text that would be read as a head once the head above it is gone stays text.
  const under = '---\ntype: research\n---\n' + text;
  expect(apply('---\ntype: decision\n---\n' + under, 'note')).toBe('---\ntype: note\n---\n' + under);
  const strange = '---\nowner: Ana\rtype: x\ntype: note\n---\n';
  expect(apply(strange, 'decision')).toBe('---\nowner: Ana\rtype: x\ntype: decision\n---\n');
  for (const type of ['note', 'decision', 'research'] as const) for (const page of [text, more, ...divided, '', under, strange]) expect(pageType(apply(page, type))).toBe(type);
});

// openShop opens a notebook with these pages. With a live mock, its page plan.md opens live.
async function openShop(page: Page, texts: Record<string, [text: string, changed: string]>, live?: LiveMock) {
  const pages = new Map(Object.entries(texts));
  const about = (file: string) => {
    const [text, changed] = pages.get(file)!;
    return { file, title: pageTitle(file, text), type: pageType(text), hash: sha(text), size: text.length, updated_at: changed };
  };
  await page.route(`**${root}**`, (route: Route) => {
    const path = new URL(route.request().url()).pathname.slice(root.length);
    const missing = () => route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'shop', title: 'Shop' }] } });
    if (path === '/shop/pages') return route.fulfill({ json: { pages: [...pages.keys()].sort().map(about), truncated: false, skipped: [] } });
    const [, written, after] = /^\/shop\/pages\/([^/]+)(\/.*)?$/.exec(path) ?? [];
    if (!written || after) return missing();
    const file = decodeURIComponent(written);
    if (route.request().method() === 'PUT') {
      pages.set(file, [(route.request().postDataJSON() as { content: string }).content, day(24)]);
      return route.fulfill({ json: { page: about(file) } });
    }
    return pages.has(file) ? route.fulfill({ json: { page: about(file), content: pages.get(file)![0] } }) : missing();
  });
  if (live) await live.attach(page, 'shop', 'plan.md');
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(`${runtime.url}#notebook/shop`);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Shop', level: 1 })).toBeVisible();
  return pages;
}

const rows = (page: Page) => page.getByRole('list', { name: 'Pages', exact: true }).getByRole('listitem');
const filter = (page: Page) => page.getByRole('group', { name: 'Type', exact: true });
const choose = async (page: Page, from: string, to: string) => {
  await page.getByRole('button', { name: `Type: ${from}`, exact: true }).click();
  await page.getByRole('menuitemradio', { name: to, exact: true }).click();
  await expect(page.getByRole('button', { name: `Type: ${to}`, exact: true })).toBeFocused();
};
const editor = (page: Page) => page.getByLabel('Page text');
const mixed: Record<string, [string, string]> = {
  'ideas.md': ['# Ideas\n', day(3)],
  'paint.md': ['---\ntype: decision\n---\n# Paint\n\nBlue.\n', day(9)],
  'prices.md': ['---\ntype: research\n---\n# Prices\n', day(5)],
  'plan.md': ['# Plan\n\nBuy tiles\n', day(7)],
};

for (const width of [1280, 390]) test(`pages are listed newest first with their type, and narrowed to one, at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const pages = await openShop(page, mixed);
  await expect(rows(page).getByRole('link')).toHaveText(['Paint', 'Plan', 'Prices', 'Ideas']);
  await expect(rows(page).first().getByRole('img', { name: 'Decision', exact: true })).toBeVisible();
  await expect(filter(page).getByRole('button')).toHaveText(['All', 'Notes', 'Decisions', 'Research']);
  await filter(page).getByRole('button', { name: 'Notes' }).click();
  await expect(rows(page).getByRole('link')).toHaveText(['Plan', 'Ideas']);
  await filter(page).getByRole('button', { name: 'Decisions' }).click();
  await expect(rows(page).getByRole('link')).toHaveText(['Paint']);
  await expectNoHorizontalScroll(page);
  // A new page starts with the type that is shown.
  await page.getByRole('button', { name: 'New page', exact: true }).click();
  await expect(page.getByLabel('Page title', { exact: true })).toBeFocused();
  await expect(page.getByRole('button', { name: 'Type: Decision', exact: true })).toBeVisible();
  await expectNoHorizontalScroll(page);
  await page.getByLabel('Page title', { exact: true }).fill('Doors');
  await page.getByRole('button', { name: 'Create', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Doors', level: 1 })).toBeVisible();
  expect(pages.get('Doors.md')![0]).toBe('---\ntype: decision\n---\n# Doors\n\n');
  await expect(page.getByRole('button', { name: 'Type: Decision', exact: true })).toBeVisible();
  await expectPageValue(editor(page), '');
  await expectNoHorizontalScroll(page);
});

test('a notebook of notes offers no types to narrow to, and a new page can get a type', async ({ page }) => {
  const pages = await openShop(page, { 'plan.md': mixed['plan.md'] });
  await expect(rows(page)).toHaveCount(1);
  await expect(filter(page)).toHaveCount(0);
  await page.getByRole('button', { name: 'New page', exact: true }).click();
  await choose(page, 'Note', 'Research');
  await page.getByLabel('Page title', { exact: true }).fill('Tiles');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Tiles', level: 1 })).toBeVisible();
  expect(pages.get('Tiles.md')![0]).toBe('---\ntype: research\n---\n# Tiles\n\n');
});

test('a page saved by hand gets a type with its next save', async ({ page }) => {
  const pages = await openShop(page, mixed);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await expectPageValue(editor(page), 'Buy tiles\n');
  await choose(page, 'Note', 'Decision');
  // The head stays out of the text, and so does the title that repeats the heading.
  await expectPageValue(editor(page), 'Buy tiles\n');
  await placePageCursor(editor(page), 9);
  await page.keyboard.type(' and grout');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect.poll(() => pages.get('plan.md')![0]).toBe('---\ntype: decision\n---\n# Plan\n\nBuy tiles and grout\n');
  await choose(page, 'Decision', 'Note');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect.poll(() => pages.get('plan.md')![0]).toBe('# Plan\n\nBuy tiles and grout\n');
});

test('two people see the type of a live page change, and typing goes on in the text', async ({ page }) => {
  const mock = new LiveMock('# Plan\n\nBuy tiles\n');
  await openShop(page, mixed, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await expectPageValue(editor(page), 'Buy tiles\n');
  await choose(page, 'Note', 'Decision');
  await expect.poll(() => mock.text).toBe('---\ntype: decision\n---\n# Plan\n\nBuy tiles\n');
  await expectPageValue(editor(page), 'Buy tiles\n');
  await placePageCursor(editor(page), 9);
  await page.keyboard.type(' now');
  await expect.poll(() => mock.text).toBe('---\ntype: decision\n---\n# Plan\n\nBuy tiles now\n');
  // The type is not part of what is typed, so undo still takes the typing back.
  await choose(page, 'Decision', 'Research');
  await editor(page).focus();
  await page.keyboard.press('Control+z');
  await expect.poll(() => mock.text).toBe('---\ntype: research\n---\n# Plan\n\nBuy tiles\n');
  await page.keyboard.press('Control+Shift+z');
  await expect.poll(() => mock.text).toBe('---\ntype: research\n---\n# Plan\n\nBuy tiles now\n');
  // Ben makes it a note: the head goes, and the person's cursor stays where it was.
  mock.remote([[23], mock.text.length - 23]);
  await expect(page.getByRole('button', { name: 'Type: Note', exact: true })).toBeVisible();
  await expectPageValue(editor(page), 'Buy tiles now\n');
  await page.keyboard.type(' please');
  await expect.poll(() => mock.text).toBe('# Plan\n\nBuy tiles now please\n');
  // A head Ben adds is not text here either.
  mock.remote([[0, '---', 'type: research', 'owner: Ben', '---', ''], mock.text.length]);
  await expect(page.getByRole('button', { name: 'Type: Research', exact: true })).toBeVisible();
  await expectPageValue(editor(page), 'Buy tiles now please\n');
  await choose(page, 'Research', 'Note');
  await expect.poll(() => mock.text).toBe('---\ntype: note\nowner: Ben\n---\n# Plan\n\nBuy tiles now please\n');
});

test('text between two dividers stays in sight', async ({ page }) => {
  const text = '---\nWarning: draft\n---\nBuy tiles\n';
  const mock = new LiveMock(text);
  await openShop(page, { 'plan.md': [text, day(7)] }, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await expectPageValue(editor(page), text);
  await choose(page, 'Note', 'Decision');
  await expect.poll(() => mock.text).toBe('---\ntype: decision\n---\n' + text);
  await expectPageValue(editor(page), text);
});

test('a comment and a suggestion stay on their words while the type changes', async ({ page }) => {
  const mock = new LiveMock('Buy blue tiles\n');
  mock.addComment('blue', 'Which blue?');
  mock.suggest(9, 14, 'paint');
  await openShop(page, { 'plan.md': ['Buy blue tiles\n', day(7)] }, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  const comment = page.locator('.live-comment-text');
  const old = page.locator('.cm-content .live-suggest-deleted');
  await expect(comment).toHaveText('blue');
  await expect(old).toHaveText('tiles');
  await choose(page, 'Note', 'Decision');
  await expect.poll(() => mock.text).toBe('---\ntype: decision\n---\nBuy blue tiles\n');
  await expect(comment).toHaveText('blue');
  await expect(old).toHaveText('tiles');
  await placePageCursor(editor(page), 0);
  await page.keyboard.type('Now ');
  await expect.poll(() => mock.text).toBe('---\ntype: decision\n---\nNow Buy blue tiles\n');
  await expect(comment).toHaveText('blue');
  mock.remote([[23], mock.text.length - 23]);
  await expect(page.getByRole('button', { name: 'Type: Note', exact: true })).toBeVisible();
  await expect(comment).toHaveText('blue');
  await expect(old).toHaveText('tiles');
});

test('a type chosen while offline is kept with the other waiting changes', async ({ page }) => {
  const mock = new LiveMock('Buy tiles\n');
  await openShop(page, { 'plan.md': ['Buy tiles\n', day(7)] }, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await expectPageValue(editor(page), 'Buy tiles\n');
  mock.offline = true;
  await choose(page, 'Note', 'Decision');
  await expect(page.locator('.live-status .live-status-words')).toHaveText('Offline · 1 change waiting');
  expect(mock.text).toBe('Buy tiles\n');
  await expectPageValue(editor(page), 'Buy tiles\n');
});

test('a person who can only read sees the type and cannot change it', async ({ page }) => {
  const mock = new LiveMock('---\ntype: decision\n---\n# Plan\n\nBuy tiles\n');
  mock.canEdit = false;
  await openShop(page, mixed, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Plan', level: 1 })).toBeVisible();
  await expect(page.locator('.page-tools').getByRole('img', { name: 'Decision', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: /^Type:/ })).toHaveCount(0);
});

test('a head typed by hand stays in sight, and the type follows it', async ({ page }) => {
  const mock = new LiveMock('Buy tiles\n');
  await openShop(page, { 'plan.md': ['Buy tiles\n', day(7)] }, mock);
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  await placePageCursor(editor(page), 0);
  await page.keyboard.insertText('---\ntype: decision\n---\n');
  await expect(page.getByRole('button', { name: 'Type: Decision', exact: true })).toBeVisible();
  await expect(editor(page)).toBeFocused();
  expect(await pageValue(editor(page))).toBe('---\ntype: decision\n---\nBuy tiles\n');
});

for (const title of ['Which paint and tiles we use in the kitchen and the hall', 'Plan']) test(`on a wide screen "${title}" has room beside or under the tools`, async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await openShop(page, mixed, new LiveMock(`# ${title}\n\nBuy tiles\n`));
  await rows(page).getByRole('link', { name: 'Plan', exact: true }).click();
  const heading = page.locator('.page-tools h1');
  await expect(heading).toHaveText(title);
  const words = (await heading.boundingBox())!;
  const tool = (await page.getByRole('button', { name: 'Assign', exact: true }).boundingBox())!;
  // A long title has a line of its own, and a short one shares the line of the tools.
  if (title.length > 24) expect(words.y).toBeGreaterThanOrEqual(tool.y + tool.height - 1);
  else expect(words.y).toBeLessThan(tool.y + tool.height / 2);
  expect(words.height).toBeLessThan(80);
  await expectNoHorizontalScroll(page);
});
