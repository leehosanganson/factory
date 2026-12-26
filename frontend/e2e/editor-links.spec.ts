import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, pageValue, placePageCursor, selectPageText } from './page-editor.js';

// Links between a notebook's pages: "[[" lists the pages, a pick writes a Markdown link, and links open from the text
// and the preview. A link to a page the notebook does not have looks different.
const menu = (page: Page) => page.getByRole('listbox', { name: 'Pages' });
const link = (page: Page, words: string) => page.locator('.cm-md-open-link').filter({ hasText: words });

async function openPreview(page: Page) {
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  return page.getByRole('region', { name: 'Preview', exact: true });
}

test('[[ lists the other pages, and a pick writes a link that opens the page', async ({ page }) => {
  const { editor, notebook } = await openEditor(page, 'Costs are in \n');
  // A page without links does not read the page list.
  expect(notebook.lists).toBe(0);
  await placePageCursor(editor, 'Costs are in '.length);
  await page.keyboard.type('[[');
  await expect(menu(page).getByRole('option')).toHaveText(['Budget', 'Paint colours']);
  await expect(menu(page).getByTitle('Paint colours')).toBeVisible();
  await page.keyboard.type('pai');
  await expect(menu(page).getByRole('option')).toHaveText(['Paint colours']);
  await page.keyboard.press('Enter');
  await expectPageValue(editor, 'Costs are in [Paint colours](paint-colours.md)\n');
  // Ctrl or Cmd with Enter opens the link the cursor is in. The page asks about its unsaved text first.
  await page.keyboard.press('ControlOrMeta+Enter');
  await page.getByRole('button', { name: 'Leave', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Paint colours', exact: true, level: 1 })).toBeVisible();
});

test('/ also starts a page link, and Escape leaves the brackets', async ({ page }) => {
  const { editor } = await openEditor(page, '');
  await placePageCursor(editor);
  await page.keyboard.type('/link\n');
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(menu(page)).toHaveCount(0);
  await expectPageValue(editor, '[[');
});

test('a link off the cursor line opens with a click, and one on it only with Ctrl or Cmd', async ({ page }) => {
  const body = 'See [the costs](budget.md) first\n\nThen paint\n';
  const { editor } = await openEditor(page, body, new LiveMock(title + body));
  await placePageCursor(editor);
  await expect(link(page, 'the costs')).toHaveText('the costs');
  await placePageCursor(editor, 6);
  await link(page, 'the costs').click();
  await expect(editor).toBeFocused();
  expect(new URL(page.url()).hash).toBe('#notebook/house-plan/plan.md');
  await link(page, 'the costs').click({ modifiers: ['ControlOrMeta'] });
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
  await page.goBack();
  await expectPageValue(editor, body);
  await placePageCursor(editor);
  await link(page, 'the costs').click();
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
});

test('reading and selecting a line keeps targets hidden until the caret enters a link', async ({ page }) => {
  const body = 'See [the costs](budget.md) and [tiles](https://tiles.example/list)';
  const { editor } = await openEditor(page, body);
  await placePageCursor(editor, 2);
  await expect(editor).toHaveText('See the costs and tiles');
  await placePageCursor(editor, 6);
  await expect(editor).toHaveText('See [the costs](budget.md) and tiles');
  await selectPageText(editor, 'the costs');
  await expect(editor).toHaveText('See the costs and tiles');
  await expectPageValue(editor, body);
});

test('a web link opens in a new tab', async ({ page, context }) => {
  await context.route('https://tiles.example/**', (route) => route.fulfill({ body: 'Tiles' }));
  const { editor } = await openEditor(page, 'See [tiles](https://tiles.example/list)\n\n');
  await placePageCursor(editor);
  const opened = context.waitForEvent('page');
  await link(page, 'tiles').click();
  await expect(await opened).toHaveURL('https://tiles.example/list');
});

test('a link to a missing page looks different in the text and the preview, and turns normal once the page exists', async ({ page }) => {
  const body = 'See [the costs](budget.md) and [the garden](garden.md) here\n\nThen paint\n';
  const { editor, notebook } = await openEditor(page, body);
  await placePageCursor(editor);
  await expect(link(page, 'the garden')).toHaveClass(/is-missing-page/);
  await expect(link(page, 'the garden')).toHaveAttribute('title', 'Missing page');
  await expect(link(page, 'the costs')).not.toHaveClass(/is-missing-page/);
  const colour = (words: string) => link(page, words).locator('.cm-md-link').first().evaluate((node) => getComputedStyle(node).color);
  expect(await colour('the garden')).not.toBe(await colour('the costs'));
  const preview = await openPreview(page);
  await expect(preview.getByRole('link', { name: 'the garden (missing page)', exact: true })).toBeVisible();
  await expect(preview.getByRole('link', { name: 'the costs', exact: true })).toHaveAttribute('href', '#notebook/house-plan/budget.md');
  notebook.pages.push({ file: 'garden.md', title: 'Garden' });
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Write', exact: true }).click();
  await placePageCursor(editor);
  await page.keyboard.type('[[');
  await expect(link(page, 'the garden')).not.toHaveClass(/is-missing-page/);
});

// Each address looks like a page or a link, but must not open anything.
const hostile = ['javascript:alert(1)', 'JaVaScRiPt:alert(1)', 'javascript:x.md', 'javascript%3Ax.md', '../x.md', '..%2Fx.md', '%2e%2e%2fx.md', '..%5Cx.md', 'a%2Fb.md', '//x.md', 'x.md?q', 'x%3Fq.md', 'x.md:'];

test('an address that is not a page or a web address is never a link, in the text or the preview', async ({ page, context }) => {
  const body = hostile.map((address, index) => `[bad ${index}](${address})\n\n`).join('') + 'See [the costs](budget.md)\n\nEnd\n';
  const { editor } = await openEditor(page, body);
  await placePageCursor(editor);
  // The real page link shows that links are drawn, and it is the only one.
  await expect(page.locator('.cm-md-open-link')).toHaveText(['the costs']);
  const opened: string[] = [];
  context.on('page', (tab) => opened.push(tab.url()));
  for (const [index, address] of hostile.entries()) {
    const line = page.locator('.cm-line').filter({ hasText: new RegExp(`^bad ${index}$`) });
    await line.click({ position: { x: 20, y: 10 }, modifiers: ['ControlOrMeta'] });
    await placePageCursor(editor, at(await pageValue(editor), `(${address})`) + 2);
    await page.keyboard.press('ControlOrMeta+Enter');
    expect(new URL(page.url()).hash, address).toBe('#notebook/house-plan/plan.md');
    await placePageCursor(editor);
  }
  expect(opened).toEqual([]);
  const preview = await openPreview(page);
  await expect(preview.getByText('bad 0 (javascript:alert(1))')).toBeVisible();
  await expect(preview.locator('a')).toHaveText(['the costs']);
});

test('another person typing while the page list is open and while the link goes in loses nothing', async ({ page }) => {
  const body = 'Costs: \n\nCall the tiler\n';
  const mock = new LiveMock(title + body);
  mock.suggest(at(mock.text, 'tiler'), at(mock.text, 'tiler') + 5, 'plumber');
  const { editor } = await openEditor(page, body, mock);
  await placePageCursor(editor, 'Costs: '.length);
  await page.keyboard.type('[[');
  await expect(menu(page)).toBeVisible();
  await expect.poll(() => mock.text).toContain('[[');
  // Ben types right before the brackets: the list stays on them.
  mock.remote(insertStep(mock.text.length, at(mock.text, '[['), 'about '));
  await expectPageValue(editor, /^Costs: about \[\[\n/);
  await expect(menu(page)).toBeVisible();
  mock.hold('client-1');
  await page.keyboard.type('bud');
  await page.keyboard.press('Enter');
  mock.remote(insertStep(mock.text.length, title.length, 'All '));
  mock.remote(insertStep(mock.text.length, mock.text.length, 'Ben: today'));
  mock.release('client-1');
  const expected = 'All Costs: about [Budget](budget.md)\n\nCall the tiler\nBen: today';
  await expectPageValue(editor, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  expect(mock.suggestions[0]).toMatchObject({ status: 'open', from: at(mock.text, 'tiler') });
});

test('links and the page list at both widths, light and dark', async ({ page }) => {
  const body = 'See [Budget](budget.md) and [Garden](garden.md) before you order.\n\n';
  const { editor } = await openEditor(page, body, new LiveMock(title + body));
  await placePageCursor(editor);
  await page.keyboard.type('Colours: [[');
  await expect(menu(page)).toBeVisible();
  await shoot(page, 'page-links');
  for (const row of await menu(page).getByRole('option').all()) expect((await row.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await menu(page).getByRole('option', { name: 'Budget' }).click();
  await expectPageValue(editor, body + 'Colours: [Budget](budget.md)');
});
