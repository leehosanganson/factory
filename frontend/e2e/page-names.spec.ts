import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { linkedPage, pageLink } from '../src/page-links.js';
import { isPagePath, pageFileName } from '../src/page-names.js';
import { pageTitle } from '../src/live/transport.js';
import { expect, test } from './fixture.js';
import { LiveMock } from './live-mock.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { expectPageValue, pageValue, placePageCursor } from './page-editor.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Pages have the names people give them. The notebook is a mock that keeps its pages by file name, as the folder does.
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const root = '/ui/api/v1/folder/notebooks';
const names = ['Opening hours.md', 'Café – Plan (2027).md', '100% [draft] #1.md', '日本語.md', "Tom & Jerry's + 50%25.md", 'v1..v2.md', 'plan.md'];

async function openShop(page: Page, texts: Record<string, string>) {
  const pages = new Map(Object.entries(texts));
  const refused: string[] = [];
  const about = (file: string) => ({ file, title: pageTitle(file, pages.get(file)!), hash: sha(pages.get(file)!), size: pages.get(file)!.length, updated_at: '2026-12-24T09:00:00Z' });
  await page.route(`**${root}**`, (route: Route) => {
    const url = new URL(route.request().url());
    const path = url.pathname.slice(root.length);
    const missing = () => route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'shop', title: 'Shop' }] } });
    if (path === '/shop/pages') return route.fulfill({ json: { pages: [...pages.keys()].map(about), truncated: false, skipped: [] } });
    if (path === '/search') {
      const query = url.searchParams.get('q')!.toLowerCase();
      const results = [...pages.keys()].map(about).filter(({ title }) => title.toLowerCase().includes(query)).map(({ file, title }) => ({ notebook: 'shop', notebook_title: 'Shop', file, title, snippet: '' }));
      return route.fulfill({ json: { results, truncated: false } });
    }
    const [, written, after] = /^\/shop\/pages\/([^/]+)(\/.*)?$/.exec(path) ?? [];
    if (!written) return missing();
    const file = decodeURIComponent(written);
    if (after === '/history' && pages.has(file)) return route.fulfill({ json: { versions: [{ id: 'a'.repeat(40), time: '2026-12-24T09:00:00Z', who: 'Ana', description: 'Ana edited the page' }], truncated: false } });
    if (after === '/links' && pages.has(file)) {
      const links = [...pages.keys()].filter((other) => other !== file && [...pages.get(other)!.matchAll(/\]\(([^)]*)\)/g)].some(([, address]) => linkedPage(address) === file)).map((other) => ({ ...about(other), snippet: '' }));
      return route.fulfill({ json: { links } });
    }
    if (after) return missing();
    if (route.request().method() === 'PUT') {
      const { content, base_hash: base } = route.request().postDataJSON() as { content: string; base_hash: string };
      const taken = [...pages.keys()].some((other) => other.toLowerCase() === file.toLowerCase());
      if (!base && taken) {
        refused.push(file);
        return route.fulfill({ status: 409, json: { error: { code: 'page_exists', message: 'This page already exists.' } } });
      }
      pages.set(file, content);
      return route.fulfill({ json: { page: about(file) } });
    }
    return pages.has(file) ? route.fulfill({ json: { page: about(file), content: pages.get(file) } }) : missing();
  });
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(`${runtime.url}#notebook/shop`);
  const token = page.getByLabel('Access token');
  const heading = page.getByRole('heading', { name: 'Shop', level: 1 });
  await expect(token.or(heading)).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(heading).toBeVisible();
  return { pages, refused };
}

const hash = (page: Page) => new URL(page.url()).hash;

for (const width of [1280, 390]) test(`a page called Opening hours is made, edited, linked, found and has a history, at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const { pages } = await openShop(page, { 'plan.md': '# Plan\n\nWe open \n' });
  await page.getByRole('button', { name: 'New page', exact: true }).click();
  const name = page.getByLabel('Page title', { exact: true });
  await expect(name).toBeFocused();
  await expect(page.getByRole('button', { name: 'Create page', exact: true })).toBeDisabled();
  await name.fill('Opening hours');
  await expectNoHorizontalScroll(page);
  await name.press('Enter');
  await expect(page.getByRole('heading', { name: 'Opening hours', exact: true, level: 1 })).toBeVisible();
  expect(hash(page)).toBe('#notebook/shop/Opening%20hours.md');
  expect(pages.get('Opening hours.md')).toBe('# Opening hours\n\n');

  const editor = page.getByLabel('Page text');
  await placePageCursor(editor);
  await page.keyboard.type('Nine to five');
  await page.keyboard.press('ControlOrMeta+s');
  await expect(page.locator('main').getByText('Saved.', { exact: true })).toBeVisible();
  expect(pages.get('Opening hours.md')).toBe('# Opening hours\n\nNine to five');

  await page.goto(page.url().replace(/#.*/, '#notebook/shop/plan.md'));
  await expect(page.getByRole('heading', { name: 'Plan', exact: true, level: 1 })).toBeVisible();
  await placePageCursor(editor, 'We open '.length);
  await page.keyboard.type('[[open');
  await expect(page.getByRole('listbox', { name: 'Pages' }).getByRole('option')).toHaveText(['Opening hours']);
  await page.keyboard.press('Enter');
  await expectPageValue(editor, 'We open [Opening hours](Opening%20hours.md)\n');
  await page.keyboard.press('ControlOrMeta+s');
  await expect(page.locator('main').getByText('Saved.', { exact: true })).toBeVisible();
  expect(pages.get('plan.md')).toContain('(Opening%20hours.md)');
  const link = page.locator('.cm-md-open-link').filter({ hasText: 'Opening hours' });
  await expect(link).not.toHaveClass(/is-missing-page/);
  await page.keyboard.press('ControlOrMeta+Enter');
  await expect(page.getByRole('heading', { name: 'Opening hours', exact: true, level: 1 })).toBeVisible();
  await expect(page.locator('main').getByRole('link', { name: 'Plan', exact: true })).toHaveAttribute('href', '#notebook/shop/plan.md');

  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('link', { name: 'History', exact: true }).or(page.getByRole('menuitem', { name: 'History', exact: true })).first().click();
  await expect.poll(() => hash(page)).toBe('#notebook/shop/Opening%20hours.md/history');
  await expect(page.locator('main').getByText('Ana').first()).toBeVisible();

  await page.keyboard.press('Control+k');
  await page.getByRole('combobox', { name: 'Search commands and pages', exact: true }).fill('opening');
  await page.getByRole('group', { name: 'Pages', exact: true }).getByRole('option', { name: /^Opening hours/ }).click();
  await expect.poll(() => hash(page)).toBe('#notebook/shop/Opening%20hours.md');
  await expect(page.getByRole('heading', { name: 'Opening hours', exact: true, level: 1 })).toBeVisible();
});

test('a second page with the same title gets a number', async ({ page }) => {
  const { pages, refused } = await openShop(page, { 'opening hours.md': '# opening hours\n' });
  await page.getByRole('button', { name: 'New page', exact: true }).click();
  await page.getByLabel('Page title', { exact: true }).fill('Opening hours');
  await page.getByRole('button', { name: 'Create page', exact: true }).click();
  await expect.poll(() => hash(page)).toBe('#notebook/shop/Opening%20hours%202.md');
  expect([...pages.keys()]).toEqual(['opening hours.md', 'Opening hours 2.md']);
  expect(refused).toEqual(['Opening hours.md']);
});

test('every page name opens from the list, and links to it in both forms open it', async ({ page }) => {
  const links = names.flatMap((file, index) => [`[good ${index}](${encodeURIComponent(file).replace(/\(/g, '%28').replace(/\)/g, '%29')})`, `[angle ${index}](<${file.replace('%25', '%2525')}>)`]);
  const text = `Start\n\n${links.join('\n\n')}\n\n[gone](<Not here.md>)\n`;
  const { pages } = await openShop(page, { ...Object.fromEntries(names.map((file) => [file, 'Words\n'])), 'links.md': `# Links\n\n${text}` });
  for (const file of names) {
    await page.getByRole('list', { name: 'Pages' }).getByRole('link', { name: pageTitle(file, ''), exact: true }).click();
    await expect.poll(() => hash(page)).toBe(`#notebook/shop/${encodeURIComponent(file)}`);
    await expectPageValue(page.getByLabel('Page text'), 'Words\n');
    await page.goBack();
  }
  await page.getByRole('list', { name: 'Pages' }).getByRole('link', { name: 'Links', exact: true }).click();
  const editor = page.getByLabel('Page text');
  await placePageCursor(editor);
  expect(await pageValue(editor)).toBe(text);
  await expect(page.locator('.cm-md-open-link')).toHaveCount(links.length + 1);
  await expect(page.locator('.cm-md-open-link.is-missing-page')).toHaveText(['gone']);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const preview = page.getByRole('region', { name: 'Preview', exact: true });
  for (const [index, file] of names.entries()) {
    for (const words of [`good ${index}`, `angle ${index}`]) await expect(preview.getByRole('link', { name: words, exact: true })).toHaveAttribute('href', `#notebook/shop/${encodeURIComponent(file)}`);
  }
  await expect(preview.getByRole('link', { name: 'gone (missing page)', exact: true })).toBeVisible();
  await preview.getByRole('link', { name: 'angle 2', exact: true }).click();
  await expect.poll(() => hash(page)).toBe('#notebook/shop/100%25%20%5Bdraft%5D%20%231.md');
  expect(pages.size).toBe(names.length + 1);
});

test('a page with a human name is edited live, and an agent change to it is kept', async ({ page }) => {
  const file = 'Café – Plan (2027).md';
  const text = '# Café – Plan (2027)\n\nOpen on Monday.\n';
  await openShop(page, { [file]: text });
  const mock = new LiveMock(text);
  mock.suggest(text.indexOf('Monday'), text.indexOf('Monday') + 6, 'Tuesday');
  await mock.attach(page, 'shop', file);
  await page.getByRole('list', { name: 'Pages' }).getByRole('link', { name: 'Café – Plan (2027)', exact: true }).click();
  await expect(page.locator('.live-suggest-insert')).toHaveText('Tuesday');
  await page.getByRole('region', { name: 'Suggestions' }).getByRole('button', { name: /^Keep/ }).first().click();
  const editor = page.getByLabel('Page text');
  await expectPageValue(editor, 'Open on Tuesday.\n');
  await placePageCursor(editor, 0);
  await page.keyboard.type('Soon. ');
  await expect.poll(() => mock.text).toBe('# Café – Plan (2027)\n\nSoon. Open on Tuesday.\n');
});

test('the browser names and reads pages as the server does', () => {
  const [woman, joiner, pan, override] = [0x1f469, 0x200d, 0x1f373, 0x202e].map((code) => String.fromCodePoint(code));
  // The same cases as TestPageFileName in internal/projectsfolder/page_name_test.go.
  const long = '日'.repeat(80);
  for (const [title, attempt, want] of [
    ['Opening hours', 1, 'Opening hours.md'], ['Opening hours', 2, 'Opening hours 2.md'], ['Opening hours.md', 3, 'Opening hours 3.md'], ['Café – Plan (2027)'.normalize('NFD'), 1, 'Café – Plan (2027).md'],
    ['100% [draft] #1', 1, '100% [draft] #1.md'], ['日本語', 1, '日本語.md'], ['  Tea \t and\n cake  ', 1, 'Tea and cake.md'], ['Kitchen: costs 9/10 at 10:30?', 1, 'Kitchen costs 9-10 at 10-30.md'],
    ['..\\..\\etc/passwd', 1, 'etc-passwd.md'], ['-rf ~', 1, 'rf ~.md'], ['The end...', 1, 'The end.md'], [`a${override}b`, 1, 'ab.md'], [`Cook ${woman}${joiner}${pan}`, 1, `Cook ${woman}${joiner}${pan}.md`],
    ['con', 1, 'Page con.md'], ['con', 2, 'con 2.md'], ['id_card', 1, 'Page id_card.md'], ['my.env', 1, 'Untitled.md'], ['???', 1, 'Untitled.md'], ['', 2, 'Untitled 2.md'],
    ['a'.repeat(200), 1, `${'a'.repeat(120)}.md`], ['a'.repeat(200), 12, `${'a'.repeat(117)} 12.md`], [long, 1, `${'日'.repeat(66)}.md`], [long, 2, `${'日'.repeat(66)} 2.md`],
  ] as const) {
    expect(pageFileName(title, attempt), title).toBe(want);
    expect(isPagePath(`pages/${want}`), want).toBe(true);
  }
  for (const file of names) {
    expect(isPagePath(`pages/${file}`), file).toBe(true);
    expect(linkedPage(/\((.*)\)$/.exec(pageLink({ file, title: 'x' }))![1]), file).toBe(file);
  }
  expect(isPagePath('pages/con.md')).toBe(true);
  for (const path of ['pages/a/b.md', 'pages/-a.md', 'pages/..md', 'pages/a.txt', 'notes.txt', 'pages/a?.md', `pages/a${override}b.md`, 'pages/Café.md'.normalize('NFD'), 'pages/Con.md', 'pages/my.env.md', 'pages/A .md']) expect(isPagePath(path), path).toBe(false);
  expect(pageTitle('house-plan.md', '')).toBe('House plan');
  expect(pageTitle('Opening-hours v2.md', '')).toBe('Opening-hours v2');
});
