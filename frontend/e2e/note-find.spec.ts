import { expect, test } from './fixture.js';
import { insertStep, openEditor } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, pageValue, placePageCursor, selectPageText } from './page-editor.js';
import type { Page } from '@playwright/test';

const lines = (count: number) => Array.from({ length: count }, (_, n) => `Line ${n + 1} of the garden diary.`).join('\n\n');
const field = (page: Page) => page.getByRole('searchbox', { name: 'Find in this page' }).or(page.getByLabel('Find in this page'));
const bar = (page: Page) => page.locator('.find-bar');
const current = async (page: Page) => (await page.locator('.cm-find.is-current').allTextContents()).join('');

test('Ctrl+F finds words far down a long note, steps through them and wraps round', async ({ page }) => {
  const { editor } = await openEditor(page, `Order the oak door.\n\n${lines(300)}\n\nPaint the Oak shelf.\n`);
  await placePageCursor(editor, 0);
  await expect(editor.getByText('Paint the Oak shelf.')).toHaveCount(0);
  await page.keyboard.press('Control+f');
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('oak');
  await expect(bar(page)).toContainText('1 of 2');
  await expect(editor.locator('.cm-find.is-current')).toHaveText('oak');
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('2 of 2');
  await expect(editor.locator('.cm-find.is-current')).toHaveText('Oak');
  await expect(editor.locator('.cm-find.is-current')).toBeInViewport();
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('1 of 2');
  await page.keyboard.press('Shift+Enter');
  await expect(bar(page)).toContainText('2 of 2');
});

test('Escape goes back to the text, behind the words that were found', async ({ page }) => {
  const { editor } = await openEditor(page, `Buy paint.\n\nPaint is blue.\n`);
  await placePageCursor(editor, 0);
  await page.keyboard.press('Control+f');
  await page.keyboard.type('blue');
  await expect(bar(page)).toContainText('1 of 1');
  await page.keyboard.press('Escape');
  await expect(bar(page)).toHaveCount(0);
  await expect(editor.locator('.cm-find')).toHaveCount(0);
  await expect(editor).toBeFocused();
  await page.keyboard.type(' and grey');
  await expectPageValue(editor, /Paint is blue and grey\./);
});

test('words are found as they read, without marks, addresses and pictures', async ({ page }) => {
  const { editor } = await openEditor(page, 'The **big** plan is [here](https://example.com/plan).\n\n![plan](plan.png)\n\nA+B (new) costs 5.\n');
  await placePageCursor(editor);
  await page.keyboard.press('Control+f');
  await page.keyboard.type('big plan');
  await expect(bar(page)).toContainText('1 of 1');
  expect(await current(page)).toBe('big plan');
  await field(page).fill('plan');
  await expect(bar(page)).toContainText('1 of 1');
  await field(page).fill('a+b (');
  await expect(bar(page)).toContainText('1 of 1');
  await field(page).fill('5.');
  await expect.poll(() => current(page)).toBe('5.');
  await field(page).fill('window');
  await expect(bar(page)).toContainText('None');
  await expect(page.getByRole('button', { name: 'Next match' })).toBeDisabled();
});

test('what the page draws as a box, a line or a bullet is no match, and keeps words apart', async ({ page }) => {
  const { editor } = await openEditor(page, '- [x] Order 𝒪ak\n- red![dot](dot.png)wood\n\n---\n\n|Item|Cost|\n|---|---|\n|Oak|40|\n\n1. First\n\n## Straße\n');
  await placePageCursor(editor);
  await page.keyboard.press('Control+f');
  for (const words of ['x', '-', '|', 'redwood', 'itemcost', 'oak40']) {
    await field(page).fill(words);
    await expect(bar(page), words).toContainText('None');
  }
  for (const words of ['order 𝒪', 'wood', 'Cost', '40', 'First', 'STRAßE']) {
    await field(page).fill(words);
    await expect(bar(page), words).toContainText('1 of 1');
    await expect.poll(async () => (await current(page)).toLowerCase()).toBe(words.toLowerCase());
  }
});

test('longer words are looked for from the match that is shown, and Ctrl+F in the text keeps them', async ({ page }) => {
  const { editor } = await openEditor(page, 'Oak door.\n\nOak shelf.\n\nOak shelves.\n');
  await placePageCursor(editor, 0);
  await page.keyboard.press('Control+f');
  await page.keyboard.type('oak');
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('2 of 3');
  await page.keyboard.press('End');
  await page.keyboard.type(' shel');
  await expect(bar(page)).toContainText('1 of 2');
  await placePageCursor(editor, 0);
  await page.keyboard.press('Control+f');
  await expect(field(page)).toBeFocused();
  await expect(field(page)).toHaveValue('oak shel');
});

test('the selected words are looked for, and a second Ctrl+F is left to the browser', async ({ page }) => {
  const { editor } = await openEditor(page, 'Red tiles.\n\nBlue tiles.\n');
  await selectPageText(editor, 'tiles');
  await page.keyboard.press('Control+f');
  await expect(field(page)).toHaveValue('tiles');
  await expect(bar(page)).toContainText('1 of 2');
  const taken = await field(page).evaluate((input) => !input.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true, bubbles: true, cancelable: true })));
  expect(taken).toBe(false);
});

test('opening and closing the bar leaves the text where it was', async ({ page }) => {
  const { editor } = await openEditor(page, `${lines(80)}\n`);
  await expect(editor).toContainText('Line 1 of');
  await page.mouse.wheel(0, 900);
  const line = editor.getByText('Line 30 of the garden diary.');
  await expect(line).toBeInViewport();
  const top = async () => Math.round((await line.boundingBox())!.y);
  const before = await top(); console.log('B', await page.evaluate(() => [scrollY, innerHeight, document.body.scrollHeight]));
  await page.keyboard.press('Control+f');
  await expect(field(page)).toBeFocused();
  expect(await top()).toBe(before);
  await page.getByRole('button', { name: 'Close find' }).click();
  await expect(bar(page)).toHaveCount(0);
  expect(await top()).toBe(before);
});

test('a live note keeps its place while somebody else writes, and finding changes nothing', async ({ page }) => {
  const mock = new LiveMock('# Renovation plan\n\nOrder tiles.\n\nLay tiles.\n');
  const { editor } = await openEditor(page, 'Order tiles.\n\nLay tiles.\n', mock);
  await expect(editor).toContainText('Lay tiles.');
  await placePageCursor(editor, 0);
  const before = await pageValue(editor);
  await page.keyboard.press('Control+f');
  await page.keyboard.type('tiles');
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('2 of 2');
  expect(await pageValue(editor)).toBe(before);
  mock.remote(insertStep(mock.text.length, mock.text.indexOf('Order'), 'Count tiles. '));
  await expect(bar(page)).toContainText('3 of 3');
});

test('an editor that is made again keeps the match and the place', async ({ page }) => {
  const mock = new LiveMock(`# Renovation plan\n\nOak door.\n\n${lines(60)}\n\nOak shelf.\n\n${lines(60)}\n\nOak table.\n`);
  const { editor } = await openEditor(page, '', mock);
  await expect(editor).toContainText('Oak door.');
  await placePageCursor(editor, 0);
  await page.keyboard.press('Control+f');
  await page.keyboard.type('oak');
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('2 of 3');
  await expect(page.locator('.cm-find.is-current')).toBeInViewport();
  await editor.evaluate((node) => { (node as HTMLElement).dataset.old = 'true'; });
  // The page's height settles once the lines on the screen are measured.
  await page.waitForTimeout(400);
  const before = await page.evaluate(() => window.scrollY);
  expect(before).toBeGreaterThan(300);
  mock.remote(insertStep(mock.text.length, mock.text.indexOf(' plan'), ' work'));
  await expect(page.locator('[data-old]')).toHaveCount(0);
  await expect(bar(page)).toContainText('2 of 3');
  await page.waitForTimeout(400);
  expect(await page.evaluate(() => window.scrollY)).toBe(before);
  await expect(field(page)).toBeFocused();
});

for (const width of [320, 390, 1280]) {
  test(`Find opens from the menu and fits at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    const { editor } = await openEditor(page, `Buy an oak door.\n\n${lines(80)}\n\nOil the oak door.\n`);
    await expect(editor).toContainText('Buy an oak door.');
    await page.getByRole('button', { name: 'Page options' }).click();
    await page.getByRole('button', { name: 'Find', exact: true }).click();
    await expect(field(page)).toBeFocused();
    await field(page).fill('oak');
    await page.getByRole('button', { name: 'Next match' }).click();
    await expect(bar(page)).toContainText('2 of 2');
    const box = await bar(page).boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(width);
    const clear = () => expect.poll(async () => {
      const match = await editor.locator('.cm-find.is-current').boundingBox();
      return !!match && match.y >= box!.y + box!.height && match.y + match.height <= 800;
    }).toBe(true);
    await clear();
    await page.getByRole('button', { name: 'Previous match' }).click();
    await expect(bar(page)).toContainText('1 of 2');
    await clear();
    await page.getByRole('button', { name: 'Close find' }).click();
    await expect(bar(page)).toHaveCount(0);
  });
}
