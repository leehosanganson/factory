import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { agents, at, insertStep, openEditor, shoot, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, pageValue, placePageCursor, selectedPageText } from './page-editor.js';

// The "/" menu of the page editor: what it inserts, where it stays shut, and that another person's typing while it is
// open and while it inserts loses nothing.
const menu = (page: Page) => page.getByRole('listbox', { name: 'Insert' });
const chosen = (page: Page) => menu(page).getByRole('option', { selected: true });

test('typing / lists what can be inserted, typing filters it, and arrows and Enter pick', async ({ page }) => {
  const { editor } = await openEditor(page, 'Kitchen\n');
  await placePageCursor(editor);
  await page.keyboard.type('/');
  await expect(menu(page).getByRole('option')).toHaveText(['Heading 1', 'Heading 2', 'Heading 3', 'Bulleted list', 'Numbered list', 'Checklist', 'Quote', 'Code', 'Table', 'Divider', 'Date', 'Picture', 'Link to a page', 'Assign to Claude Code', 'Assign to Codex']);
  await expect(chosen(page)).toHaveText('Heading 1');
  await expect(chosen(page).locator('svg')).toBeVisible();
  await expect(chosen(page)).not.toHaveCSS('box-shadow', 'none');
  await expect(editor).toBeFocused();
  // The text names the chosen row, so a screen reader reads it while focus stays in the text.
  await expect(editor).toHaveAttribute('aria-controls', 'page-menu');
  await expect(editor).toHaveAttribute('aria-haspopup', 'listbox');
  await expect(editor).toHaveAttribute('aria-activedescendant', (await chosen(page).getAttribute('id'))!);
  await page.keyboard.press('ArrowUp');
  await expect(chosen(page)).toHaveText('Assign to Codex');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.type('head');
  await expect(menu(page).getByRole('option')).toHaveText(['Heading 1', 'Heading 2', 'Heading 3']);
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(menu(page)).toHaveCount(0);
  await expect(editor).not.toHaveAttribute('aria-activedescendant');
  await expect(editor).not.toHaveAttribute('aria-haspopup');
  await page.keyboard.type('Tiles');
  await expectPageValue(editor, 'Kitchen\n## Tiles');
  // One undo takes the heading back and leaves the typed words.
  await page.keyboard.press('ControlOrMeta+z');
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, /^Kitchen\n\/head$/);
});

for (const [typed, expected] of [
  ['h1\nPlan', 'Kitchen\n# Plan'],
  ['h3\nPlan', 'Kitchen\n### Plan'],
  ['bul\nTiles', 'Kitchen\n- Tiles'],
  ['num\nTiles', 'Kitchen\n1. Tiles'],
  ['todo\nTiles', 'Kitchen\n- [ ] Tiles'],
  ['quote\nTiles', 'Kitchen\n> Tiles'],
  ['code\nx = 1', 'Kitchen\n\n```\nx = 1\n```\n'],
  ['table\nItem', 'Kitchen\n\n| Item |  |\n| --- | --- |\n|  |  |\n'],
  ['div\nAfter', 'Kitchen\n\n---\nAfter'],
] as const) {
  test(`/${typed.split('\n')[0]} and Enter inserts it, however fast it is typed`, async ({ page }) => {
    const { editor } = await openEditor(page, 'Kitchen\n');
    await placePageCursor(editor);
    await page.keyboard.type(`/${typed}`);
    await expectPageValue(editor, expected);
  });
}

test('a choice keeps the words of its line, continues a numbered list and dates today', async ({ page }) => {
  const { editor } = await openEditor(page, '1. Tiles\n- Grout\n\nCall');
  await placePageCursor(editor, '1. Tiles\n- Grout'.length);
  await page.keyboard.type(' /numbered\n');
  await expectPageValue(editor, '1. Tiles\n2. Grout \n\nCall');
  await placePageCursor(editor);
  await page.keyboard.type(' /table\n');
  await expectPageValue(editor, '1. Tiles\n2. Grout \n\nCall\n\n|  |  |\n| --- | --- |\n|  |  |\n');
  await page.keyboard.press('ControlOrMeta+z');
  await expectPageValue(editor, '1. Tiles\n2. Grout \n\nCall /table');
  await placePageCursor(editor);
  await page.keyboard.press('Shift+Home');
  await page.keyboard.type('/date\n');
  await expectPageValue(editor, /\n@\d{4}-\d\d-\d\d $/);
});

test('the mouse and the arrows move one and the same mark', async ({ page }) => {
  const { editor } = await openEditor(page, 'Kitchen\n');
  await placePageCursor(editor);
  await page.keyboard.type('/');
  await menu(page).getByRole('option', { name: 'Quote' }).hover();
  await expect(chosen(page)).toHaveText('Quote');
  await page.keyboard.press('ArrowDown');
  await expect(chosen(page)).toHaveText('Code');
  const plain = await menu(page).getByRole('option', { name: 'Table' }).evaluate((row) => getComputedStyle(row).backgroundColor);
  await expect(menu(page).getByRole('option', { name: 'Quote' })).toHaveCSS('background-color', plain);
  await page.keyboard.press('Enter');
  await expectPageValue(editor, /```/);
});

test('Escape cancels a bare slash without removing the previous words', async ({ page }) => {
  const { editor } = await openEditor(page, 'Plan ');
  await placePageCursor(editor);
  await page.keyboard.type('/');
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expectPageValue(editor, 'Plan ');
  await page.keyboard.type('/he');
  await page.keyboard.press('Escape');
  await expectPageValue(editor, 'Plan /he');
});

test('Escape closes the menu and leaves the typed text, and it stays shut where / is only a character', async ({ page }) => {
  const { editor } = await openEditor(page, 'Plan `a ` here\n\n```\n\n```\n');
  await placePageCursor(editor);
  await page.keyboard.type('/he');
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(menu(page)).toHaveCount(0);
  await page.keyboard.type('a');
  await expect(menu(page)).toHaveCount(0);
  // Not in the middle of a word or an address, not after "/ ", not in code or a code block.
  for (const typed of ['\n1/', '\nhttps://x.org/', '\n/ ', '\n`b /']) {
    await page.keyboard.type(typed);
    await expect(menu(page)).toHaveCount(0);
  }
  for (const place of ['Plan `a '.length, 'Plan `a ` here\n\n```\n'.length]) {
    await placePageCursor(editor, place);
    await page.keyboard.type('/');
    await expect(menu(page)).toHaveCount(0);
  }
  // Moving the cursor away closes it too.
  await placePageCursor(editor);
  await page.keyboard.type('`\n/');
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('ArrowLeft');
  await expect(menu(page)).toHaveCount(0);
  // Tab picks and Shift+Tab leaves the text, which closes it, so the list is never a stop on the way.
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('Backspace');
  await page.keyboard.type('/');
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('Shift+Tab');
  await expect(editor).not.toBeFocused();
  await expect(menu(page)).toHaveCount(0);
  await placePageCursor(editor);
  // Words that match nothing leave Enter as a new line.
  await placePageCursor(editor);
  await page.keyboard.type('zzz\n');
  await expectPageValue(editor, /\n\/zzz\n$/);
});

test('another person typing while the menu is open and while it inserts loses nothing', async ({ page }) => {
  const body = 'Buy tiles\n\nCall the tiler\n';
  const mock = new LiveMock(title + body);
  mock.suggest(at(mock.text, 'tiler'), at(mock.text, 'tiler') + 5, 'plumber');
  mock.join('c-ben-1', { id: 'u-ben', name: 'Ben', kind: 'person' }, { anchor: title.length + 3, head: title.length + 3 });
  const { editor } = await openEditor(page, body, mock);
  await placePageCursor(editor, 'Buy tiles\n'.length);
  await page.keyboard.type('/');
  // Ben types above, on the menu's line and below while the menu is open: it stays open on the same "/".
  mock.remote(insertStep(mock.text.length, title.length, 'Now: '));
  await expectPageValue(editor, /^Now: /);
  await expect(menu(page)).toBeVisible();
  await expect.poll(() => mock.text).toContain('/');
  mock.remote(insertStep(mock.text.length, at(mock.text, '/'), 'Ben '));
  await expectPageValue(editor, /\nBen \/\n/);
  await expect(menu(page)).toBeVisible();
  // The insert goes out while the server holds this tab's changes, and Ben types on both sides of it before it lands.
  mock.hold('client-1');
  await page.keyboard.type('table');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Item');
  mock.remote(insertStep(mock.text.length, title.length, 'Soon. '));
  mock.remote(insertStep(mock.text.length, mock.text.length, 'Ben: today'));
  mock.release('client-1');
  const expected = 'Soon. Now: Buy tiles\nBen\n\n| Item |  |\n| --- | --- |\n|  |  |\n\nCall the tiler\nBen: today';
  await expectPageValue(editor, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  // The waiting suggestion still points at its word.
  expect(mock.suggestions[0]).toMatchObject({ status: 'open', from: at(mock.text, 'tiler'), to: at(mock.text, 'tiler') + 5 });
  await expect(page.locator('.live-caret')).toHaveCount(1);
});

test('Assign to an agent selects the section and names the agent in the instruction field', async ({ page }) => {
  const body = 'Intro\n\n## Kitchen\n\nBuy tiles\n\n### Floor\n\nGrout\n\n## Hall\n\nPaint\n';
  const mock = new LiveMock(title + body);
  mock.agentLabels = { claude: 'Claude Code', codex: 'Codex' };
  mock.run = 'hold';
  const { editor } = await openEditor(page, body, mock);
  await placePageCursor(editor, at(body, 'Buy tiles') + 9);
  await page.keyboard.type(' /codex');
  await expect(menu(page).getByRole('option')).toHaveText(['Assign to Codex']);
  await page.keyboard.press('Enter');
  const field = page.getByRole('textbox', { name: 'Tell an agent what to do with the selected text' });
  await expect(field).toBeFocused();
  await expect(page.locator('.live-instruct-chip')).toHaveText('To @Codex');
  expect(await selectedPageText(editor)).toBe('## Kitchen\n\nBuy tiles\n\n### Floor\n\nGrout');
  expect(await pageValue(editor)).toBe(body);
  await expect.poll(() => mock.text).toBe(title + body);
  await page.keyboard.type('Add prices');
  await page.keyboard.press('Enter');
  await expect.poll(() => mock.delegated.length).toBe(1);
  expect(mock.delegated[0].body).toMatchObject({ agent: 'codex', instruction: 'Add prices', target: { kind: 'selection', quote: '## Kitchen\n\nBuy tiles\n\n### Floor\n\nGrout' } });
  // A later selection made by hand names no agent.
  await placePageCursor(editor, 0);
  await page.keyboard.press('Shift+End');
  await expect(field).toBeVisible();
  await expect(page.locator('.live-instruct-chip')).toHaveCount(0);
});

test('a line that starts with an agent\'s name opens the form, and only that line leaves the page once it is sent', async ({ page }) => {
  const posted: object[] = [];
  await page.route('**/ui/api/v1/threads', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON() as object);
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-1' }, job: { id: 'job-1', status: 'queued', created_at: '2026-12-10T09:00:00Z', updated_at: '2026-12-10T09:00:00Z', specification: { repository: 'house-plan', task: 'Add prices' } } } });
  });
  const body = 'Buy tiles\n\nPaint\n';
  const mock = new LiveMock(title + body);
  const { editor } = await openEditor(page, body, mock);
  await placePageCursor(editor, at(body, 'Paint'));
  await page.keyboard.type('@codex Add prices');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.press('ArrowUp');
  await page.keyboard.press('End');
  await page.keyboard.press('Enter');
  const request = page.getByPlaceholder('Describe the work');
  await expect(request).toBeFocused();
  await expect(request).toHaveValue('Add prices');
  await expect(page.getByRole('form', { name: 'Assign to an agent' }).getByRole('button', { name: 'Assign to: Codex' })).toBeVisible();
  const line = '@codex Add prices\n';
  await expect.poll(() => mock.text).toBe(title + 'Buy tiles\n\n' + line + 'Paint\n');
  expect(posted).toHaveLength(0);
  // Cancel leaves the line, and Enter offers the form again.
  await page.getByRole('form', { name: 'Assign to an agent' }).getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.getByRole('dialog', { name: 'Discard your text?' }).getByRole('button', { name: 'Discard', exact: true }).click();
  await expect(request).toHaveCount(0);
  expect(mock.text).toBe(title + 'Buy tiles\n\n' + line + 'Paint\n');
  await placePageCursor(editor, at(body, 'Paint') + line.length - 1);
  await page.keyboard.press('Enter');
  await expect(request).toBeFocused();
  // Somebody writes above the line while the form is open.
  mock.remote(insertStep(mock.text.length, title.length, 'Soon\n'));
  await request.press('Enter');
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted).toEqual([{ repository: 'house-plan', task: 'Add prices', agent: 'codex' }]);
  await expect.poll(() => mock.text).toBe(title + 'Soon\nBuy tiles\n\nPaint\n');
  await expect.poll(() => pageValue(editor)).toBe('Soon\nBuy tiles\n\nPaint\n');
});

for (const [how, find, more, cut] of [['changed', '@codex Add', ' two', 0], ['made longer', '@codex Add prices', ' now', 0], ['shortened and wrote again', '@codex Add', ' prices', 7]] as const) {
  test(`a line somebody ${how} while the form is open stays, and so does another line with the same words`, async ({ page }) => {
    await page.route('**/ui/api/v1/threads', (route) => (route.request().method() === 'POST'
      ? route.fulfill({ status: 201, json: { thread: { id: 'hand-1' }, job: { id: 'job-1', status: 'queued', created_at: '2026-12-10T09:00:00Z', updated_at: '2026-12-10T09:00:00Z', specification: { repository: 'house-plan', task: 'Add prices' } } } })
      : route.fallback()));
    const line = '@codex Add prices', body = `${line}\n\nPaint\n\n${line}\n`;
    const mock = new LiveMock(title + body);
    const { editor } = await openEditor(page, body, mock);
    await placePageCursor(editor, body.length - 1);
    await page.keyboard.press('Enter');
    const request = page.getByPlaceholder('Describe the work');
    await expect(request).toHaveValue('Add prices');
    const at = title.length + body.lastIndexOf(find) + find.length;
    if (cut) {
      mock.remote([at, [cut], mock.text.length - at - cut]);
      await expect.poll(() => pageValue(editor)).toBe(`${line}\n\nPaint\n\n${find}\n`);
    }
    mock.remote(insertStep(mock.text.length, at, more));
    const kept = `${line}\n\nPaint\n\n${cut ? line : line.replace(find, find + more)}\n`;
    await expect.poll(() => pageValue(editor)).toBe(kept);
    await request.press('Enter');
    await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
    await expect.poll(() => pageValue(editor)).toBe(kept);
    // What the person types next arrives, so nothing else was on its way before it.
    await placePageCursor(editor, 0);
    await page.keyboard.type('Last ');
    await expect.poll(() => mock.text).toBe(title + 'Last ' + kept);
  });
}

test('a line that starts with another name is only text', async ({ page }) => {
  const body = 'Buy tiles\n';
  const mock = new LiveMock(title + body);
  const { editor } = await openEditor(page, body, mock);
  await placePageCursor(editor, 9);
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('@Nobody Add prices');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Paint');
  await expect.poll(() => mock.text).toBe(title + 'Buy tiles\n@Nobody Add prices\nPaint\n');
  await expect(page.getByPlaceholder('Describe the work')).toHaveCount(0);
});

test('on a page saved by hand, Assign opens the form with the section and the agent', async ({ page }) => {
  const body = '## Kitchen\n\nBuy tiles\n\n## Hall\n\nPaint\n';
  const { editor } = await openEditor(page, body);
  await placePageCursor(editor, at(body, 'Buy tiles') + 9);
  await page.keyboard.type(' /assign to codex\n');
  await expect(page.getByPlaceholder('Describe the change')).toBeFocused();
  await expect(page.locator('.hand-excerpt-text')).toHaveText('## Kitchen\n\nBuy tiles');
  await expectPageValue(editor, body);
});

test('the menu on a phone has 44 px rows, stays on screen and works by touch', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 500 });
  const { editor } = await openEditor(page, Array.from({ length: 12 }, (_, line) => `Line ${line}`).join('\n\n') + '\n');
  await placePageCursor(editor);
  await page.keyboard.type('/');
  await expect(menu(page)).toBeVisible();
  const box = (await menu(page).boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  expect(box.y).toBeGreaterThanOrEqual(0);
  expect(box.y + box.height).toBeLessThanOrEqual(500);
  for (const row of await menu(page).getByRole('option').all()) expect((await row.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await menu(page).getByRole('option', { name: 'Checklist' }).click();
  await expect(editor).toBeFocused();
  await expectPageValue(editor, /Line 11\n- \[ \] $/);
});

// expectWholeRows checks that no row is cut off at the top or bottom of the list.
async function expectWholeRows(page: Page) {
  await expect.poll(() => menu(page).evaluate((list) => {
    const box = list.getBoundingClientRect();
    return Array.from(list.children, (row) => row.getBoundingClientRect())
      .filter((row) => row.bottom > box.top + 1 && row.top < box.bottom - 1 && (row.top < box.top - 1 || row.bottom > box.bottom + 1)).length;
  })).toBe(0);
}

for (const size of [{ width: 1440, height: 900 }, { width: 390, height: 844 }, { width: 390, height: 460 }]) {
  test(`the menu shows whole rows and a sign that there are more at ${size.width} by ${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    const { editor } = await openEditor(page, 'Kitchen\n\n');
    await placePageCursor(editor);
    await page.keyboard.type('/');
    const more = page.locator('.editor-menu-more');
    await expect(more).toBeVisible();
    await expect(more).not.toHaveAttribute('data-end');
    await expectWholeRows(page);
    const rows = await menu(page).getByRole('option').count();
    for (let row = 1; row < rows; row++) {
      await page.keyboard.press('ArrowDown');
      await expect(chosen(page)).toBeInViewport({ ratio: 1 });
      await expectWholeRows(page);
    }
    // At the end the sign points back up.
    await expect(chosen(page)).toHaveText('Assign to Codex');
    await expect(more).toHaveAttribute('data-end');
    // A short list has no more to show.
    await page.keyboard.type('head');
    await expect(menu(page).getByRole('option')).toHaveCount(3);
    await expect(more).toHaveCount(0);
    await expectWholeRows(page);
  });
}

test('a divider shows as a line off the cursor line and in the preview', async ({ page }) => {
  await openEditor(page, 'Kitchen\n\n---\n\nHall\n---\n');
  await placePageCursor(page.getByLabel('Page text'), 0);
  await expect(page.locator('.cm-md-rule')).toHaveCount(1);
  await expect(page.locator('.cm-md-rule')).toHaveText('');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Preview', exact: true }).getByRole('separator')).toHaveCount(1);
});

test('the menu at both widths, light and dark', async ({ page }) => {
  const body = '## Kitchen\n\nBuy tiles before Friday.\n\n';
  const { editor } = await openEditor(page, body, new LiveMock(title + body));
  await placePageCursor(editor);
  await page.keyboard.type('/');
  await expect(menu(page)).toBeVisible();
  expect(agents).toHaveLength(2);
  await shoot(page, 'insert-menu');
});
