import { expect, test } from './fixture.js';
import type { Locator } from '@playwright/test';
import { at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, placePageCursor, selectPageText } from './page-editor.js';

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

const short = '| a | b |\n| --- | --- |\n| 1 | 2 |';
for (const [name, body, added] of [
  ['no closing pipe', '| a | b\n| --- | --- \n| 1 | 2', '| a | b |  |\n| --- | --- | --- |\n| 1 | 2 |  |'],
  ['no outer pipes', 'a | b\n--- | ---\n1 | 2', 'a | b |  |\n--- | --- | --- |\n1 | 2 |  |'],
  ['one column', '| b |\n| --- |\n| 2 |', '| b |  |\n| --- | --- |\n| 2 |  |'],
  ['two columns', short, '| a | b |  |\n| --- | --- | --- |\n| 1 | 2 |  |'],
]) {
  test('column controls: ' + name, async ({ page }) => {
    const { editor } = await openEditor(page, body);
    const click = (name: string) => editor.getByRole('button', { name, exact: true }).click();
    await put(editor, body, '2');
    await click('Add column');
    await expectPageValue(editor, added);
    await click('Delete column');
    const closed = name === 'no outer pipes' ? 'a | b |\n--- | --- |\n1 | 2 |' : short;
    await expectPageValue(editor, name === 'one column' ? body : closed);
    if (name !== 'two columns') return;
    await put(editor, short, '1');
    await click('Add column');
    await expectPageValue(editor, '| a |  | b |\n| --- | --- | --- |\n| 1 |  | 2 |');
    await click('Delete column');
    await expectPageValue(editor, short);
    for (const [cell, kept] of [['1', '| b |\n| --- |\n| 2 |'], ['2', '| a |\n| --- |\n| 1 |']]) {
      await put(editor, short, cell);
      await click('Delete column');
      await expectPageValue(editor, kept);
      await expect(editor.getByRole('button', { name: 'Delete column' })).toBeDisabled();
      await page.keyboard.press('ControlOrMeta+z');
      await expectPageValue(editor, short);
    }
  });
}

for (const key of ['Backspace', 'Delete', 'x', 'ControlOrMeta+x', 'Paste']) {
  test('cross-cell selection: ' + key, async ({ page }) => {
    const { editor } = await openEditor(page, short);
    await selectPageText(editor, '1 | 2');
    if (key === 'Paste') await editor.evaluate(node => {
      const clipboardData = new DataTransfer();
      clipboardData.setData('text/plain', 'a|b\nc');
      node.dispatchEvent(new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }));
    });
    else await page.keyboard.press(key);
    const inserted = key === 'Paste' ? 'a\\|b c' : key === 'x' ? 'x' : '';
    await expectPageValue(editor, short.replace('1 | 2', inserted + ' | '));
    await page.keyboard.press('ControlOrMeta+z');
    await expectPageValue(editor, short);
  });
}

test('partial rows keep their boundaries, whole rows can be cut', async ({ page }) => {
  const body = table + 'End';
  const { editor } = await openEditor(page, body);
  await selectPageText(editor, '25 |\nEn');
  await page.keyboard.press('Delete');
  await expectPageValue(editor, body.replace('25 |\nEn', ' |\n'));
  await page.keyboard.press('ControlOrMeta+z');
  await selectPageText(editor, '| Paint | 25 |\n');
  await page.keyboard.press('ControlOrMeta+x');
  await expectPageValue(editor, body.replace('| Paint | 25 |\n', ''));
});

test('clearing bare edge cells keeps both columns', async ({ page }) => {
  const body = 'a | b\n--- | ---\n1 | 2';
  const { editor } = await openEditor(page, body);
  await selectPageText(editor, '1 | 2');
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, body.replace('1 | 2', '|  |  |'));
  await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
  await page.keyboard.type('X');
  await expectPageValue(editor, body.replace('1 | 2', '| X |  |'));
});

test('typing on hidden outer edges and across the divider preserves every row', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await placePageCursor(editor, 0);
  await page.keyboard.type('|');
  await expectPageValue(editor, short.replace('a', '\\|a'));
  await placePageCursor(editor);
  await page.keyboard.type('!');
  const body = short.replace('a', '\\|a').replace('2', '2!');
  await expectPageValue(editor, body);
  await selectPageText(editor, 'b |\n| --- | --- |\n| 1');
  await page.keyboard.type('N');
  await expectPageValue(editor, body.replace('b', 'N').replace('1', ''));
});

test('cell edges, extended selections and undo', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, '2');
  await page.keyboard.press('Home');
  await page.keyboard.type('X');
  await page.keyboard.press('End');
  await page.keyboard.type('Y');
  await expectPageValue(editor, short.replace('2', 'X2Y'));
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, short.replace('2', 'X2'));
  await page.keyboard.press('Control+ArrowRight');
  await page.keyboard.type('|');
  await expectPageValue(editor, short.replace('2', 'X2\\|'));
  await put(editor, short, '1');
  for (let i = 0; i < 3; i++) await page.keyboard.press('Shift+ArrowRight');
  await page.keyboard.type('!');
  await expectPageValue(editor, short.replace('1 | 2', '1! | X2\\|'));
});

test('a moved table keeps its controls after a live insertion', async ({ page }) => {
  const body = 'Notes\n\n' + short;
  const mock = new LiveMock(title + body);
  const { editor } = await openEditor(page, body, mock);
  await put(editor, body, '2');
  const add = editor.getByRole('button', { name: 'Add row' });
  await expect(add).toBeVisible();
  mock.remote(insertStep(mock.text.length, at(mock.text, 'Notes'), 'More\n'));
  await expectPageValue(editor, 'More\n' + body);
  await add.click();
  await expectPageValue(editor, 'More\n' + body + '\n|  |  |');
});

test('a distant table appears without a click', async ({ page }) => {
  const body = '**Some** notes for the house.\n\n'.repeat(3500) + short;
  const { editor } = await openEditor(page, body);
  await editor.evaluate(node => node.scrollIntoView({ block: 'end' }));
  await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
  await expectPageValue(editor, body);
});

test('Down opens a line after the final table', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, '1');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.type('Next');
  await expectPageValue(editor, short + '\nNext');
});

for (const mark of [' /', '[[']) {
  test('Escape closes the cell menu first: ' + mark, async ({ page }) => {
    const { editor } = await openEditor(page, short);
    await put(editor, short, '1');
    await page.keyboard.type(mark);
    const menu = page.getByRole('listbox');
    await expect(menu).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(menu).toBeHidden();
    await expect(editor).toBeFocused();
    await expectPageValue(editor, short.replace('1', '1' + mark));
  });
}

test('literal backslashes before a typed pipe stay visible', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, '1');
  await page.keyboard.type('\\|\\\\|');
  await expectPageValue(editor, short.replace('1', '1\\\\|\\\\\\|'));
  await expect(editor.locator('.cm-table-active')).toHaveText('1\\|\\\\|');
  await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
});

test('read-only tables show cells without controls', async ({ page }) => {
  const mock = new LiveMock(title + short);
  mock.canEdit = false;
  const { editor } = await openEditor(page, short, mock);
  await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
  await expect(editor.locator('.cm-table-tools')).toHaveCount(0);
  await expectPageValue(editor, short);
});

test('cell focus and destructive hover use theme colours without moving the grid', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  const cell = editor.locator('.cm-table-cell').last();
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    const before = await cell.boundingBox();
    await put(editor, short, '2');
    await expect(cell).toHaveCSS('outline-color', colorScheme === 'light' ? 'rgb(75, 82, 196)' : 'rgb(154, 160, 255)');
    await expect(cell).toHaveCSS('outline-offset', '-2px');
    const trash = editor.getByRole('button', { name: 'Delete table' });
    await trash.hover();
    await expect(trash).toHaveCSS('margin-left', '8px');
    await expect(trash).toHaveCSS('color', colorScheme === 'light' ? 'rgb(179, 56, 64)' : 'rgb(250, 132, 132)');
    expect(await cell.boundingBox()).toEqual(before);
    await page.keyboard.press('Escape');
  }
  await expectPageValue(editor, short);
});
