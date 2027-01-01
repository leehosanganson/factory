import { expect, test } from './fixture.js';
import type { Annotation, ChangeDesc, StateEffect } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { devices, type Locator, type Page } from '@playwright/test';
import { at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, placePageCursor, selectPageText } from './page-editor.js';
import { colour } from './colours.js';

type Content = HTMLElement & { cmTile: { root: { view: EditorView } } };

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

test('both top corners of a table are round', async ({ page }) => {
  const { editor } = await openEditor(page, `Shopping\n\n${table}`);
  const cells = editor.locator('.cm-table-head .cm-table-cell');
  await expect(cells).toHaveCount(2);
  await expect(cells.first()).toHaveCSS('border-top-left-radius', '7px');
  await expect(cells.first()).toHaveCSS('border-top-right-radius', '0px');
  await expect(cells.last()).toHaveCSS('border-top-right-radius', '7px');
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
  const scrolls = () => editor.locator('.cm-table').evaluate(node => node.scrollWidth > node.clientWidth);
  expect(await scrolls()).toBe(false);
  await page.setViewportSize({ width: 320, height: 844 });
  await expect.poll(scrolls).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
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

function paste(editor: Locator, text: string) {
  return editor.evaluate((node, value) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData('text/plain', value);
    node.dispatchEvent(new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }));
  }, text);
}

for (const divider of ['| --- | --- |', '| :---: | ---: |', '---|---']) {
  test('hand written divider ' + divider, async ({ page }) => {
    const { editor } = await openEditor(page, '');
    await placePageCursor(editor);
    const text = '| a | b |\n' + divider;
    await page.keyboard.type(text);
    await expectPageValue(editor, text);
    await page.keyboard.type('\n| 1 | 2 |');
    await expectPageValue(editor, text + '\n| 1 | 2 |');
    await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
  });
}

test('outside lines on both sides of the grid', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await placePageCursor(editor, 0);
  await page.keyboard.press('Enter');
  await expectPageValue(editor, '\n' + short);
  await placePageCursor(editor, 0);
  await page.keyboard.press('Delete');
  await expectPageValue(editor, short);
  await placePageCursor(editor);
  await page.keyboard.press('Enter');
  await expectPageValue(editor, short + '\n');
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, short);
  await placePageCursor(editor, 0);
  await paste(editor, 'Hello\nworld\n');
  await expectPageValue(editor, 'Hello\nworld\n' + short);
  await placePageCursor(editor);
  await paste(editor, '\nAfter');
  await expectPageValue(editor, 'Hello\nworld\n' + short + '\nAfter');
  await placePageCursor(editor, 11);
  await page.keyboard.press('Delete');
  await placePageCursor(editor, 13 + short.length);
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, 'Hello\nworld\n' + short + '\nAfter');
});

test('grid formatting stays inside a single cell', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  for (const name of ['Heading', 'Bulleted list', 'Numbered list', 'Checklist item']) {
    await selectPageText(editor, '1');
    await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name }).click();
    await expectPageValue(editor, short);
    await expect(page.locator('.notebook-status')).toHaveText('A table cell cannot hold a heading or a list.');
  }
  for (const key of ['b', 'i']) {
    await selectPageText(editor, '1 | 2');
    await page.keyboard.press('ControlOrMeta+' + key);
    await expectPageValue(editor, short);
    await expect(page.locator('.notebook-status')).toHaveText('Select text in one table cell to format it.');
  }
  await selectPageText(editor, '1');
  await page.keyboard.press('ControlOrMeta+b');
  await expectPageValue(editor, short.replace('1', '**1**'));
  await selectPageText(editor, '2');
  await page.getByRole('group', { name: 'Formatting', exact: true }).getByRole('button', { name: 'Link' }).click();
  await expectPageValue(editor, short.replace('1', '**1**').replace('2', '[2](https://)'));
  await selectPageText(editor, 'b');
  await page.keyboard.type('`b`');
  await expectPageValue(editor, short.replace('1', '**1**').replace('2', '[2](https://)').replace('b', '`b`'));
});

test('grid insert offers inline choices only', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, '1');
  await page.keyboard.type(' /');
  const menu = page.getByRole('listbox');
  await expect(menu.getByRole('option')).toHaveText(['Date', 'Link to a page', 'Assign to Claude Code', 'Assign to Codex']);
  await expectPageValue(editor, short.replace('1', '1 /'));
  await page.keyboard.press('Enter');
  await expectPageValue(editor, /^\| a \| b \|\n\| --- \| --- \|\n\| 1 @\d{4}-\d\d-\d\d {1,2}\| 2 \|$/);
  await placePageCursor(editor);
  await page.keyboard.press('Enter');
  await page.keyboard.type('/');
  await expect(menu).toContainText('Heading 1');
});

for (const source of ['X\tY\nZ\tW\n', '| X | Y |\n| --- | --- |\n| Z | W |']) {
  test('grid paste expands from target ' + source[0], async ({ page }) => {
    const { editor } = await openEditor(page, short);
    await put(editor, short, '2');
    await paste(editor, source);
    await expectPageValue(editor, '| a | b |  |\n| --- | --- | --- |\n| 1 | X | Y |\n|  | Z | W |');
    await page.keyboard.press('ControlOrMeta+z');
    await expectPageValue(editor, short);
  });
}

test('grid cut and paste back are separate edits', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await selectPageText(editor, '1 | 2');
  await page.keyboard.press('ControlOrMeta+x');
  await expectPageValue(editor, short.replace('1 | 2', ' | '));
  await page.keyboard.press('ControlOrMeta+v');
  await expectPageValue(editor, short);
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, short.replace('1 | 2', ' | '));
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, short);
});

test('grid rewrite preserves selection, annotations and mapped effects', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, '1');
  const result = await editor.evaluate(node => {
    const view = (node as Content).cmTile.root.view;
    const pos = view.state.selection.main.head;
    const annotation = { type: {}, value: 42 } as Annotation<number>;
    const effect = { is: () => false, value: pos + 1, map(this: { value: number }, changes: ChangeDesc): object { return { ...this, value: changes.mapPos(this.value, 1) }; } } as unknown as StateEffect<number>;
    const tr = view.state.update({ changes: { from: pos, insert: '|' }, userEvent: 'input.type',
      selection: { anchor: pos + 1, head: pos + 3 }, annotations: annotation, effects: effect });
    return [tr.newDoc.toString(), tr.newSelection.main.anchor - pos, tr.newSelection.main.head - pos, tr.annotation(annotation.type), (tr.effects[0]?.value as number) - pos];
  });
  expect(result).toEqual([short.replace('1', '1\\|'), 2, 4, 42, 2]);
});

test('a table written by hand goes on row by row, and its divider can be corrected', async ({ page }) => {
  const { editor } = await openEditor(page, '');
  await placePageCursor(editor);
  await page.keyboard.type('| a | b |\n| --- | ---');
  await expect(editor.locator('.cm-table-divider')).toHaveCount(0);
  await expect(editor).toContainText('| --- | ---');
  await page.keyboard.press('Backspace');
  await page.keyboard.type('-:|\n1 | 2\n| 3 | 4 |\n| 5 | 6 |');
  await expectPageValue(editor, '| a | b |\n| --- | ---:|\n1 | 2\n| 3 | 4 |\n| 5 | 6 |');
  await expect(editor.locator('.cm-table-cell')).toHaveCount(8);
  await expect(editor).not.toContainText('---');
});

test('arrows open a line above a table that starts the page', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, 'b');
  await page.keyboard.press('ArrowUp');
  await page.keyboard.type('Before');
  await expectPageValue(editor, 'Before\n' + short);
  await page.keyboard.press('ControlOrMeta+z');
  await page.keyboard.press('ControlOrMeta+z');
  await placePageCursor(editor, 0);
  await page.keyboard.press('Enter');
  await page.keyboard.type('Above');
  await expectPageValue(editor, 'Above\n' + short);
});

test('several pasted lines at the page edges stay outside the table', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await placePageCursor(editor, 0);
  await paste(editor, 'One\ntwo');
  await placePageCursor(editor);
  await paste(editor, 'Three\nfour');
  await expectPageValue(editor, 'One\ntwo\n' + short + '\nThree\nfour');
});

test('empty lines beside a table go, unless words or a table are beyond them', async ({ page }) => {
  const { editor } = await openEditor(page, 'Start\n\n\n' + short + '\n\n\nEnd');
  await placePageCursor(editor, 7);
  await page.keyboard.press('Delete');
  await expectPageValue(editor, 'Start\n\n' + short + '\n\n\nEnd');
  await placePageCursor(editor, 'Start\n\n'.length + short.length + 1);
  await page.keyboard.press('Backspace');
  const body = 'Start\n\n' + short + '\n\nEnd';
  await expectPageValue(editor, body);
  const after = body.length - 'End'.length;
  for (const [key, blank, words] of [['Delete', 6, 5], ['Backspace', after - 1, after]] as const) {
    for (const pos of [blank, words]) for (const press of [key, 'Control+' + key]) {
      await placePageCursor(editor, pos);
      await page.keyboard.press(press);
      await page.keyboard.type('!');
      await expectPageValue(editor, key === 'Delete' ? body.replace('| a', '| !a') : body.replace('2 |', '2! |'));
      await page.keyboard.press('ControlOrMeta+z');
      await expectPageValue(editor, body);
    }
  }
});

test('an empty line between two tables keeps them apart', async ({ page }) => {
  const body = short + '\n\n' + short;
  const { editor } = await openEditor(page, body);
  await placePageCursor(editor, short.length + 1);
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, body);
  await page.keyboard.type('!');
  await expectPageValue(editor, short.replace('2', '2!') + '\n\n' + short);
});

test('an empty line at the page edge beside a table goes', async ({ page }) => {
  const { editor } = await openEditor(page, '\n' + short + '\n');
  await placePageCursor(editor, 0);
  await page.keyboard.press('Delete');
  await expectPageValue(editor, short + '\n');
  await placePageCursor(editor);
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, short);
});

// compose types through an input method: each step replaces the text before it, and the last one is accepted, or taken
// back when it is empty.
async function compose(page: Page, ...steps: string[]) {
  const session = await page.context().newCDPSession(page);
  for (const text of steps) {
    await session.send('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
    // Steps closer together than any keyboard sends them lose text on emulated Android, also outside a table.
    await page.waitForTimeout(60);
  }
  const last = steps.at(-1)!;
  if (last) await session.send('Input.insertText', { text: last });
}

for (const [device, use] of [['desktop', {}], ['Android', { userAgent: devices['Pixel 5'].userAgent }]] as const) {
  test.describe('input method on ' + device, () => {
    test.use(use);
    for (const [name, over, steps, cell] of [
      ['pipe at the end', '', ['h', 'he', 'he|'], 'beehe\\|'],
      ['pipe in the middle', '', ['h', 'h|', 'h|e'], 'beeh\\|e'],
      ['only a pipe', '', ['|'], 'bee\\|'],
      ['a backslash and a pipe', '', ['h\\', 'h\\|'], 'beeh\\\\|'],
      ['changed several times', '', ['h|', 'h|i|', 'ho', 'ho|x|y', 'ho|z'], 'beeho\\|z'],
      ['taken back', '', ['h', 'h|', ''], 'bee'],
      ['over a selection', 'ee', ['h', 'h|', 'h|e'], 'bh\\|e'],
      ['over a selection, taken back', 'ee', ['h|', 'h|e', ''], 'b'],
    ] as const) test(name, async ({ page }) => {
      const body = short.replace('b', 'bee');
      const { editor } = await openEditor(page, body);
      if (over) await selectPageText(editor, over);
      else await put(editor, body, 'bee');
      await compose(page, ...steps);
      await expectPageValue(editor, body.replace('bee', cell));
      await expect(editor.locator('.cm-table-cell')).toHaveCount(4);
      await page.keyboard.type('!');
      await expectPageValue(editor, body.replace('bee', cell + '!'));
      await page.keyboard.press('ControlOrMeta+z');
      await expectPageValue(editor, body);
    });
  });
}

for (const [where, body] of [['cell', short.replace('b', 'bee')], ['paragraph', 'bee']]) {
  test(`undo includes typing just after a composition in a ${where}`, async ({ page }) => {
    const { editor, notebook } = await openEditor(page, body);
    await put(editor, body, 'bee');
    // Type the next character after the page renders the first edit but before its passive effects run.
    await editor.evaluate(node => new Promise<void>(resolve => {
      const view = (node as Content).cmTile.root.view;
      const observer = new MutationObserver(() => {
        if (!document.querySelector('button[aria-label="Save"]')) return;
        observer.disconnect();
        view.dispatch({ ...view.state.replaceSelection('!'), userEvent: 'input.type' });
        resolve();
      });
      observer.observe(document.body, { subtree: true, childList: true });
      view.dispatch({ ...view.state.replaceSelection('ho'), userEvent: 'input.type.compose.start' });
    }));
    const typed = body.replace('bee', 'beeho!');
    await expectPageValue(editor, typed);
    await editor.press('ControlOrMeta+s');
    await expect.poll(() => notebook.saves).toEqual([title + typed]);
    await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeHidden();
    await editor.press('ControlOrMeta+z');
    await expectPageValue(editor, body);
    await editor.press('ControlOrMeta+s');
    await expect.poll(() => notebook.saves).toEqual([title + typed, title + body]);
  });
}

test('undo works as soon as a save finishes', async ({ page }) => {
  const body = 'bee';
  const { editor, notebook } = await openEditor(page, body);
  let saveStarted!: () => void;
  let releaseSave!: () => void;
  const onSaveStart = new Promise<void>((resolve) => { saveStarted = resolve; });
  const onRelease = new Promise<void>((resolve) => { releaseSave = resolve; });
  let held = false;
  await page.route('**/ui/api/v1/folder/notebooks**', async (route) => {
    if (route.request().method() === 'PUT' && !held) {
      held = true;
      saveStarted();
      await onRelease;
    }
    await route.fallback();
  });
  await put(editor, body, 'bee');
  await page.keyboard.type('!');
  await expectPageValue(editor, 'bee!');
  await editor.press('ControlOrMeta+s');
  await onSaveStart;
  await expect.poll(() => editor.evaluate((node) => (node as Content).cmTile.root.view.state.readOnly)).toBe(true);
  // Press Undo as soon as the page removes the Save button, before passive effects run.
  await editor.evaluate((node) => {
    const mac = /Mac/.test(navigator.platform);
    (node as Content & { __undone?: Promise<void> }).__undone = new Promise<void>((resolve) => {
      const observer = new MutationObserver(() => {
        if (document.querySelector('button[aria-label="Save"]')) return;
        observer.disconnect();
        node.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: !mac, metaKey: mac, bubbles: true, cancelable: true }));
        resolve();
      });
      observer.observe(document.body, { subtree: true, childList: true });
    });
  });
  releaseSave();
  await editor.evaluate((node) => (node as Content & { __undone?: Promise<void> }).__undone);
  await expect.poll(() => notebook.saves).toEqual([title + 'bee!']);
  await expectPageValue(editor, body);
});

test('an input method at the hidden edges and over several cells keeps the row', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await placePageCursor(editor, 0);
  await compose(page, 'h', 'he');
  await expectPageValue(editor, short.replace('a', 'hea'));
  await page.keyboard.press('ControlOrMeta+z');
  await placePageCursor(editor);
  await compose(page, 'h', 'h|');
  await expectPageValue(editor, short.replace('2', '2h\\|'));
  await page.keyboard.press('ControlOrMeta+z');
  await selectPageText(editor, 'a | b');
  await compose(page, 'h', 'h|');
  await expectPageValue(editor, short.replace('| a | b |', '| h\\| |  |'));
});

test('the cursor steps over an escaped pipe as one character', async ({ page }) => {
  const body = short.replace('b', 'b\\|c');
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'b');
  await page.keyboard.press('ArrowRight');
  await page.keyboard.type('!');
  await expectPageValue(editor, short.replace('b', 'b\\|!c'));
});

test('deleting on the hidden edges takes the text shown at the cursor', async ({ page }) => {
  const { editor } = await openEditor(page, short.replace('a', 'ab').replace('2', '23'));
  await placePageCursor(editor);
  await page.keyboard.press('Backspace');
  await expectPageValue(editor, short.replace('a', 'ab'));
  await placePageCursor(editor, 0);
  await page.keyboard.press('Delete');
  await expectPageValue(editor, short.replace('a', 'b'));
  // To the end of the line, as Command+Delete does, stops at the end of the cell.
  await put(editor, short.replace('a', 'b'), '| ');
  await editor.evaluate(node => {
    const view = (node as Content).cmTile.root.view;
    view.dispatch({ changes: { from: 2, to: view.state.doc.line(1).to }, userEvent: 'delete.forward' });
  });
  await expectPageValue(editor, short.replace('| a |', '| |'));
});

test('cells cut from two rows go back where they were', async ({ page }) => {
  const { editor } = await openEditor(page, table);
  await selectPageText(editor, '40 |\n| Paint');
  await page.keyboard.press('ControlOrMeta+x');
  await expectPageValue(editor, table.replace('40', '').replace('Paint', ''));
  await page.keyboard.press('ControlOrMeta+v');
  await expectPageValue(editor, table);
});

test('cells dropped in another cell keep both rows', async ({ page }) => {
  const { editor } = await openEditor(page, table);
  await selectPageText(editor, 'Tiles');
  await editor.evaluate(node => {
    const view = (node as Content).cmTile.root.view;
    const { from, to } = view.state.selection.main;
    const at = view.state.doc.toString().indexOf('Paint');
    view.dispatch({ changes: [{ from, to }, { from: at, insert: 'x|y\nz' }], userEvent: 'move.drop' });
  });
  await expectPageValue(editor, table.replace('Tiles', '').replace('Paint', 'x\\|y zPaint'));
});

test('a paste past the widest table fills what fits and says so', async ({ page }) => {
  const { editor } = await openEditor(page, '| a\\|b |\n| --- |');
  await placePageCursor(editor, 3);
  await paste(editor, Array.from({ length: 21 }, (_, n) => n ? `c${n}` : 'x|"y"').join('\t') + '\n"two\nlines"\t"say ""hi"""');
  await expectPageValue(editor, '| x\\|"y" |' + Array.from({ length: 19 }, (_, n) => ` c${n + 1} |`).join('') + '\n| --- |' + ' --- |'.repeat(19)
    + '\n| two lines | say "hi" |' + '  |'.repeat(18));
  await expect(page.locator('[data-announcer]').getByText('A table has at most 20 columns. The rest was left out.')).toBeAttached();
});

test('grid phone line break goes down and adds a row', async ({ page }) => {
  const { editor } = await openEditor(page, short);
  await put(editor, short, 'b');
  const enter = () => editor.evaluate(node => {
    const view = (node as Content).cmTile.root.view;
    view.dispatch({ ...view.state.replaceSelection('\n'), userEvent: 'input.type' });
  });
  await enter();
  await page.keyboard.type('0');
  await expectPageValue(editor, short.replace('2', '20'));
  await enter();
  await expectPageValue(editor, short.replace('2', '20') + '\n|  |  |');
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
    await expectPageValue(editor, short.replace('1', mark === ' /' ? '1 ' : '1[['));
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

test('wrapped words in a cell start under its first word', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openEditor(page, '| Shop | Price |\n| --- | --- |\n| Old Town Paints and more | 25 |\n');
  const lefts = await page.locator('.cm-table-cell', { hasText: 'Old Town' }).evaluate((cell) => {
    const text = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT).nextNode()!;
    return [...text.textContent!.matchAll(/\S+/g)].map((word) => {
      const range = document.createRange();
      range.setStart(text, word.index);
      range.setEnd(text, word.index + 1);
      const { left, top } = range.getBoundingClientRect();
      return { left, top };
    }).filter(({ top }, index, words) => index === 0 || top > words[index - 1].top + 5).map(({ left }) => left);
  });
  expect(lefts.length).toBeGreaterThan(1);
  for (const left of lefts) expect(Math.abs(left - lefts[0])).toBeLessThan(1);
});

test('a table wider than the page fades at the right until its end', async ({ page }) => {
  await openEditor(page, '| Item | Shop | Price | Status |\n| --- | --- | --- | --- |\n| Tiles | Corner | 40 | ordered |\n');
  const frame = page.locator('.cm-table');
  const fade = () => frame.evaluate((node) => parseFloat(getComputedStyle(node).getPropertyValue('--table-fade')));
  await expect.poll(fade).toBe(0);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(fade).toBe(40);
  await frame.evaluate((node) => { node.scrollLeft = node.scrollWidth; });
  await expect.poll(fade).toBe(0);
});

test('Up and Down go through wrapped lines before they enter or leave a cell', async ({ page }) => {
  const words = 'one two three four five six seven eight nine ten eleven twelve thirteen';
  const body = `${words}\n| Shop | Price |\n| --- | --- |\n| Old Town Paints and more | 25 |\n| Next | 9 |\n${words.replace('one', 'uno')}`;
  const { editor } = await openEditor(page, body);
  await page.setViewportSize({ width: 390, height: 844 });
  const press = async (from: number, keys: string, start: number, end: number) => {
    await placePageCursor(editor, from);
    for (const key of keys.split(' ')) await page.keyboard.press(key);
    await page.keyboard.type('X');
    const value = await editor.evaluate((node: Content) => node.cmTile.root.view.state.doc.toString());
    const typed = value.indexOf('X');
    expect(typed).toBeGreaterThan(start);
    expect(typed).toBeLessThan(end);
    await page.keyboard.press('Backspace');
    await expectPageValue(editor, body);
  };
  await press(2, 'ArrowDown', 10, words.length);
  await press(2, 'End ArrowDown', 10, words.length + 1);
  await press(body.length, 'ArrowUp', body.indexOf('uno'), body.length - 5);
  await press(body.indexOf('Old') + 1, 'ArrowDown', body.indexOf('Old') + 3, body.indexOf(' | 25'));
  await press(body.indexOf('more') + 4, 'ArrowUp', body.indexOf('Old'), body.indexOf('more') + 1);
  await press(words.length, 'ArrowDown', body.indexOf('| Shop'), body.indexOf('| ---'));
  await press(body.indexOf('more') + 4, 'ArrowDown', body.indexOf('| Next'), body.indexOf('| 9'));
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
    await expect(cell).toHaveCSS('outline-color', await colour(page, 'accent'));
    await expect(cell).toHaveCSS('outline-offset', '-2px');
    const trash = editor.getByRole('button', { name: 'Delete table' });
    await trash.hover();
    await expect(trash).toHaveCSS('margin-left', '8px');
    await expect(trash).toHaveCSS('color', await colour(page, 'bad'));
    expect(await cell.boundingBox()).toEqual(before);
    await page.keyboard.press('Escape');
  }
  await expectPageValue(editor, short);
});
