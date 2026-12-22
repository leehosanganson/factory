import { expect, test } from './fixture.js';
import type { Locator } from '@playwright/test';
import { at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, placePageCursor } from './page-editor.js';

// Tab, Shift+Tab and Enter in a pipe table.
const table = '| Item | Price |\n| --- | ---: |\n| Tiles | 40 |\n| Paint | 25 |\n';

// put places the cursor right after words in the body.
const put = (editor: Locator, body: string, words: string) => placePageCursor(editor, at(body, words) + words.length);

test('Tab and Shift+Tab go from cell to cell over the row of dashes', async ({ page }) => {
  const body = `Shopping\n\n${table}\nDone\n`;
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'Item');
  await page.keyboard.press('Tab');
  await page.keyboard.type('s');
  await page.keyboard.press('Tab');
  await page.keyboard.type('!');
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.type('(EUR)');
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.type('s');
  await expectPageValue(editor, body.replace('Item', 'Items').replace('Price', 'Prices(EUR)').replace('Tiles', 'Tiles!'));
});

test('Tab in the last cell and Shift+Tab in the first leave the text', async ({ page }) => {
  const { editor } = await openEditor(page, table);
  await put(editor, table, '25');
  await page.keyboard.press('Tab');
  await expect(editor).not.toBeFocused();
  await put(editor, table, 'Item');
  await page.keyboard.press('Shift+Tab');
  await expect(editor).not.toBeFocused();
  await expectPageValue(editor, table);
});

test('Enter goes down a column, adds a row after the last one, and an empty added row ends the table', async ({ page }) => {
  const { editor } = await openEditor(page, table);
  await put(editor, table, 'Price');
  await page.keyboard.press('Enter');
  await page.keyboard.type('0');
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Grout');
  await page.keyboard.press('Tab');
  await page.keyboard.type('9');
  await expectPageValue(editor, table.replace('40', '400') + '| Grout | 9 |\n');
  await page.keyboard.press('Enter');
  await expectPageValue(editor, table.replace('40', '400') + '| Grout | 9 |\n|  |  |\n');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Total 74');
  await expectPageValue(editor, table.replace('40', '400') + '| Grout | 9 |\nTotal 74\n');
});

test('one undo takes back an added row', async ({ page }) => {
  const { editor } = await openEditor(page, table);
  await put(editor, table, '25');
  await page.keyboard.type('0');
  await page.keyboard.press('Enter');
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, table.replace('25', '250'));
});

test('a table without outer pipes, an escaped pipe, and lines that only look like a table', async ({ page }) => {
  const body = 'a \\| b | c\n--- | ---\nd | e\n\n- one | two\n\n```\n| x | y |\n| - | - |\n| 1 | 2 |\n```\n';
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'a ');
  await page.keyboard.press('Tab');
  await page.keyboard.type('!');
  await expectPageValue(editor, body.replace('| c', '| c!'));
  const now = body.replace('| c', '| c!');
  await put(editor, now, 'one');
  await page.keyboard.press('Enter');
  await expectPageValue(editor, now.replace('one |', 'one\n|'));
  await page.keyboard.press('ControlOrMeta+z');
  await put(editor, now, 'x');
  await page.keyboard.press('Tab');
  await expect(editor).not.toBeFocused();
});

test('the table menu, then Tab, fills a table without the mouse', async ({ page }) => {
  const { editor } = await openEditor(page, '');
  await placePageCursor(editor);
  await page.keyboard.type('/table\nItem');
  for (const words of ['Price', 'Tiles', '40']) {
    await page.keyboard.press('Tab');
    await page.keyboard.type(words);
  }
  await page.keyboard.press('Enter');
  await page.keyboard.type('Paint');
  await expectPageValue(editor, '| Item | Price |\n| --- | --- |\n| Tiles | 40 |\n| Paint |  |\n');
});

test('another person typing in the table while a row is added and cells are filled loses nothing', async ({ page }) => {
  const mock = new LiveMock(title + table);
  mock.suggest(at(mock.text, 'Paint'), at(mock.text, 'Paint') + 5, 'Primer');
  const { editor } = await openEditor(page, table, mock);
  await put(editor, table, '25');
  mock.hold('client-1');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Grout');
  // Ben changes a price, and adds a row in the same place, before this row reaches the server.
  mock.remote(insertStep(mock.text.length, at(mock.text, '40') + 2, '5'));
  mock.remote(insertStep(mock.text.length, at(mock.text, '| Paint'), '| Glue | 3 |\n'));
  mock.release('client-1');
  await expectPageValue(editor, /Grout/);
  await expectPageValue(editor, /\| Glue \| 3 \|/);
  await page.keyboard.press('Tab');
  await page.keyboard.type('9');
  const expected = '| Item | Price |\n| --- | ---: |\n| Tiles | 405 |\n| Glue | 3 |\n| Paint | 25 |\n| Grout | 9 |\n';
  await expectPageValue(editor, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  expect(mock.suggestions[0]).toMatchObject({ status: 'open', from: at(mock.text, 'Paint') });
});

test('cells keep inline formatting and protect a row from typed and pasted separators', async ({ page }) => {
  const body = table.replace('Tiles', '**Tiles**').replace('40', '`40`').replace('Paint', '[Paint](https://example.org)');
  const { editor } = await openEditor(page, body);
  const grid = editor.locator('.cm-table');
  await expect(grid.locator('.cm-table-cell')).toHaveCount(6);
  await expect(grid.locator('.cm-table-head .cm-table-cell').last()).toHaveCSS('text-align', 'right');
  await expect(grid.locator('.cm-md-strong')).toHaveText('Tiles');
  await expect(grid.locator('.cm-md-code')).toHaveText('40');
  await expect(grid.locator('.cm-md-link').first()).toBeVisible();
  await expect(grid).not.toContainText('|');
  await expect(grid).not.toContainText('---');
  await grid.locator('.cm-table-cell').first().click();
  await expectPageValue(editor, body);
  await page.keyboard.type('|');
  await expectPageValue(editor, body.replace('Item', 'Item\\|'));
  await editor.evaluate(node => {
    const clipboardData = new DataTransfer();
    clipboardData.setData('text/plain', 'A|B\nC');
    node.dispatchEvent(new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }));
  });
  await expectPageValue(editor, body.replace('Item', 'Item\\|A\\|B C'));
});

test('the table controls work by keyboard and pointer at phone width', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { editor } = await openEditor(page, table);
  const button = (name: string) => editor.getByRole('button', { name, exact: true });
  await put(editor, table, 'Tiles');
  await page.keyboard.press('Shift+F10');
  await expect(button('Add row')).toBeFocused();
  await page.keyboard.press('Enter');
  await expectPageValue(editor, table.replace('| Paint', '|  |  |\n| Paint'));
  await button('Delete row').click();
  await expectPageValue(editor, table);
  await button('Add column').click();
  await expect(editor.locator('.cm-table-cell')).toHaveCount(9);
  expect(await editor.locator('.cm-table').evaluate(node => node.scrollWidth > node.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  for (const action of await editor.getByRole('button').all()) {
    const rect = await action.boundingBox();
    expect(Math.min(rect!.height, rect!.width)).toBeGreaterThanOrEqual(44);
  }
  await page.keyboard.press('Tab');
  await expect.poll(() => editor.locator('.cm-table').evaluate(node => node.scrollLeft)).toBeGreaterThan(0);
  await page.keyboard.press('Shift+Tab');
  await button('Delete column').click();
  await expectPageValue(editor, table);
  await button('Delete table').click();
  await expectPageValue(editor, '');
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, table);
  await page.keyboard.press('Control+y');
  await expectPageValue(editor, '');
});

test('arrows cross cells and skip the divider; Escape leaves the editor', async ({ page }) => {
  const body = 'Start\n\n' + table + 'End';
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'Item');
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.type('0');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.type('The ');
  await expectPageValue(editor, body.replace('40', '400').replace('End', 'The End'));
  await put(editor, body, 'Item');
  await page.keyboard.press('Escape');
  await expect(editor).not.toBeFocused();
});

test('broken rows and fenced tables stay text', async ({ page }) => {
  const body = '```\n' + table + '```\n\n' + table.replace('| Paint | 25 |', '| Paint |');
  const { editor } = await openEditor(page, body);
  await expect(editor.locator('.cm-table')).toHaveCount(0);
  await expectPageValue(editor, body);
});

test('a table at both widths, light and dark', async ({ page }) => {
  const { editor } = await openEditor(page, `Shopping\n\n${table}`);
  await put(editor, `Shopping\n\n${table}`, '25');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Grout');
  await page.keyboard.press('Tab');
  await shoot(page, 'table');
});
