import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue, placePageCursor, selectedPageText, selectPageText, setPageText } from './page-editor.js';

// The page editor's formatting toolbar, its Preview, and the page's Copy formatted text button, against mocked folder routes.
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.\n';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const copyControl = 'Copy formatted text';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

// openEditor signs in, opens the page and starts editing it, then fills the editor with text.
async function openEditor(page: Page, text = pageText) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();

  const area = page.getByLabel('Page text');
  await area.fill(text.replace(/^# Renovation plan\n+/, ''));
  return area;
}

// select sets the editor's selection to the first occurrence of `words` in its text.
async function select(page: Page, words: string) {
  await selectPageText(page.getByLabel('Page text'), words);
}

test('the formatting toolbar has named buttons that are at least 44 px tall', async ({ page }) => {
  await openEditor(page);
  await select(page, 'kitchen');
  const toolbar = page.getByRole('group', { name: 'Formatting', exact: true });
  for (const name of ['Heading', 'Bold', 'Italic', 'Bulleted list', 'Numbered list', 'Checklist item', 'Link']) {
    const button = toolbar.getByRole('button', { name, exact: true });
    await expect(button).toBeVisible();
    const box = await button.boundingBox();
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
});

test('Bold wraps the selected words and keeps them selected', async ({ page }) => {
  await openEditor(page);
  await select(page, 'kitchen');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Bold', exact: true }).click();
  const area = page.getByLabel('Page text');
  await expectPageValue(area, 'The **kitchen** needs new cabinets.\n');
  expect(await selectedPageText(area)).toBe('kitchen');
});

test('Ctrl+B and Ctrl+I format the selection from the keyboard', async ({ page }) => {
  await openEditor(page);
  await select(page, 'cabinets');
  await page.getByLabel('Page text').press('Control+b');
  await expectPageValue(page.getByLabel('Page text'), 'The kitchen needs new **cabinets**.\n');
  await select(page, 'needs');
  await page.getByLabel('Page text').press('Control+i');
  await expectPageValue(page.getByLabel('Page text'), 'The kitchen *needs* new **cabinets**.\n');
});

test('Ctrl+S saves the typed text and the Save button goes away', async ({ page }) => {
  const saves: { content: string; base_hash: string }[] = [];
  await openEditor(page, pageText);
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages/plan.md', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    const body = route.request().postDataJSON() as { content: string; base_hash: string };
    saves.push(body);
    return route.fulfill({ json: { page: { ...pageInfo(), hash: sha(body.content), size: Buffer.byteLength(body.content) } } });
  });
  const area = page.getByLabel('Page text');
  await area.fill('The kitchen needs new cabinets and a sink.\n');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
  await area.press('Control+s');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(saves).toHaveLength(1);
  expect(saves[0].content).toContain('The kitchen needs new cabinets and a sink.');
  expect(saves[0].base_hash).toBe(sha(pageText));
});

test('an empty selection inserts a placeholder that is selected for typing', async ({ page }) => {
  const area = await openEditor(page, 'Start here\n');
  await placePageCursor(area);
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Formatting', exact: true }).click();
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Link', exact: true }).click();
  await expectPageValue(area, 'Start here\n[link text](https://)');
  await page.keyboard.type('Plans');
  await expectPageValue(area, 'Start here\n[Plans](https://)');
});

test('lists and headings prefix each line the selection touches', async ({ page }) => {
  const area = await openEditor(page, 'Buy tiles\nHire a plumber\n');
  const toolbar = page.getByRole('group', { name: 'Formatting', exact: true });
  await select(page, 'Buy tiles\nHire a plumber');
  await toolbar.getByRole('button', { name: 'Bulleted list', exact: true }).click();
  await expectPageValue(area, '- Buy tiles\n- Hire a plumber\n');
  await setPageText(area, 'Buy tiles\nHire a plumber\n');
  await select(page, 'Buy tiles\nHire a plumber');
  await toolbar.getByRole('button', { name: 'Numbered list', exact: true }).click();
  await expectPageValue(area, '1. Buy tiles\n2. Hire a plumber\n');
  await setPageText(area, 'Buy tiles\nHire a plumber\n');
  await select(page, 'Hire a plumber');
  await toolbar.getByRole('button', { name: 'Checklist item', exact: true }).click();
  await expectPageValue(area, 'Buy tiles\n- [ ] Hire a plumber\n');
  await setPageText(area, 'Buy tiles\n');
  await select(page, 'Buy tiles');
  await toolbar.getByRole('button', { name: 'Heading', exact: true }).click();
  await expectPageValue(area, '# Buy tiles\n');
});

test('words typed in front of a heading stay in the heading', async ({ page }) => {
  const area = await openEditor(page, 'Rooms first\n\n## Budget\n');
  const heading = 'Rooms first\n\n'.length;
  await placePageCursor(area, heading);
  await page.keyboard.type('Our ');
  await expectPageValue(area, 'Rooms first\n\n## Our Budget\n');
  await page.keyboard.press('Control+z');
  await expectPageValue(area, 'Rooms first\n\n## Budget\n');
  // A # still makes the heading one level smaller, and other lines take what is typed where it is typed.
  await placePageCursor(area, heading);
  await page.keyboard.type('#');
  await expectPageValue(area, 'Rooms first\n\n### Budget\n');
  await placePageCursor(area, 0);
  await page.keyboard.type('All ');
  await expectPageValue(area, 'All Rooms first\n\n### Budget\n');
});

test('a # line in a code block takes words where they are typed', async ({ page }) => {
  const area = await openEditor(page, '```\n# make it\n```\n\n    # indented\n\n<pre>\n# raw\n</pre>\n');
  await placePageCursor(area, '```\n'.length);
  await page.keyboard.type('Now ');
  await expectPageValue(area, '```\nNow # make it\n```\n\n    # indented\n\n<pre>\n# raw\n</pre>\n');
  await placePageCursor(area, '```\nNow # make it\n```\n\n    # indented\n\n<pre>\n'.length);
  await page.keyboard.type('Now ');
  await expectPageValue(area, '```\nNow # make it\n```\n\n    # indented\n\n<pre>\nNow # raw\n</pre>\n');
});

test('words typed over a selected heading replace it', async ({ page }) => {
  const area = await openEditor(page, '## Budget\n\nTiles\n');
  await selectPageText(area, [0, '## Budget'.length]);
  await page.keyboard.type('Costs');
  await expectPageValue(area, 'Costs\n\nTiles\n');
});

test('the preview shows the formatting as the page will read it', async ({ page }) => {
  await openEditor(page);
  await select(page, 'kitchen');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Bold', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  const preview = page.getByRole('region', { name: 'Preview', exact: true });
  await expect(preview.locator('strong')).toHaveText('kitchen');
  await expectPageValue(page.getByLabel('Page text'), 'The **kitchen** needs new cabinets.\n');
});

test('every page menu item is words only, has the same text size, and lines up with the others', async ({ page }) => {
  await openEditor(page, 'The kitchen needs new cabinets and taps.\n');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  const menu = page.locator('.page-tools .download-options');
  await expect(menu.getByRole('button', { name: 'Copy formatted text', exact: true })).toBeVisible();
  await expect(menu.getByRole('button', { name: 'Edit Markdown title', exact: true })).toBeVisible();
  await expect(menu.getByRole('button', { name: 'Discard edits', exact: true })).toBeVisible();
  const items = await menu.locator(':scope > :is(a, button)').evaluateAll(nodes => nodes.map(node => {
    const range = document.createRange();
    range.selectNodeContents(node.lastChild as Node);
    return { name: node.textContent, size: getComputedStyle(node).fontSize, icons: node.querySelectorAll('svg').length, textLeft: Math.round(range.getBoundingClientRect().left) };
  }));
  expect(items.length).toBeGreaterThan(8);
  for (const item of items) {
    expect(item.icons, item.name ?? '').toBe(0);
    expect(item.size, item.name ?? '').toBe(items[0].size);
    expect(item.textLeft, item.name ?? '').toBe(items[0].textLeft);
  }
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('Write is the default, and the toolbar hides in Preview', async ({ page }) => {
    await openEditor(page);
    const write = page.getByRole('button', { name: 'Write', exact: true });
    const preview = page.getByRole('button', { name: 'Preview', exact: true });
    await expect(page.getByLabel('Page text')).toBeVisible();
    await select(page, 'kitchen');
    await expect(page.getByRole('group', { name: 'Formatting', exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await preview.click();
    await expect(page.getByRole('group', { name: 'Formatting', exact: true })).toBeHidden();
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await write.click();
    await select(page, 'kitchen');
    await expect(page.getByRole('group', { name: 'Formatting', exact: true })).toBeVisible();
  });
});

test('Copy formatted text puts HTML and plain text on the clipboard', async ({ page }) => {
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
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: pageInfo(), content: '# Renovation plan\n\nThe **kitchen** needs:\n\n- new cabinets\n\n| Item | Cost |\n| --- | --- |\n| Cabinets | $8,400 |\n' } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: copyControl, exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied.' })).toBeVisible();
  const copied = await page.evaluate(() => (window as unknown as { __copied: Record<string, string>[] }).__copied);
  expect(copied).toHaveLength(1);
  const html = copied[0]['text/html'];
  expect(html).toContain('<h1>Renovation plan</h1>');
  expect(html).toContain('<strong>kitchen</strong>');
  expect(html).toContain('new cabinets</li>');
  expect(html).toContain('<table>');
  expect(copied[0]['text/plain']).toContain('new cabinets');
});

test('Copy formatted text says so when the browser has no clipboard', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
  });
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: copyControl, exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: "won't let Factory copy the page" })).toBeVisible();
});

test('Ctrl+Shift+B does not add bold marks', async ({ page }) => {
  const area = await openEditor(page, 'kitchen plan');
  await select(page, 'kitchen');
  await area.press('Control+Shift+B');
  await expectPageValue(area, 'kitchen plan');
});

test('formatting applies and keeps the selection without the browser\'s insertText command', async ({ page }) => {
  await page.addInitScript(() => {
    document.execCommand = () => false;
  });
  const area = await openEditor(page, 'kitchen plan');
  await select(page, 'kitchen');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Bold', exact: true }).click();
  await expectPageValue(area, '**kitchen** plan');
  expect(await selectedPageText(area)).toBe('kitchen');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Heading', exact: true }).click();
  await expectPageValue(area, '# **kitchen** plan');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Heading', exact: true }).click();
  await area.press('End');
  await area.pressSequentially('!');
  await expectPageValue(area, '# **kitchen** plan!');
});

test('Copy formatted text leaves out the sideways-scroll cue of a wide table on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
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
  const wide = '# Renovation plan\n\n| Room | Item | Supplier | Delivery | Fitting | Cost | Notes |\n| --- | --- | --- | --- | --- | --- | --- |\n| Kitchen | Cabinets | Northwood Joinery | 12 January | 19 January | $8,400 | Oak fronts |\n';
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: pageInfo(), content: wide } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByText('Scroll sideways to see more columns')).toBeVisible();
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: copyControl, exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied.' })).toBeVisible();
  const copied = await page.evaluate(() => (window as unknown as { __copied: Record<string, string>[] }).__copied);
  expect(copied[0]['text/html']).toContain('Northwood Joinery');
  expect(copied[0]['text/html']).not.toContain('Scroll sideways');
  expect(copied[0]['text/plain']).toContain('Northwood Joinery');
  expect(copied[0]['text/plain']).not.toContain('Scroll sideways');
});
