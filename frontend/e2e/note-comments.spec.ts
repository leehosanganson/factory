import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue, pageValue, placePageCursor, selectPageText } from './page-editor.js';
import { LiveMock } from './live-mock.js';

// Comments people leave on the words of a live page, against the mock live server (live-mock.ts).
const title = '# Renovation plan\n\n';
const body = 'The tiler comes on Monday.\n\nBuy white paint for the hall.\n\nAsk about the oven.';
const text = title + body;
const pageInfo = { file: 'plan.md', title: 'Renovation plan', hash: createHash('sha256').update(text).digest('hex'), size: Buffer.byteLength(text), updated_at: '2026-12-10T09:00:00Z' };
const ana = { id: 'u-ana', name: 'Ana', kind: 'person' as const };
const ben = { id: 'u-ben', name: 'Ben', kind: 'person' as const };

async function openPlan(page: Page, mock: LiveMock, user = ana) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: pageInfo, content: text } });
  });
  await mock.attach(page, 'house-plan', 'plan.md', user);
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const editor = page.getByLabel('Page text');
  await expectPageValue(editor, body);
  return editor;
}

const card = (page: Page) => page.locator('.live-comment-card');
const field = (page: Page, name = 'Comment') => card(page).getByRole('textbox', { name, exact: true });
const pin = (page: Page, name = 'Ben') => page.getByRole('button', { name: `Comment by ${name}`, exact: true });
const marked = (page: Page) => page.locator('.live-comment-text');
const count = (page: Page) => page.locator('.live-comment-count');

test('a comment on selected words goes to the server once and shows on the words', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  await expect(count(page)).toHaveCount(0);
  await selectPageText(editor, 'Monday');
  await page.keyboard.press('Control+Alt+M');
  await expect(field(page)).toBeFocused();
  // The words stay marked while the comment is written, and the field for an agent stays away.
  await expect(marked(page)).toHaveText('Monday');
  await expect(page.locator('.live-instruct')).toHaveCount(0);
  await field(page).fill('Can they come earlier?');
  // The answer is lost after the server added it, so the same request goes out again.
  mock.failComments = 1;
  await field(page).press('Enter');
  await expect(card(page)).toHaveCount(0);
  await expect(editor).toBeFocused();
  await expect(pin(page, 'Ana')).toBeVisible();
  await expect(count(page)).toHaveAccessibleName('1 open comment');
  expect(mock.comments).toHaveLength(1);
  expect(mock.commented).toHaveLength(2);
  expect(mock.commented[1]).toEqual(mock.commented[0]);
  expect(mock.commented[0].body).toEqual({ epoch: 'epoch-1', rev: 0, from: text.indexOf('Monday'), to: text.indexOf('Monday') + 6, body: 'Can they come earlier?' });
  expect(await pageValue(editor)).toBe(body);
});

test('the toolbar button comments on the selection, and Shift+Enter starts a new line', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'white paint');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('Matt');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('or gloss?');
  await card(page).getByRole('button', { name: 'Send' }).click();
  await expect(card(page)).toHaveCount(0);
  expect(mock.comments[0].messages[0].body).toBe('Matt\nor gloss?');
});

test('without a selection there is nothing to comment on', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  await placePageCursor(editor);
  await page.keyboard.press('Control+Alt+M');
  await expect(page.getByText('Select some text first.').first()).toBeAttached();
  await expect(card(page)).toHaveCount(0);
});

test('two people see each other\'s comments, replies and Resolve at once', async ({ page, browser }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  const context = await browser.newContext();
  try {
    const other = await context.newPage();
    await openPlan(other, mock, ben);
    await selectPageText(editor, 'oven');
    await page.keyboard.press('Control+Alt+M');
    await field(page).fill('Gas or electric?');
    await field(page).press('Enter');
    // Ben opens it from the keyboard and answers.
    await pin(other, 'Ana').focus();
    await other.keyboard.press('Enter');
    await expect(field(other, 'Reply')).toBeFocused();
    await expect(card(other).getByRole('button', { name: 'Delete' })).toHaveCount(0);
    await field(other, 'Reply').fill('Electric.');
    await field(other, 'Reply').press('Enter');
    await expect(card(other).getByRole('listitem')).toHaveCount(2);
    await expect(field(other, 'Reply')).toHaveValue('');
    await pin(page, 'Ana').click();
    await expect(card(page).getByRole('listitem')).toHaveCount(2);
    await expect(card(page).getByRole('listitem').nth(1)).toContainText('Ben');
    await expect(card(page).getByRole('listitem').nth(1)).toContainText('Electric.');
    await expect(card(page).getByRole('button', { name: 'Delete' })).toHaveCount(1);
    await card(page).getByRole('button', { name: 'Resolve' }).click();
    await expect(card(page)).toHaveCount(0);
    await expect(marked(page)).toHaveCount(0);
    await expect(marked(other)).toHaveCount(1); // Ben still has it open.
    await expect(card(other).getByText('Resolved by Ana')).toBeVisible();
    await expect(field(other, 'Reply')).toHaveCount(0);
    await card(other).getByRole('button', { name: 'Reopen' }).click();
    await expect(pin(page, 'Ana')).toBeVisible();
    // Each reply and change carries a key of its own.
    const keys = mock.commented.map((call) => call.key);
    expect(new Set(keys).size).toBe(keys.length);
  } finally {
    await context.close();
  }
});

test('a comment stays on its words while people type around them', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  mock.addComment('white paint', 'Which white?');
  await expect(marked(page)).toHaveText('white paint');
  await placePageCursor(editor, 0);
  await page.keyboard.type('Soon. ');
  const at = mock.text.indexOf('Buy');
  mock.remote([at, [0, 'First '], mock.text.length - at]);
  await expectPageValue(editor, `Soon. ${body.replace('Buy', 'First Buy')}`);
  await expect(marked(page)).toHaveText('white paint');
  await expect.poll(() => mock.comments[0].from).toBe(mock.text.indexOf('white paint'));
});

test('a comment whose words were deleted is kept in the list with its quote', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  mock.addComment('oven', 'Old or new?');
  await expect(pin(page)).toBeVisible();
  await selectPageText(editor, 'oven');
  await page.keyboard.press('Backspace');
  await expect(pin(page)).toHaveCount(0);
  await expect.poll(() => mock.comments[0].detached).toBe(true);
  await count(page).click();
  const row = page.getByRole('group', { name: 'Comments' }).getByRole('button');
  await expect(row).toContainText('Old or new?');
  await expect(row.locator('del')).toContainText('oven');
  await row.click();
  await expect(card(page).locator('del')).toContainText('oven');
  await expect(field(page, 'Reply')).toBeFocused();
  await field(page, 'Reply').fill('New one.');
  await field(page, 'Reply').press('Enter');
  await expect(card(page).getByRole('listitem')).toHaveCount(2);
});

test('deleting a reply leaves the comment, and deleting the first message asks and removes it all', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  const comment = mock.addComment('Monday', 'Too late for me.', ana);
  mock.addMessage(comment, 'Tuesday then?');
  mock.addMessage(comment, 'Fine.', ana);
  await pin(page, 'Ana').click();
  await expect(card(page).getByRole('listitem')).toHaveCount(3);
  await card(page).getByRole('listitem').nth(2).getByRole('button', { name: 'Delete' }).click();
  await page.locator('.confirm-layer').getByRole('button', { name: 'Delete' }).click();
  await expect(card(page).getByRole('listitem')).toHaveCount(2);
  await card(page).getByRole('listitem').first().getByRole('button', { name: 'Delete' }).click();
  await expect(page.locator('.confirm-layer')).toContainText('Its replies are deleted too.');
  await page.locator('.confirm-layer').getByRole('button', { name: 'Delete' }).click();
  await expect(card(page)).toHaveCount(0);
  await expect(count(page)).toHaveCount(0);
  expect(mock.comments).toHaveLength(0);
});

test('words that could not be sent stay, and go out once when the server is back', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  mock.addComment('Monday', 'Too late?');
  await pin(page).click();
  await field(page, 'Reply').fill('It is fine.');
  mock.failComments = 3;
  await field(page, 'Reply').press('Enter');
  await expect(card(page).locator('[data-message="error"]')).toHaveText('Factory could not reach the server. Try again.', { timeout: 10_000 });
  await expect(field(page, 'Reply')).toHaveValue('It is fine.');
  await field(page, 'Reply').press('Enter');
  await expect(field(page, 'Reply')).toHaveValue('');
  expect(mock.comments[0].messages).toHaveLength(2);
  expect(new Set(mock.commented.map((call) => call.key)).size).toBe(1);
});

test('Escape closes the comment, keeps what was typed and goes back to the text', async ({ page }) => {
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  mock.addComment('Monday', 'Too late?');
  await marked(page).click();
  await field(page, 'Reply').fill('Not sure');
  await page.keyboard.press('Escape');
  await expect(card(page)).toHaveCount(0);
  await expect(editor).toBeFocused();
  await pin(page).click();
  await expect(field(page, 'Reply')).toHaveValue('Not sure');
});

test('a reader sees comments and can change nothing', async ({ page }) => {
  const mock = new LiveMock(text);
  mock.canEdit = false;
  mock.addComment('Monday', 'Too late?', ana);
  await openPlan(page, mock);
  await pin(page, 'Ana').click();
  await expect(card(page)).toContainText('Too late?');
  await expect(card(page).getByRole('textbox')).toHaveCount(0);
  await expect(card(page).getByRole('button')).toHaveCount(1); // Close
  await card(page).getByRole('button', { name: 'Close' }).click();
  await expect(card(page)).toHaveCount(0);
});

test('comments work on a phone, and pass axe in light and dark', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = new LiveMock(text);
  const editor = await openPlan(page, mock);
  const comment = mock.addComment('Monday', 'Too late?');
  mock.addMessage(comment, 'Yes, sadly.', ana);
  await pin(page).click();
  await expect(card(page)).toHaveClass(/is-sheet/);
  await expect.poll(async () => {
    const box = (await card(page).boundingBox())!;
    return [box.x, box.width, Math.round(box.y + box.height)];
  }).toEqual([0, 390, 844]);
  for (const button of await card(page).getByRole('button').all()) {
    const size = (await button.boundingBox())!;
    expect(Math.min(size.width, size.height)).toBeGreaterThanOrEqual(44);
  }
  await expectNoHorizontalScroll(page);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations.map((violation) => [violation.id, violation.nodes.map((node) => node.failureSummary)])).toEqual([]);
  }
  await card(page).getByRole('button', { name: 'Close' }).click();
  await selectPageText(editor, 'oven');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(field(page)).toBeFocused();
  await field(page).fill('Gas?');
  await card(page).getByRole('button', { name: 'Send' }).click();
  await expect(count(page)).toHaveAccessibleName('2 open comments');
});
