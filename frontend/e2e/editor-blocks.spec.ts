import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, placePageCursor, selectPageText } from './page-editor.js';

// Moving a block: Alt with an arrow key, the grip beside the block under the mouse, and the Formatting bar.
const body = '## Kitchen\n\nBuy tiles\n\n- grout\n- paint\n  - white\n  - blue\n- brushes\n\nCall Ada\n';

const put = (editor: Locator, text: string, words: string) => placePageCursor(editor, at(text, words) + words.length);
const line = (page: Page, words: string) => page.locator('.cm-line').filter({ hasText: words });

// grab hovers a line, takes hold of its grip and returns the pointer's place.
async function grab(page: Page, words: string) {
  await line(page, words).hover();
  const box = (await page.locator('.block-grip').boundingBox())!;
  await page.mouse.move(box.x + 8, box.y + 12);
  await page.mouse.down();
}
async function dragTo(page: Page, words: string, edge: 'top' | 'bottom') {
  const box = (await line(page, words).boundingBox())!;
  await page.mouse.move(box.x, edge === 'top' ? box.y + 2 : box.y + box.height - 2, { steps: 5 });
}

// expectMarked checks that the mark of the dragged block covers exactly the lines from first to last.
async function expectMarked(page: Page, first: string, last: string) {
  await expect(page.locator('.block-veil')).toBeVisible();
  const mark = (await page.locator('.block-veil').boundingBox())!;
  const top = (await line(page, first).boundingBox())!;
  const bottom = (await line(page, last).boundingBox())!;
  expect(Math.abs(mark.y - top.y)).toBeLessThanOrEqual(1);
  expect(Math.abs(mark.y + mark.height - bottom.y - bottom.height)).toBeLessThanOrEqual(1);
}

test('dragging a list item marks the items under it too', async ({ page }) => {
  await openEditor(page, body);
  await grab(page, 'paint');
  await dragTo(page, 'grout', 'top');
  await expectMarked(page, 'paint', 'blue');
  await page.mouse.up();
});

test('Alt with an arrow moves a paragraph past a heading and a whole list, with the cursor in it', async ({ page }) => {
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'tiles');
  await page.keyboard.press('Alt+ArrowUp');
  await expectPageValue(editor, body.replace('## Kitchen\n\nBuy tiles', 'Buy tiles\n\n## Kitchen'));
  await page.keyboard.type('!');
  await page.keyboard.press('Alt+ArrowDown');
  await page.keyboard.press('Alt+ArrowDown');
  await expectPageValue(editor, '## Kitchen\n\n- grout\n- paint\n  - white\n  - blue\n- brushes\n\nBuy tiles!\n\nCall Ada\n');
  // One undo takes back one move.
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, body.replace('tiles', 'tiles!'));
});

test('a list item moves with its nested items, and a nested item moves among its own', async ({ page }) => {
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'paint');
  await page.keyboard.press('Alt+ArrowUp');
  const up = body.replace('- grout\n- paint\n  - white\n  - blue\n', '- paint\n  - white\n  - blue\n- grout\n');
  await expectPageValue(editor, up);
  await put(editor, up, 'blue');
  await page.keyboard.press('Alt+ArrowUp');
  await expectPageValue(editor, up.replace('  - white\n  - blue', '  - blue\n  - white'));
  // The first nested item has nowhere to go, and nothing else happens.
  await page.keyboard.press('Alt+ArrowUp');
  await expectPageValue(editor, up.replace('  - white\n  - blue', '  - blue\n  - white'));
});

test('a numbered list stays in order, blocks that would run together get a blank line, and a selection moves whole', async ({ page }) => {
  const text = '1. one\n2. two\n3. three\n\n## End\nlast words\n\n| a | b |\n| - | - |\n| 1 | 2 |';
  const { editor } = await openEditor(page, text);
  await put(editor, text, 'three');
  await page.keyboard.press('Alt+ArrowUp');
  await page.keyboard.press('Alt+ArrowUp');
  const ordered = text.replace('1. one\n2. two\n3. three', '1. three\n2. one\n3. two');
  await expectPageValue(editor, ordered);
  await put(editor, ordered, 'last');
  await page.keyboard.press('Alt+ArrowUp');
  await expectPageValue(editor, ordered.replace('## End\nlast words', 'last words\n## End'));
  await page.keyboard.press('Alt+ArrowDown');
  await selectPageText(editor, [at(ordered, 'last'), at(ordered, '| 1')]);
  await page.keyboard.press('Alt+ArrowUp');
  await expectPageValue(editor, ordered.replace('## End\nlast words\n\n| a | b |\n| - | - |\n| 1 | 2 |', 'last words\n\n| a | b |\n| - | - |\n| 1 | 2 |\n## End'));
});

test('the grip drags a block to the line that shows, and Escape cancels', async ({ page }) => {
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'Ada');
  await grab(page, 'Call Ada');
  // The block is marked as soon as it is held, and stays marked where it is until it is let go.
  await expectMarked(page, 'Call Ada', 'Call Ada');
  await dragTo(page, 'Kitchen', 'top');
  await expect(page.locator('.block-drop')).toBeVisible();
  await expect(page.locator('.block-drop')).toHaveAttribute('data-words', 'Call Ada');
  await expectMarked(page, 'Call Ada', 'Call Ada');
  await page.keyboard.press('Escape');
  await expect(page.locator('.block-drop')).toBeHidden();
  await expect(page.locator('.block-veil')).toBeHidden();
  await page.mouse.up();
  await expectPageValue(editor, body);
  await grab(page, 'Call Ada');
  await dragTo(page, 'Kitchen', 'top');
  await page.mouse.up();
  await expectPageValue(editor, 'Call Ada\n\n## Kitchen\n\nBuy tiles\n\n- grout\n- paint\n  - white\n  - blue\n- brushes\n');
  // The cursor stayed in its words.
  await expect(editor).toBeFocused();
  await page.keyboard.type('!');
  await expectPageValue(editor, /^Call Ada!\n/);
  // An item goes between items, where a paragraph cannot.
  await grab(page, 'brushes');
  await dragTo(page, 'grout', 'top');
  await page.mouse.up();
  await expect(page.locator('.block-veil')).toBeHidden();
  await expectPageValue(editor, /- brushes\n- grout\n- paint\n {2}- white\n {2}- blue\n$/);
});

for (const [who, words, key] of [['the block that moves', 'Buy tiles', 'ArrowDown'], ['the block it passes', 'Call Ada', 'ArrowDown'], ['the block it passes on the way up', 'Call Ada', 'ArrowUp']] as const) {
  test(`a suggestion and another cursor in ${who} stay with their words`, async ({ page }) => {
    const text = key === 'ArrowDown' ? 'Buy tiles\n\nCall Ada\n\nEnd\n' : 'Call Ada\n\nBuy tiles\n\nEnd\n';
    const mock = new LiveMock(title + text);
    mock.suggest(at(mock.text, words), at(mock.text, words) + words.length, 'Rest');
    mock.join('ben', { id: 'user-ben', name: 'Ben', kind: 'person' }, { anchor: at(mock.text, words) + 4, head: at(mock.text, words) + 4 });
    const { editor } = await openEditor(page, text, mock);
    await expect(page.locator('.cm-content')).toContainText('Ben');
    await put(editor, text, 'Buy');
    await page.keyboard.press(`Alt+${key}`);
    const moved = key === 'ArrowDown' ? 'Call Ada\n\nBuy tiles\n\nEnd\n' : 'Buy tiles\n\nCall Ada\n\nEnd\n';
    await expectPageValue(editor, moved);
    await expect.poll(() => mock.text).toBe(title + moved);
    expect(mock.suggestions[0]).toMatchObject({ status: 'open', from: at(mock.text, words), to: at(mock.text, words) + words.length });
    // Ben's cursor is still four letters into the same words.
    const cursor = page.locator('.cm-line').filter({ hasText: words.slice(0, 4) }).locator('.live-caret');
    await expect(cursor).toHaveCount(1);
  });
}

test('with a suggestion on both sides nothing moves, and the page offers the one in the way', async ({ page }) => {
  const text = 'Buy tiles\n\nCall Ada\n';
  const mock = new LiveMock(title + text);
  mock.suggest(at(mock.text, 'tiles'), at(mock.text, 'tiles') + 5, 'slates');
  mock.suggest(at(mock.text, 'Ada'), at(mock.text, 'Ada') + 3, 'Ben');
  const { editor } = await openEditor(page, text, mock);
  await put(editor, text, 'Buy');
  await page.keyboard.press('Alt+ArrowDown');
  await expect(page.getByText('Keep or drop the suggestion before you move this.').first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Keep', exact: true })).toBeVisible();
  await expectPageValue(editor, text);
  expect(mock.posts).toHaveLength(0);
});

test('another person typing in both blocks before the move arrives loses nothing', async ({ page }) => {
  const text = 'Buy tiles\n\nCall Ada\n\nEnd\n';
  const mock = new LiveMock(title + text);
  const { editor } = await openEditor(page, text, mock);
  await put(editor, text, 'Buy');
  mock.hold('client-1');
  await page.keyboard.press('Alt+ArrowDown');
  // Ben types at the end of both blocks and after them.
  mock.remote(insertStep(mock.text.length, at(mock.text, 'Ada') + 3, ' today'));
  mock.remote(insertStep(mock.text.length, at(mock.text, 'End') + 3, '!'));
  mock.remote(insertStep(mock.text.length, at(mock.text, 'Buy'), 'Ben: '));
  mock.release('client-1');
  await expect.poll(() => mock.text).toMatch(/Call Ada today[^]*Buy tiles[^]*End!/);
  expect(mock.text).toContain('Ben: ');
  await expectPageValue(editor, mock.text.slice(title.length));
});

test('another person typing during a drag moves the grip and the drop place along', async ({ page }) => {
  const text = 'Buy tiles\n\nCall Ada\n\nEnd\n';
  const mock = new LiveMock(title + text);
  const { editor } = await openEditor(page, text, mock);
  await grab(page, 'End');
  await dragTo(page, 'Call Ada', 'top');
  await expect(page.locator('.block-drop')).toBeVisible();
  mock.remote(insertStep(mock.text.length, at(mock.text, 'Buy'), 'First\n\n'));
  mock.remote(insertStep(mock.text.length, at(mock.text, 'End') + 3, ' of page'));
  await expectPageValue(editor, 'First\n\nBuy tiles\n\nCall Ada\n\nEnd of page\n');
  await dragTo(page, 'Call Ada', 'top');
  await page.mouse.up();
  await expectPageValue(editor, 'First\n\nBuy tiles\n\nEnd of page\n\nCall Ada\n');
  await expect.poll(() => mock.text).toBe(title + 'First\n\nBuy tiles\n\nEnd of page\n\nCall Ada\n');
});

test('on a phone the Formatting bar moves a block, with 44 px buttons and no grip', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { editor } = await openEditor(page, body);
  await put(editor, body, 'tiles');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Formatting', exact: true }).click();
  const up = page.getByRole('button', { name: 'Move up', exact: true });
  // Every tool is on screen at once, so nothing has to be found by scrolling the bar.
  const tools = page.getByRole('group', { name: 'Formatting', exact: true });
  await expect(tools.getByRole('button')).toHaveCount(9);
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 844 });
    for (const tool of await tools.getByRole('button').all()) {
      await expect(tool).toBeInViewport({ ratio: 1 });
      const box = (await tool.boundingBox())!;
      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
    }
    expect(await tools.evaluate((node) => node.scrollWidth - node.clientWidth)).toBe(0);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  // The bar stays under the finger while a tool is pressed, though the cursor is not in the page yet.
  const place = await up.boundingBox();
  await up.hover();
  await page.mouse.down();
  await page.waitForTimeout(200);
  expect((await up.boundingBox())!.y).toBeCloseTo(place!.y, -1);
  await page.mouse.up();
  await expectPageValue(editor, body.replace('## Kitchen\n\nBuy tiles', 'Buy tiles\n\n## Kitchen'));
  await page.getByRole('button', { name: 'Move down', exact: true }).click();
  await expectPageValue(editor, body);
  await line(page, 'Buy tiles').hover();
  await expect(page.locator('.block-grip')).toBeHidden();
  await shoot(page, 'move-buttons');
});

test('dragging a block, light and dark', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openEditor(page, body);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    await grab(page, 'Call Ada');
    await dragTo(page, 'Buy tiles', 'top');
    await expect(page.locator('.block-drop')).toBeVisible();
    await page.screenshot({ path: `../.local/editor-ui/drag-block-1440-${colorScheme}.png`, animations: 'disabled' });
    await page.keyboard.press('Escape');
    await page.mouse.up();
  }
});
