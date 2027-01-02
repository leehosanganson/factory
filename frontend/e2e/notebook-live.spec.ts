import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import type { Locator, Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue, pageValue, placePageCursor, selectedPageText, selectPageText } from './page-editor.js';
import { LiveMock } from './live-mock.js';

// The name over another person's cursor shows for a while through an animation.
test.use({ contextOptions: { reducedMotion: 'no-preference' } });

// Live page editing against a mock live server (live-mock.ts): changes go out as steps, two tabs converge, held
// changes wait for the person, and a server without live editing keeps the Save button.
const title = '# Renovation plan\n\n';
const body = 'Buy tiles';
const pageText = title + body;
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const pageInfo = (content = pageText) => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(content), size: Buffer.byteLength(content), updated_at: '2026-12-10T09:00:00Z' });

// routeNotebook serves one notebook with one page. With a mock the page opens live; without one, the live route
// answers 404 as a server without live editing does, and saves are recorded.
async function routeNotebook(page: Page, mock: LiveMock | null) {
  const saves: { content: string; base_hash: string }[] = [];
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    if (path.includes('/live')) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    if (route.request().method() === 'PUT') {
      const sent = route.request().postDataJSON() as { content: string; base_hash: string };
      saves.push(sent);
      return route.fulfill({ json: { page: pageInfo(sent.content) } });
    }
    return route.fulfill({ json: { page: pageInfo(), content: pageText } });
  });
  if (mock) await mock.attach(page, 'house-plan', 'plan.md');
  return saves;
}

// openNotebookPage opens the page, signing in first unless the context already has a session.
async function openNotebookPage(page: Page, signIn = true, expected = body, heading = 'Renovation plan') {
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  if (signIn) {
    await page.getByLabel('Access token').fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: heading, exact: true, level: 1 })).toBeVisible();
  const editor = page.getByLabel('Page text');
  await expectPageValue(editor, expected);
  return editor;
}

// The status's full words; a phone shows a shorter form of them.
const status = (page: Page) => page.locator('.live-status .live-status-words');
const gate = (page: Page) => page.getByRole('region', { name: 'Changes waiting' });

// goOffline types while the live server cannot be reached, until the changes are held.
async function typeOffline(page: Page, mock: LiveMock, text: string) {
  mock.offline = true;
  await page.keyboard.type(text);
  await expect(status(page)).toHaveText('Offline · 1 change waiting');
}

test('a live page sends each change as a step with its idempotency key and shows Saved', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await expect(status(page)).toHaveText('Saved');
  await placePageCursor(editor);
  await page.keyboard.type(' and grout');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
  // There is no Save button: every change is sent as it is typed.
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(mock.posts.length).toBeGreaterThan(0);
  for (const post of mock.posts) {
    expect(post.key).toBe(post.body.step_id);
    expect(post.csrf).toBeTruthy();
    expect(post.body.client_id).toBe('client-1');
  }
  expect(new Set(mock.posts.map((post) => post.key)).size).toBe(mock.posts.length);
  // One step in flight at a time: each step is based on the revision the one before it made.
  expect(mock.posts.map((post) => post.body.base_rev)).toEqual(mock.posts.map((_, index) => index));
  expect(mock.refused).toEqual([]);
  // A change from someone else arrives in the editor.
  mock.remote([title.length, [0, 'Grey '], body.length + ' and grout'.length]);
  await expectPageValue(editor, 'Grey ' + body + ' and grout');
});

test('grid row addition and concurrent cell typing converge', async ({ page }) => {
  const grid = '| Item | Price |\n| --- | ---: |\n| Tiles | 40 |\n';
  const mock = new LiveMock(title + grid);
  await routeNotebook(page, mock);
  const first = await openNotebookPage(page, true, grid);
  const other = await page.context().newPage();
  await routeNotebook(other, mock);
  const second = await openNotebookPage(other, false, grid);
  mock.hold('client-1');
  await placePageCursor(first, grid.indexOf('Tiles'));
  await page.keyboard.type('Blue ');
  await placePageCursor(second, grid.indexOf('40'));
  await other.keyboard.press('Enter');
  await expectPageValue(second, grid + '|  |  |\n');
  mock.release('client-1');
  const expected = grid.replace('Tiles', 'Blue Tiles') + '|  |  |\n';
  await expectPageValue(first, expected);
  await expectPageValue(second, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  await other.close();
});

test('a pipe being composed survives an edit in another cell', async ({ page }) => {
  const grid = '| Item | Price |\n| --- | ---: |\n| Tiles | 40 |\n';
  const mock = new LiveMock(title + grid);
  await routeNotebook(page, mock);
  const first = await openNotebookPage(page, true, grid);
  const other = await page.context().newPage();
  await routeNotebook(other, mock);
  const second = await openNotebookPage(other, false, grid);
  await placePageCursor(first, grid.indexOf(' | 40'));
  const session = await page.context().newCDPSession(page);
  const step = (text: string) => session.send('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
  await step('x');
  await step('x|');
  await placePageCursor(second, grid.indexOf('Item'));
  await other.keyboard.type('Blue ');
  await expect.poll(() => pageValue(first)).toContain('Blue Item');
  await step('x|y');
  await session.send('Input.insertText', { text: 'x|y' });
  const expected = grid.replace('Item', 'Blue Item').replace('Tiles', 'Tilesx\\|y');
  await expectPageValue(first, expected);
  await expectPageValue(second, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  await other.close();
});

test('two people edit separate cells without moving the other cursor', async ({ page }) => {
  const grid = '| Item | Price |\n| --- | ---: |\n| Tiles | 40 |\n';
  const mock = new LiveMock(title + grid);
  await routeNotebook(page, mock);
  const first = await openNotebookPage(page, true, grid);
  const other = await page.context().newPage();
  await routeNotebook(other, mock);
  const second = await openNotebookPage(other, false, grid);
  await placePageCursor(first, grid.indexOf('40') + 2);
  await page.keyboard.type('0');
  await expectPageValue(second, grid.replace('40', '400'));
  await placePageCursor(second, grid.indexOf('Tiles'));
  await other.keyboard.type('Blue ');
  await expectPageValue(first, grid.replace('Tiles | 40', 'Blue Tiles | 400'));
  await page.keyboard.type('1');
  const expected = grid.replace('Tiles | 40', 'Blue Tiles | 4001');
  await expectPageValue(second, expected);
  await expect.poll(() => mock.text).toBe(title + expected);
  await other.close();
});

test('two tabs typing at once converge, one rebasing its change over stale_rev', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const first = await openNotebookPage(page);
  const other = await page.context().newPage();
  await routeNotebook(other, mock);
  const second = await openNotebookPage(other, false);
  mock.hold('client-1');
  await placePageCursor(first);
  await page.keyboard.type('AAA');
  await placePageCursor(second, 0);
  await other.keyboard.type('BB');
  await expect.poll(() => mock.text).toBe(title + 'BB' + body);
  // The first tab's held step was based on the old revision, so it is refused and sent again over the new text.
  mock.release('client-1');
  await expect.poll(() => mock.text).toBe(title + 'BB' + body + 'AAA');
  await expectPageValue(first, 'BB' + body + 'AAA');
  await expectPageValue(second, 'BB' + body + 'AAA');
  expect(mock.refused).toContain('stale_rev');
  const firstPosts = mock.posts.filter((post) => post.body.client_id === 'client-1');
  expect(firstPosts[0].body.base_rev).toBe(0);
  expect(firstPosts.at(-1)!.body.base_rev).toBeGreaterThan(0);
  expect(firstPosts.at(-1)!.key).not.toBe(firstPosts[0].key);
  await expect(status(page)).toHaveText('Saved');
  await expect(status(other)).toHaveText('Saved');
  await other.close();
});

test('a new epoch opens the page again and keeps unsent text waiting until Send', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await typeOffline(page, mock, ' and grout');
  // The server restarts with a new epoch while this tab is offline.
  mock.restart();
  const sent = mock.posts.length;
  mock.offline = false;
  await expect(gate(page)).toBeVisible();
  await expect(status(page)).toHaveText('1 change waiting');
  await expectPageValue(editor, body + ' and grout');
  await page.waitForTimeout(1500);
  expect(mock.posts.length).toBe(sent);
  expect(mock.text).toBe(pageText);
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  // The waiting text goes as one step in the new epoch.
  expect(mock.posts.slice(sent).map((post) => post.body.epoch)).toEqual(['epoch-2']);
  await expect(gate(page)).toHaveCount(0);
  await expect(status(page)).toHaveText('Saved');
});

test('a server that forgot this tab opens the page again and keeps unsent text waiting', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await page.keyboard.type(' and');
  await expect.poll(() => mock.text).toBe(pageText + ' and');
  // The server drops the page: the stream and the steps from this tab now answer 404.
  mock.drop();
  await page.keyboard.type(' grout');
  await expect(gate(page)).toBeVisible();
  await expect(status(page)).toHaveText('1 change waiting');
  await expect(page.locator('.live-waiting-text')).toHaveText(' grout');
  expect(mock.text).toBe(pageText + ' and');
  expect(mock.refused).toContain('not_found');
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  // The page was opened again as a new client, which sent the waiting text.
  expect(mock.posts.at(-1)!.body.client_id).not.toBe('client-1');
  await expect(status(page)).toHaveText('Saved');
  // A drop while nobody types is noticed through the stream, and the page carries on as a new client.
  const opened = mock.openCount;
  const streams = mock.streamsRefused;
  mock.drop();
  const posts = mock.posts.length;
  await expect.poll(() => mock.openCount).toBeGreaterThan(opened);
  expect(mock.streamsRefused).toBeGreaterThan(streams);
  await expect(status(page)).toHaveText('Saved');
  await placePageCursor(editor);
  await page.keyboard.type('!');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout!');
  expect(mock.posts.length).toBeGreaterThan(posts);
  await expect(gate(page)).toHaveCount(0);
});

test('a change refused without a reason stops and says Not sent', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  mock.forbidden = true;
  await placePageCursor(editor);
  await page.keyboard.type('!');
  const refused = page.getByRole('region', { name: 'Change not sent' });
  await expect(refused).toContainText('Not sent.');
  await expect(status(page)).toHaveText('Not sent');
  const posts = mock.posts.length;
  await page.waitForTimeout(1500);
  expect(mock.posts.length).toBe(posts);
  for (const name of ['Copy', 'Discard']) await expect(refused.getByRole('button', { name, exact: true })).toBeVisible();
});

test('changes made offline wait for Send, Review or Discard and are never sent by themselves', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await typeOffline(page, mock, ' and grout');
  const sent = mock.posts.length;
  mock.offline = false;
  await expect(gate(page)).toBeVisible();
  await expect(gate(page)).toContainText('1 change waiting');
  // The waiting text is marked in the page, so the person can see what was not sent.
  await expect(page.locator('.live-waiting-text')).toHaveText(' and grout');
  for (const name of ['Send', 'Review', 'Discard']) await expect(gate(page).getByRole('button', { name, exact: true })).toBeVisible();
  // A change from someone else still arrives while the person decides.
  mock.remote([title.length, [0, 'Grey '], body.length]);
  await expectPageValue(editor, 'Grey ' + body + ' and grout');
  await page.waitForTimeout(1500);
  expect(mock.posts.length).toBe(sent);
  await gate(page).getByRole('button', { name: 'Review', exact: true }).click();
  // Review shows each change with a few words of the page around it, with only the new text marked.
  const review = gate(page).getByRole('list', { name: 'Not sent yet' });
  await expect(review.getByRole('listitem')).toHaveCount(1);
  await expect(review.getByRole('listitem')).toHaveText('Grey Buy tilesAdded:  and grout');
  await expect(review.locator('ins')).toHaveText('Added:  and grout');
  await gate(page).getByRole('button', { name: 'Discard', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Discard', exact: true }).click();
  await expectPageValue(editor, 'Grey ' + body);
  await expect(gate(page)).toHaveCount(0);
  await expect(page.locator('.live-waiting-text')).toHaveCount(0);
  await expect(status(page)).toHaveText('Saved');
  expect(mock.posts.length).toBe(sent);
  expect(mock.text).toBe(title + 'Grey ' + body);
});

test('a server without live editing keeps the Save button', async ({ page }) => {
  const saves = await routeNotebook(page, null);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await page.keyboard.type(' and grout');
  await expect(page.locator('.live-status')).toHaveCount(0);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(saves).toEqual([{ content: pageText + ' and grout', base_hash: sha(pageText) }]);
});

test('the live page and its waiting changes pass axe and fit a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await typeOffline(page, mock, ' and grout');
  await expectNoHorizontalScroll(page);
  mock.offline = false;
  await expect(gate(page)).toBeVisible();
  await gate(page).getByRole('button', { name: 'Review', exact: true }).click();
  await expectNoHorizontalScroll(page);
  const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(results.violations.map((violation) => violation.id)).toEqual([]);
});

// Tracked changes and presence: an agent's suggestions drawn in the text with Keep and Drop, other people's cursors,
// and an agent at work.
const planBody = 'Buy tiles on Monday.\nPaint the hall.';
const planText = title + planBody;
const at = (words: string) => planText.indexOf(words);
const suggestionBar = (page: Page) => page.getByRole('region', { name: 'Suggestions' });
const offer = (page: Page) => page.getByRole('group', { name: /^Suggested by / });

// clickAt presses the mouse on the middle of an element in the editor, as a person does. Playwright's own click
// refuses an element inside the editor's text, whose line it takes for one covering it.
async function clickAt(page: Page, locator: Locator) {
  const box = (await locator.boundingBox())!;
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
}

// expectAccepted waits until the page has the server's answer too. Before that, leaving rightly asks "Leave this page?".
// The page sends its cursor at the new revision only after that answer.
async function expectAccepted(mock: LiveMock, text: string) {
  await expect.poll(() => mock.text).toBe(text);
  await expect.poll(() => mock.cursorSent).toMatchObject({ rev: mock.rev });
}

async function openPlan(page: Page, mock: LiveMock) {
  await routeNotebook(page, mock);
  return openNotebookPage(page, true, planBody);
}

test('agent suggestions show as tracked changes; one is kept from its popover and one dropped by keyboard', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  mock.suggest(at('hall'), at('hall'), 'white ');
  const editor = await openPlan(page, mock);
  await expect(page.locator('.live-suggest-insert')).toHaveText(['Tuesday', 'white ']);
  // Each suggestion's chip shows its author's initial and names them for screen readers and in a tooltip.
  await expect(page.getByRole('button', { name: 'Suggested by Research agent' })).toHaveCount(2);
  await expect(page.locator('.live-suggest-chip').first()).toHaveAttribute('title', 'Suggested by Research agent');
  await expect(page.locator('.live-suggest-deleted')).toHaveText('Monday');
  await expect(page.locator('.live-suggest-chip[data-kind="agent"]')).toHaveCount(2);
  await expect(suggestionBar(page)).toContainText('2 suggestions from Research agent');
  // The page text itself never holds a suggestion.
  await expectPageValue(editor, planBody);
  await clickAt(page, page.locator('.live-suggest-insert').first());
  const keepOffer = page.getByRole('group', { name: 'Suggested by Research agent: replace “Monday” with “Tuesday”' });
  await keepOffer.getByRole('button', { name: 'Keep', exact: true }).click();
  // The keep comes back as one step from the server, made with this tab's client, and is applied once.
  await expect.poll(() => mock.text).toBe(title + 'Buy tiles on Tuesday.\nPaint the hall.');
  await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
  await expect(suggestionBar(page)).toContainText('1 suggestion from Research agent');
  await expect(page.locator('.live-suggest-deleted')).toHaveCount(0);
  // Keyboard: the caret on a suggestion offers it, Tab reaches its buttons.
  await placePageCursor(editor, 'Buy tiles on Tuesday.\nPaint the '.length);
  await expect(offer(page)).toHaveAccessibleName('Suggested by Research agent: insert “white ”');
  await page.keyboard.press('Tab');
  await expect(offer(page).getByRole('button', { name: 'Keep', exact: true })).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(suggestionBar(page)).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
  await expect(editor).toBeFocused();
  await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
  expect(mock.decisions.map((decision) => decision.path)).toEqual(['s-1/keep', 's-2/drop']);
  for (const decision of mock.decisions) {
    expect(decision.key).toMatch(/^[A-Za-z0-9_-]{1,128}$/);
    expect(decision.csrf).toBeTruthy();
  }
  expect(mock.suggestions.map((suggestion) => suggestion.status)).toEqual(['kept', 'dropped']);
  expect(mock.refused).toEqual([]);
});

test('keyboard review returns to the next open change after Keep', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 6, 'Tuesday');
  mock.suggest(at('hall'), at('hall'), 'white ');
  const editor = await openPlan(page, mock);
  const review = suggestionBar(page).getByRole('button', { name: 'Review one' });
  await review.press('Enter');
  await expect(offer(page)).toBeVisible();
  await page.keyboard.press('Tab');
  await expect(offer(page).getByRole('button', { name: 'Keep' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(offer(page)).toHaveCount(0);
  await expect(review).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(offer(page)).toHaveAccessibleName(/insert “white ”/);
  await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
});

test('after Drop in the middle of a long page, Review one goes on to the change after it and the page keeps its place', async ({ page }) => {
  const lines = Array.from({ length: 80 }, (_, line) => `Line ${line} here.`).join('\n');
  const text = title + lines;
  const mock = new LiveMock(text);
  for (const line of [2, 50, 52]) mock.suggest(text.indexOf(`Line ${line} here`), text.indexOf(`Line ${line} here`), `New ${line} `);
  await routeNotebook(page, mock);
  await openNotebookPage(page, true, lines);
  const review = suggestionBar(page).getByRole('button', { name: /^Review (one|next)$/ });
  await review.click();
  await review.click();
  await expect(offer(page)).toHaveAccessibleName(/New 50/);
  const line = page.locator('.cm-line', { hasText: 'Line 51 here.' });
  // The offer shows before the editor has scrolled to it.
  await expect(line).toBeInViewport();
  await expect(offer(page)).toBeInViewport({ ratio: 1 });
  const spot = () => line.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await spot();
  await offer(page).getByRole('button', { name: 'Drop' }).click();
  await expect(offer(page)).toHaveCount(0);
  await expect(review).toBeFocused();
  expect(Math.abs(await spot() - before)).toBeLessThan(60);
  // The bar stays in view, so a mouse reaches the next change without scrolling back up.
  await expect(review).toBeInViewport({ ratio: 1 });
  const heading = (await page.getByRole('heading', { name: 'Renovation plan', level: 1 }).boundingBox())!;
  expect((await suggestionBar(page).boundingBox())!.y).toBeGreaterThanOrEqual(heading.y + heading.height);
  await page.keyboard.press('Enter');
  await expect(offer(page)).toHaveAccessibleName(/New 52/);
});

test('a long title never covers the suggestions, and all of it is in its tooltip', async ({ page }) => {
  const heading = 'Renovation plan for the kitchen, the hall and both of the bathrooms upstairs';
  const lines = Array.from({ length: 80 }, (_, line) => `Line ${line} here.`).join('\n');
  const text = `# ${heading}\n\n${lines}`;
  const mock = new LiveMock(text);
  mock.suggest(text.indexOf('Line 2 here'), text.indexOf('Line 2 here'), 'New ');
  await routeNotebook(page, mock);
  await openNotebookPage(page, true, lines, heading);
  const name = page.getByRole('heading', { name: heading, level: 1 });
  await expect(name).toHaveAttribute('title', heading);
  await page.mouse.wheel(0, 900);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(300);
  // A click needs the button's middle to be uncovered.
  const review = suggestionBar(page).getByRole('button', { name: /^Review (one|next)$/ });
  await expect(review).toBeInViewport({ ratio: 1 });
  const tools = (await page.locator('.page-tools').boundingBox())!;
  const top = (await suggestionBar(page).boundingBox())!.y;
  expect(top).toBeGreaterThanOrEqual(tools.y + tools.height - 1);
  expect(top).toBeLessThanOrEqual(tools.y + tools.height + 1);
  await review.click({ timeout: 5000 });
  await expect(offer(page)).toBeVisible();
});

test('the title, the text and the rows between them start at one line, near the middle of the screen', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 6, 'Tuesday');
  mock.delegate('working', 'Reading the page');
  const editor = await openPlan(page, mock);
  const left = async (locator: Locator) => (await locator.boundingBox())!.x;
  const words = await editor.locator('.cm-line').first().evaluate((line) => {
    const range = document.createRange();
    range.selectNodeContents(line);
    return range.getBoundingClientRect().x;
  });
  const heading = page.getByRole('heading', { name: 'Renovation plan', level: 1 });
  for (const start of [await left(heading), await left(page.locator('.live-agents .live-face').first()), await left(suggestionBar(page).locator('.live-suggest-count'))]) {
    expect(Math.abs(start - words)).toBeLessThanOrEqual(2);
  }
  const main = (await page.getByRole('main').boundingBox())!;
  const text = (await editor.boundingBox())!;
  expect(text.width).toBeLessThanOrEqual(716); // 700px of text with 8px gutters.
  // A comment's card and its gutters fit on the right.
  expect(main.x + main.width - (text.x + text.width)).toBeGreaterThanOrEqual(240);
});

test('a refused Keep leaves focus on Keep, so it can be tried again', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 6, 'Tuesday');
  const editor = await openPlan(page, mock);
  await page.route('**/suggestions/*/keep', async (route) => {
    await new Promise((done) => setTimeout(done, 300));
    await route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
  }, { times: 1 });
  await suggestionBar(page).getByRole('button', { name: 'Review one' }).click();
  const keep = offer(page).getByRole('button', { name: 'Keep' });
  await keep.focus();
  await page.keyboard.press('Enter');
  await expect(suggestionBar(page).locator('[data-message="error"]')).toBeVisible();
  await expect(keep).toBeEnabled();
  await expect(keep).toBeFocused();
  await page.keyboard.press('Enter');
  await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
});

test.describe('touch review', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });
  test('keep a single change on a phone', async ({ page }) => {
    const mock = new LiveMock(planText);
    mock.suggest(at('Monday'), at('Monday') + 6, 'Tuesday');
    const editor = await openPlan(page, mock);
    await suggestionBar(page).getByRole('button', { name: 'Review one' }).tap();
    await offer(page).getByRole('button', { name: 'Keep' }).tap();
    await expect(offer(page)).toHaveCount(0);
    await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
    await expect(editor).toBeFocused();
  });
});

test('Keep all keeps exactly the suggestions shown, each once', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  // Suggestions arriving on the stream after the page opened are drawn too.
  mock.suggest(at('tiles'), at('tiles') + 'tiles'.length, 'grey tiles');
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  mock.suggest(at('hall'), at('hall') + 'hall'.length, 'hallway');
  await expect(suggestionBar(page)).toContainText('3 suggestions from Research agent');
  await suggestionBar(page).getByRole('button', { name: 'Keep all' }).click();
  await expectPageValue(editor, 'Buy grey tiles on Tuesday.\nPaint the hallway.');
  expect(mock.text).toBe(title + 'Buy grey tiles on Tuesday.\nPaint the hallway.');
  await expect(suggestionBar(page)).toHaveCount(0);
  expect(mock.decisions).toHaveLength(1);
  expect(mock.decisions[0].path).toBe('keep-all');
  expect(mock.decisions[0].body.ids).toEqual(['s-1', 's-2', 's-3']);
});

test('an outdated suggestion is dimmed and can only be dropped', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  const editor = await openPlan(page, mock);
  await expect(page.locator('.live-suggest-insert')).not.toHaveClass(/is-outdated/);
  // Ben edits inside the replaced text.
  mock.remote([at('Monday') + 3, [0, 'X'], planText.length - at('Monday') - 3]);
  await expectPageValue(editor, 'Buy tiles on MonXday.\nPaint the hall.');
  await expect(page.locator('.live-suggest-insert')).toHaveClass(/is-outdated/);
  // The text shows an Outdated tag, explained for screen readers and in a tooltip, and the bar counts it.
  const tag = page.locator('.markdown-editor .live-suggest-tag');
  await expect(tag).toHaveText('Outdated: the text changed after this was suggested');
  await expect(tag).toHaveAttribute('title', 'The text changed after this was suggested');
  await expect(suggestionBar(page)).toContainText('1 suggestion from Research agent · 1 outdated');
  await expect(suggestionBar(page).getByRole('button', { name: 'Keep all' })).toBeDisabled();
  await clickAt(page, page.locator('.live-suggest-insert'));
  await expect(offer(page)).toHaveAccessibleName('Suggested by Research agent: replace “Monday” with “Tuesday”. Outdated: the text changed after this was suggested');
  await expect(offer(page)).toContainText('Outdated');
  await expect(offer(page)).toContainText('The text changed after this was suggested.');
  await expect(offer(page).getByRole('button', { name: 'Keep', exact: true })).toHaveCount(0);
  await offer(page).getByRole('button', { name: 'Drop', exact: true }).click();
  await expect(suggestionBar(page)).toHaveCount(0);
  await expectPageValue(editor, 'Buy tiles on MonXday.\nPaint the hall.');
  expect(mock.suggestions[0].status).toBe('dropped');
});

test('a suggestion moves with a remote step before it and with local typing', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  const editor = await openPlan(page, mock);
  mock.remote([title.length, [0, 'Grey: '], planBody.length]);
  await expectPageValue(editor, 'Grey: ' + planBody);
  await expect(page.locator('.live-suggest-deleted')).toHaveText('Monday');
  // Text typed at the edge of a suggestion stays outside it.
  await placePageCursor(editor, ('Grey: Buy tiles on Monday').length);
  await page.keyboard.type('!');
  await expect.poll(() => mock.text).toBe(title + 'Grey: Buy tiles on Monday!.\nPaint the hall.');
  await expect(page.locator('.live-suggest-deleted')).toHaveText('Monday');
  await expect(page.locator('.live-suggest-insert')).not.toHaveClass(/is-outdated/);
  await suggestionBar(page).getByRole('button', { name: 'Keep all' }).click();
  await expectPageValue(editor, 'Grey: Buy tiles on Tuesday!.\nPaint the hall.');
  expect(mock.text).toBe(title + 'Grey: Buy tiles on Tuesday!.\nPaint the hall.');
});

// The faces in the page's title bar open the list of who is here.
const faces = (page: Page) => page.getByRole('button', { name: /^Who is here: / });
const here = (page: Page) => page.getByRole('list', { name: 'Who is here' });

test('another person shows with a named cursor and a face, and this tab sends its own cursor', async ({ page }) => {
  const mock = new LiveMock(planText);
  const ben = { id: 'u-ben', name: 'Ben', kind: 'person' } as const;
  mock.join('c-ben-1', ben, { anchor: at('Paint'), head: at('Paint') + 'Paint'.length });
  const editor = await openPlan(page, mock);
  await expect(page.locator('.live-caret-name')).toHaveText('Ben');
  await expect(page.locator('.live-remote-selection')).toHaveText('Paint');
  await expect(faces(page)).toHaveAccessibleName('Who is here: Ben');
  await faces(page).click();
  await expect(here(page).getByRole('listitem')).toHaveText(['BN' + 'Ben in Renovation plan']);
  await page.keyboard.press('Escape');
  // Ben's cursor follows his moves and the text typed before it.
  mock.move('c-ben-1', { anchor: at('hall'), head: at('hall') });
  await expect(page.locator('.live-remote-selection')).toHaveCount(0);
  mock.remote([title.length, [0, 'Now: '], planBody.length]);
  await expectPageValue(editor, 'Now: ' + planBody);
  await expect.poll(() => editor.evaluate((node) => {
    const view = (node as HTMLElement & { cmTile: { root: { view: { posAtDOM(dom: Node): number } } } }).cmTile.root.view;
    return view.posAtDOM(node.querySelector('.live-caret')!);
  })).toBe('Now: Buy tiles on Monday.\nPaint the '.length);
  // This tab's cursor goes out as presence.
  const sent = mock.presence;
  await placePageCursor(editor, 3);
  await expect.poll(() => mock.presence).toBeGreaterThan(sent);
  mock.leave('c-ben-1');
  await expect(page.locator('.live-caret')).toHaveCount(0);
  await expect(faces(page)).toHaveCount(0);
});

// A long page with two sections, so the second one starts far below the screen.
const longPlan = title + '## Rooms\n\n' + 'Paint a wall.\n\n'.repeat(60) + '## Budget\n\nTiles cost 40.\n\n' + 'Check a price.\n\n'.repeat(30);
const inLong = (words: string) => longPlan.indexOf(words);
const longBody = longPlan.slice(title.length);

for (const size of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
  test.describe(`who is here at ${size.width}`, () => {
    test.use({ viewport: size, hasTouch: size.width === 390 });

    test('lists each person with their heading, and choosing one scrolls there without moving the caret', async ({ page }) => {
      const mock = new LiveMock(longPlan);
      mock.join('c-ben-1', { id: 'u-ben', name: 'Benedict Montgomery', kind: 'person' });
      mock.join('c-ben-2', { id: 'u-ben', name: 'Benedict Montgomery', kind: 'person' }, { anchor: inLong('Tiles'), head: inLong('Tiles') });
      mock.join('c-di-1', { id: 'u-di', name: 'Di', kind: 'person' });
      await routeNotebook(page, mock);
      const editor = await openNotebookPage(page, true, longBody);
      await placePageCursor(editor, 3);
      await expect.poll(() => mock.cursorSent).toMatchObject({ head: title.length + 3 });
      const summary = faces(page);
      const press = () => (size.width === 390 ? summary.tap() : summary.click());
      await press();
      // Two tabs of one person are one row, with the place of the tab whose cursor is in the text.
      await expect(here(page).getByRole('listitem')).toHaveCount(2);
      const ben = here(page).getByRole('button', { name: 'Benedict Montgomery in Budget' });
      await expect(ben).toBeVisible();
      await expect(here(page).getByRole('listitem').nth(1)).toHaveText('DIDi');
      await expect(here(page).getByRole('button')).toHaveCount(1);
      expect(Math.round((await ben.boundingBox())!.height)).toBeGreaterThanOrEqual(44);
      await expectNoHorizontalScroll(page);
      // The open list follows a move.
      mock.move('c-ben-2', { anchor: inLong('Paint'), head: inLong('Paint') });
      await expect(here(page).getByRole('button', { name: 'Benedict Montgomery in Rooms' })).toBeVisible();
      mock.move('c-ben-2', { anchor: inLong('Tiles'), head: inLong('Tiles') });
      await expect(page.locator('.live-caret')).not.toBeInViewport();
      if (size.width === 390) await ben.tap();
      else await ben.click();
      await expect(here(page)).toBeHidden();
      await expect(page.locator('.live-caret-name')).toBeInViewport();
      await expect(page.locator('.live-caret-name')).toHaveText('Benedict Montgomery');
      await expect(page.locator('.live-caret-name')).toBeVisible();
      // This person's own caret did not move: typing would still land where it was.
      expect(await editor.evaluate((node) => (node as HTMLElement & { cmTile: { root: { view: { state: { selection: { main: { head: number } } } } } } }).cmTile.root.view.state.selection.main.head)).toBe(3);
    });
  });
}

async function openLong(page: Page, mock: LiveMock, body = longBody) {
  await routeNotebook(page, mock);
  return openNotebookPage(page, true, body);
}
const benHere = { id: 'u-ben', name: 'Ben', kind: 'person' } as const;
const diHere = { id: 'u-di', name: 'Di', kind: 'person' } as const;
const inTiles = { anchor: inLong('Tiles'), head: inLong('Tiles') };

test('the list drops who leaves, closes with the last one and stays closed when they come back', async ({ page }) => {
  const mock = new LiveMock(longPlan);
  mock.join('c-ben-1', benHere, inTiles);
  mock.join('c-di-1', diHere, inTiles);
  await openLong(page, mock);
  await faces(page).click();
  await expect(here(page).getByRole('listitem')).toHaveCount(2);
  mock.leave('c-di-1');
  await expect(here(page).getByRole('listitem')).toHaveText(['BNBen in Budget']);
  mock.leave('c-ben-1');
  await expect(faces(page)).toHaveCount(0);
  mock.join('c-ben-2', benHere, inTiles);
  await expect(faces(page)).toBeVisible();
  await expect(here(page)).toBeHidden();
  await faces(page).click();
  await expect(here(page).getByRole('listitem')).toHaveText(['BNBen in Budget']);
});

test('a heading deleted above a cursor gives way to the one before it, and headings show as plain words', async ({ page }) => {
  const text = longPlan.replace('## Budget', '## **Budget** for [`tiles`](https://example.com/tiles)');
  const mock = new LiveMock(text);
  const tiles = text.indexOf('Tiles cost');
  mock.join('c-di-1', diHere, { anchor: tiles, head: tiles });
  await openLong(page, mock, text.slice(title.length));
  await faces(page).click();
  await expect(here(page).getByRole('button', { name: 'Di in Budget for tiles', exact: true })).toBeVisible();
  const heading = text.indexOf('## **Budget**');
  mock.remote([heading, [tiles - heading], text.length - tiles]);
  await expect(here(page).getByRole('button', { name: 'Di in Rooms', exact: true })).toBeVisible();
});

test('on a page with no headings a person can still be found, and a reader can look too', async ({ page }) => {
  const text = 'Paint a wall.\n\n'.repeat(60) + 'Tiles cost 40.\n';
  const mock = new LiveMock(text);
  mock.canEdit = false;
  const tiles = text.indexOf('Tiles');
  mock.join('c-ben-1', benHere, { anchor: tiles, head: tiles });
  await routeNotebook(page, mock);
  // Without a title heading the page is named by its file.
  const editor = await openNotebookPage(page, true, text, 'Plan');
  await expect(editor).toHaveAttribute('aria-readonly', 'true');
  await expect(page.locator('.live-caret')).not.toBeInViewport();
  await faces(page).click();
  await here(page).getByRole('button', { name: 'Ben', exact: true }).click();
  await expect(here(page)).toBeHidden();
  await expect(page.locator('.live-caret')).toBeInViewport();
});

test.describe('faces on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

  test('a person\'s face comes before an agent\'s, the list has the same order, and a tap outside closes it', async ({ page }) => {
    const mock = new LiveMock(longPlan);
    mock.delegate('working', 'Reading the page');
    mock.join('c-ben-1', benHere, inTiles);
    mock.join('c-di-1', diHere, inTiles);
    await openLong(page, mock);
    await expect(faces(page).locator('.live-face:visible')).toHaveText(['BN', '+2']);
    await faces(page).tap();
    await expect(here(page).locator('.live-roster-name')).toHaveText(['Ben', 'Di', 'Research agent']);
    // The list is a sheet over the page, as other menus are on a phone.
    await expect(page.getByRole('dialog', { name: 'Who is here' })).toBeVisible();
    await page.touchscreen.tap(195, 300);
    await expect(here(page)).toBeHidden();
    await expect(faces(page)).toBeFocused();
  });
});

test('who is here works with the keyboard, and places an agent only by the text it was given', async ({ page }) => {
  const mock = new LiveMock(longPlan);
  mock.run = 'hold';
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page, true, longBody);
  await instruct(page, editor, 'Tiles cost', 'Check the price.');
  await expect.poll(() => mock.delegated.length).toBe(1);
  const summary = faces(page);
  await summary.focus();
  await page.keyboard.press('Enter');
  // An agent at work has the mark work has everywhere, which says what it is doing.
  const agent = here(page).getByRole('button', { name: /^Any agent in Budget (Waiting|Work|Making)/ });
  await expect(agent).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(here(page)).toBeHidden();
  await expect(summary).toBeFocused();
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.keyboard.press('Enter');
  await expect(agent).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(here(page)).toBeHidden();
  await expect(editor.getByText('Tiles cost 40.')).toBeInViewport();
});

test('a name label keeps off the text and off the line this person types on', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = new LiveMock(title + 'Buy tiles.\nPaint the hall.\nCall Sam.\n');
  const ben = { id: 'u-ben', name: 'Ben', kind: 'person' } as const;
  const hall = mock.text.indexOf('the hall');
  mock.join('c-ben-1', ben, { anchor: hall, head: hall });
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page, true, 'Buy tiles.\nPaint the hall.\nCall Sam.\n');
  const name = page.locator('.live-caret-name');
  // With text above and below, the label sits after the end of its line.
  await expect(page.locator('.live-caret')).toHaveAttribute('data-spot', 'beside');
  await expect(name).toBeVisible();
  const line = await editor.locator('.cm-line').filter({ hasText: 'Paint' }).evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node.lastChild!);
    return range.getBoundingClientRect().right;
  });
  expect((await name.boundingBox())!.x).toBeGreaterThanOrEqual(line);
  // Typing on the same line hides the label rather than cover it.
  await placePageCursor(editor, 'Buy tiles.\nPaint'.length);
  await expect(page.locator('.live-caret')).not.toHaveAttribute('data-spot', 'beside');
  const [label, typing] = [(await name.boundingBox())!, await page.locator('.cm-cursor-primary').boundingBox()];
  expect(label.y >= typing!.y + typing!.height - 1 || label.y + label.height <= typing!.y + 1).toBe(true);
  await expectNoHorizontalScroll(page);
});

for (const [screen, width, spot] of [['a phone', 390, 'hidden'], ['a wide page', 1280, 'above']] as const) test(`with text all around, a cursor on ${screen} has its name label ${spot}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  // Avoid a non-breaking space run: Chrome can wrap it at the cursor widget,
  // leaving half the line free for the label.
  const words = 'The hall needs two coats of white paint and the tiles go down after that. '.repeat(12).trim();
  const mock = new LiveMock(title + words);
  const middle = title.length + Math.floor(words.length / 2);
  mock.join('c-ben-1', { id: 'u-ben', name: 'Ben', kind: 'person' }, { anchor: middle, head: middle });
  await routeNotebook(page, mock);
  await openNotebookPage(page, true, words);
  const caret = page.locator('.live-caret');
  await expect(caret).toHaveAttribute('data-spot', spot);
  // The cursor itself is always drawn; only the words over the text go.
  await expect(caret).toBeInViewport();
  const name = page.locator('.live-caret-name');
  if (spot === 'hidden') await expect(name).toBeHidden();
  else await expect(name).toBeVisible();
  await expectNoHorizontalScroll(page);
});

test('the bar counts through the suggestions while they are read one by one', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 6, 'Tuesday');
  mock.suggest(at('hall'), at('hall'), 'white ');
  await openPlan(page, mock);
  const count = suggestionBar(page).locator('.live-suggest-count');
  await expect(count).toContainText(/^\D*2 suggestions from Research agent/);
  await suggestionBar(page).getByRole('button', { name: 'Review one' }).click();
  await expect(count).toContainText('1 of 2 suggestions from Research agent');
  await suggestionBar(page).getByRole('button', { name: 'Review next' }).click();
  await expect(count).toContainText('2 of 2 suggestions from Research agent');
  // With one left there is no next one and nothing to count.
  await offer(page).getByRole('button', { name: 'Drop' }).click();
  await expect(count).toContainText(/^\D*1 suggestion from Research agent/);
  await suggestionBar(page).getByRole('button', { name: 'Review one' }).click();
  await expect(offer(page)).toBeVisible();
  await expect(count).toContainText(/^\D*1 suggestion from Research agent/);
  await expect(suggestionBar(page).getByRole('button', { name: 'Review one' })).toBeVisible();
});

test('a phone says Saved in words, and the page tool says Assign', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openPlan(page, new LiveMock(planText));
  const saved = page.locator('.live-status[data-tone="ok"]');
  await expect(saved.locator('.live-status-short')).toHaveText('Saved');
  expect((await saved.locator('.live-status-short').boundingBox())!.width).toBeGreaterThan(20);
  await expect(saved.locator('svg')).toBeHidden();
  const assign = page.getByRole('button', { name: 'Assign', exact: true });
  await expect(assign).toHaveText('Assign');
  await expect(assign.locator('svg')).toHaveCount(0);
  expect(Math.round((await assign.boundingBox())!.height)).toBeGreaterThanOrEqual(44);
  await expectNoHorizontalScroll(page);
  // It is a word without a box, and it answers the pointer and the keyboard, on a laptop too.
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 });
    await page.mouse.move(0, 400);
    await expect(assign).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await expect(assign).toHaveCSS('border-top-width', '0px');
    expect(Math.round((await assign.boundingBox())!.height)).toBeGreaterThanOrEqual(44);
    await assign.hover();
    await expect(assign).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  }
  await page.mouse.move(0, 400);
  await page.getByRole('button', { name: 'Type: Note' }).focus();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: /^Updated / })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(assign).toBeFocused();
  await expect(assign).toHaveCSS('outline-style', 'solid');
});

test('leaving the page takes this tab\'s cursor off it at once', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await placePageCursor(editor, 3);
  await expect.poll(() => mock.cursorSent).toMatchObject({ head: title.length + 3 });
  // Closing or reloading the tab ends in pagehide. The mock does not see a request made to outlive its tab.
  const last = page.waitForRequest((request) => request.url().endsWith('/presence') && request.postDataJSON().cursor === null);
  await page.evaluate(() => { window.dispatchEvent(new PageTransitionEvent('pagehide')); });
  await last;
  await placePageCursor(editor, 5);
  await expect.poll(() => mock.cursorSent).toMatchObject({ head: title.length + 5 });
  await page.getByRole('link', { name: 'Goals', exact: true }).click();
  await expect.poll(() => mock.cursorSent).toBeNull();
});

test('the cursor others see follows this tab\'s own typing once it is accepted', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await placePageCursor(editor, 0);
  await page.keyboard.type('Now: ');
  await expect.poll(() => mock.text).toBe(title + 'Now: ' + planBody);
  await expect.poll(() => mock.cursorSent).toEqual({ anchor: title.length + 5, head: title.length + 5, rev: mock.rev });
});

test('leaving with words the server does not have yet says they can be lost, and Cancel keeps them', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  mock.hold('client-1');
  await placePageCursor(editor, 0);
  await page.keyboard.type('Marzipan ');
  await page.getByRole('link', { name: 'Back to pages' }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText('Your last changes are not saved yet. If you leave now, you can lose them.');
  await expect(leave).not.toContainText('stays in this tab');
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  mock.release('client-1');
  await expect.poll(() => mock.text).toBe(title + 'Marzipan ' + planBody);
  await expectPageValue(editor, 'Marzipan ' + planBody);
  // The server has every word now, so the page can be left at once.
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await expect(editor).toHaveCount(0);
  await expect(leave).toHaveCount(0);
});

test('link refresh after a save that exceeds the five second wait', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.savesSoon = false;
  let saved!: () => void;
  mock.saving = new Promise(resolve => { saved = resolve; });
  const editor = await openPlan(page, mock);
  await page.route('**/pages/budget.md', route => route.fulfill({ json: { page: { file: 'budget.md', title: 'Budget', asset_id: 'A-7' }, content: '# Budget\n' } }));
  let reads = 0;
  await page.route('**/assets?linked_from=A-7', route => {
    reads++;
    return route.fulfill({ json: { assets: mock.disk.includes('Marzipan') ? [{ kind: 'page', asset_id: 'A-1', project: 'house-plan', file: 'plan.md', title: 'Renovation plan' }] : [] } });
  });
  await placePageCursor(editor, 0);
  await page.keyboard.type('Marzipan ');
  await expectAccepted(mock, title + 'Marzipan ' + planBody);
  const asked = page.waitForRequest(request => request.url().endsWith('/live/save'));
  await page.evaluate(() => { location.hash = '#notebook/house-plan/budget.md'; });
  await asked;
  await expect.poll(() => reads, { timeout: 10000 }).toBeGreaterThan(0);
  saved();
  await expect(page.getByRole('region', { name: 'Linked from' })).toContainText('Renovation plan');
});

test('a note just left is saved before the pages are listed and searched', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.savesSoon = false;
  let saved!: () => void;
  mock.saving = new Promise((resolve) => { saved = resolve; });
  const editor = await openPlan(page, mock);
  const listed: string[] = [];
  await page.route('**/notebooks/house-plan/pages', async (route) => {
    listed.push(mock.disk);
    await route.fallback();
  });
  await page.route('**/notebooks/search?*', (route) => {
    const found = mock.disk.includes(new URL(route.request().url()).searchParams.get('q')!);
    return route.fulfill({ json: { truncated: false, results: found ? [{ notebook: 'house-plan', notebook_title: 'House plan', file: 'plan.md', title: 'Renovation plan', snippet: '' }] : [] } });
  });
  await placePageCursor(editor, 0);
  await page.keyboard.type('Marzipan ');
  await expectAccepted(mock, title + 'Marzipan ' + planBody);
  const asked = page.waitForRequest((request) => request.url().endsWith('/live/save'));
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await expect(page.getByLabel('Page text')).toHaveCount(0);
  await page.keyboard.press('Control+k');
  await page.getByRole('combobox').fill('Marzipan');
  await asked;
  saved();
  await expect(page.getByRole('option', { name: /Renovation plan/ })).toBeVisible();
  expect(listed.length).toBeGreaterThan(0);
  expect(listed.filter((text) => !text.includes('Marzipan'))).toEqual([]);
});

test('a note just left is saved before This week reads its dated lines', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.savesSoon = false;
  let saved!: () => void;
  mock.saving = new Promise((resolve) => { saved = resolve; });
  const editor = await openPlan(page, mock);
  const read: string[] = [];
  await page.route('**/ui/api/v1/digest?*', (route) => {
    const skipped = new URL(route.request().url()).searchParams.get('notebooks') === 'skip';
    if (!skipped) read.push(mock.disk);
    const text = mock.disk.includes('Order the seeds') ? 'Order the seeds' : 'Buy tiles';
    return route.fulfill({ json: {
      truncated: false, timezone: 'UTC', notebooks_skipped: skipped || undefined,
      week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14', current_week_start: '2026-12-07',
      counts: { needs_attention: 0, in_progress: 0, waiting: 0, finished: 0 }, needs_attention: [], in_progress: [], waiting: [], finished: [],
      reminders: skipped ? undefined : [{ notebook: 'house-plan', notebook_title: 'House plan', page: 'plan.md', page_title: 'Renovation plan', line: 3, text, date: '2026-12-09' }],
    } });
  });
  await placePageCursor(editor, 0);
  await page.keyboard.type('Order the seeds ');
  await expectAccepted(mock, title + 'Order the seeds ' + planBody);
  const asked = page.waitForRequest((request) => request.url().endsWith('/live/save'));
  const first = page.waitForResponse((response) => response.url().includes('notebooks=skip'));
  await visitPage(page, 'This week');
  await asked;
  await first;
  // The rest of the week shows meanwhile. Its lines stay on their way until the note is saved.
  await expect(page.locator('#digest-coming-up').locator('..')).toHaveAttribute('aria-busy', 'true');
  await page.waitForTimeout(300);
  expect(read).toEqual([]);
  saved();
  await expect(page.getByText('Order the seeds', { exact: true })).toBeVisible();
  expect(read).toEqual([title + 'Order the seeds ' + planBody]);
});

test('when a note just left cannot be saved, the pages still load and its text is there when it is opened again', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.savesSoon = false;
  const editor = await openPlan(page, mock);
  let refused = 0;
  await page.route('**/live/save', (route) => {
    refused++;
    return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: 'The notebook could not be reached.' } } });
  });
  await placePageCursor(editor, 0);
  await page.keyboard.type('Marzipan ');
  await expectAccepted(mock, title + 'Marzipan ' + planBody);
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await page.getByRole('main').getByRole('link', { name: 'Renovation plan' }).click();
  await expectPageValue(editor, 'Marzipan ' + planBody);
  expect(refused).toBe(1);
  expect(mock.disk).toBe(planText);
});

test('when saving a note just left gets no answer, the pages load after five seconds', async ({ page }) => {
  await page.clock.install();
  const mock = new LiveMock(planText);
  mock.savesSoon = false;
  mock.saving = new Promise(() => undefined);
  const editor = await openPlan(page, mock);
  await placePageCursor(editor, 0);
  await page.keyboard.type('Marzipan ');
  await expectAccepted(mock, title + 'Marzipan ' + planBody);
  const asked = page.waitForRequest((request) => request.url().endsWith('/live/save'));
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await asked;
  const plan = page.getByRole('main').getByRole('link', { name: 'Renovation plan' });
  await page.clock.runFor(2000);
  await expect(plan).toHaveCount(0);
  await page.clock.runFor(3000);
  await expect(plan).toBeVisible();
  await plan.click();
  await expectPageValue(editor, 'Marzipan ' + planBody);
});

test('an agent at work shows with its activity, and its suggestions arrive when it finishes', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.delegate('working', 'Reading the page');
  await openPlan(page, mock);
  const agents = page.getByRole('list', { name: 'Agents at work' });
  await expect(agents).toContainText('Research agent');
  await expect(agents).toContainText('Reading the page');
  await faces(page).click();
  await expect(here(page).getByRole('img', { name: 'Reading the page' })).toBeVisible();
  await page.keyboard.press('Escape');
  mock.delegate('working', 'Writing suggestions');
  await expect(agents).toContainText('Writing suggestions');
  // No typing is shown for an agent: nothing in the text changes while it works.
  await expect(page.locator('.live-caret')).toHaveCount(0);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  mock.delegate('done');
  await expect(agents).toHaveCount(0);
  await expect(suggestionBar(page)).toContainText('1 suggestion from Research agent');
});

test('suggestions, presence and an agent at work pass axe in light and dark and fit a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday after the long weekend');
  mock.suggest(at('hall'), at('hall') + 'hall'.length, 'hallway');
  // A long name at the end of a line would run past the screen's edge, so its label turns to the caret's left.
  mock.join('c-ben-1', { id: 'u-ben', name: 'Benedict Montgomery-Long', kind: 'person' }, { anchor: planText.length - 1, head: planText.length - 1 });
  mock.join('c-cy-1', { id: 'u-cy', name: 'Cy Long-Name', kind: 'person' }, { anchor: at('Buy'), head: at('Buy') + 3 });
  mock.join('c-di-1', { id: 'u-di', name: 'Di', kind: 'person' });
  mock.delegate('working', 'Reading the page');
  const editor = await openPlan(page, mock);
  await expect(page.locator('.live-caret')).toHaveCount(2);
  // Ben edits inside the second suggestion, which is now outdated and tagged.
  mock.remote([at('hall') + 2, [0, 'X'], planText.length - at('hall') - 2]);
  await expect(page.locator('.markdown-editor .live-suggest-tag')).toBeVisible();
  await placePageCursor(editor, at('Monday') - title.length + 2);
  await expect(offer(page)).toBeVisible();
  await expectNoHorizontalScroll(page);
  for (const colorScheme of ['light', 'dark'] as const) {
    // Reduced motion ends the buttons' colour transitions at once, so axe measures the new scheme's colours. The
    // pointer on a caret's flag shows its name, so axe checks the name too.
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    await page.locator('.live-caret-flag').first().hover({ force: true });
    await expect(page.locator('.live-caret-name').first()).toBeVisible();
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations.map((violation) => violation.id)).toEqual([]);
  }
  // The popover stays inside the screen.
  const box = (await offer(page).boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
});

test('Drop all drops the outdated suggestions too, one at a time after the batch', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  mock.suggest(at('hall'), at('hall') + 'hall'.length, 'hallway');
  const editor = await openPlan(page, mock);
  mock.remote([at('Monday') + 3, [0, 'X'], planText.length - at('Monday') - 3]);
  await expect(suggestionBar(page)).toContainText('2 suggestions from Research agent · 1 outdated');
  await suggestionBar(page).getByRole('button', { name: 'Drop all' }).click();
  await expect(suggestionBar(page)).toHaveCount(0);
  await expectPageValue(editor, 'Buy tiles on MonXday.\nPaint the hall.');
  // The batch skips the outdated one, as the server does, so it is dropped on its own.
  expect(mock.decisions.map((decision) => [decision.path, decision.body.ids])).toEqual([['drop-all', ['s-1', 's-2']], ['s-1/drop', undefined]]);
  expect(mock.suggestions.map((suggestion) => suggestion.status)).toEqual(['dropped', 'dropped']);
  expect(mock.refused).toEqual([]);
});

test('a keep that fails on the network is retried with the same Idempotency-Key', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  const editor = await openPlan(page, mock);
  mock.failDecisions = 1;
  await suggestionBar(page).getByRole('button', { name: 'Keep all' }).click();
  await expectPageValue(editor, 'Buy tiles on Tuesday.\nPaint the hall.');
  expect(mock.decisions).toHaveLength(2);
  expect(mock.decisions[1].key).toBe(mock.decisions[0].key);
  expect(mock.decisions[1].body).toEqual(mock.decisions[0].body);
  expect(mock.text).toBe(title + 'Buy tiles on Tuesday.\nPaint the hall.');
});

test('Escape from a suggestion\'s popover closes it and puts the caret back in the text', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.suggest(at('hall'), at('hall'), 'white ');
  const editor = await openPlan(page, mock);
  await placePageCursor(editor, 'Buy tiles on Monday.\nPaint the '.length);
  await expect(offer(page)).toBeVisible();
  await page.keyboard.press('Tab');
  await expect(offer(page).getByRole('button', { name: 'Keep', exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(editor).toBeFocused();
  await expect(offer(page)).toHaveCount(0);
  // The caret still on the suggestion does not offer it again until it leaves and comes back.
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('ArrowRight');
  await expect(offer(page)).toBeVisible();
  expect(mock.decisions).toEqual([]);
});

test('a person who can only read sees suggestions without Keep or Drop', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.canEdit = false;
  mock.suggest(at('Monday'), at('Monday') + 'Monday'.length, 'Tuesday');
  await openPlan(page, mock);
  await expect(page.locator('.live-suggest-insert')).toHaveText('Tuesday');
  await expect(suggestionBar(page)).toContainText('1 suggestion from Research agent');
  await expect(suggestionBar(page).getByRole('button', { name: 'Next suggestion' })).toBeVisible();
  await suggestionBar(page).getByRole('button', { name: 'Next suggestion' }).click();
  await expect(offer(page)).toHaveAccessibleName('Suggested by Research agent: replace “Monday” with “Tuesday”');
  await expect(page.getByRole('button', { name: /^(Keep|Drop)/ })).toHaveCount(0);
  expect(mock.decisions).toEqual([]);
});

test('after the server forgets this tab, the new client announces the cursor without a move', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await placePageCursor(editor, 3);
  await expect.poll(() => mock.presenceFrom).toContain('client-1');
  mock.drop();
  await expect.poll(() => mock.openCount).toBe(2);
  await expect.poll(() => mock.presenceFrom).toContain('client-2');
  await expect(editor).toBeFocused();
});

test('someone who left while the connection was down is gone after it comes back', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.join('c-ben-1', { id: 'u-ben', name: 'Ben', kind: 'person' }, { anchor: at('Paint'), head: at('Paint') });
  await openPlan(page, mock);
  await expect(page.locator('.live-caret')).toHaveCount(1);
  mock.offline = true;
  await expect(status(page)).toHaveText('Offline');
  // No participant.leave reaches this tab; after reconnecting, the server no longer names Ben.
  mock.leave('c-ben-1');
  mock.offline = false;
  await expect(status(page)).toHaveText('Saved');
  await expect(page.locator('.live-caret')).toHaveCount(0);
  await expect(faces(page)).toHaveCount(0);
});

// Telling an agent what to do: highlight text, type the instruction in the field under it, press Enter. The agent is
// named with @ in the instruction; the work is followed in the agent area until its suggestions arrive.
const field = (page: Page) => page.getByRole('textbox', { name: 'Tell an agent what to do with the selected text' });
const atWork = (page: Page) => page.getByRole('list', { name: 'Agents at work' });
const results = (page: Page) => page.getByRole('list', { name: 'Agent results' });
const sessionAgents = [{ name: 'claude', label: 'Claude Code', ready: true }, { name: 'codex', label: 'Codex', ready: true }];

// axeClean checks the page with axe in light and dark.
async function axeClean(page: Page) {
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    // Wait for a frame in the new scheme, so no text is still drawn in the old one.
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const found = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(found.violations.map((violation) => [violation.id, violation.nodes.map((node) => `${node.target.join(' ')}: ${node.failureSummary}`)])).toEqual([]);
  }
}

// withAgents adds configured agents to the session, as a server with two agents answers it.
async function withAgents(page: Page) {
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...(await response.json()), agents: sessionAgents, execution_ready: true } });
    });
  }
}

// instruct selects words and sends an instruction about them from the field that settles under them.
async function instruct(page: Page, editor: Locator, words: string, instruction: string) {
  await selectPageText(editor, words);
  await expect(field(page)).toBeVisible();
  await field(page).fill(instruction);
  await field(page).press('Enter');
}

test('highlighting text and telling an agent what to do sends suggestions work and follows it to its suggestions', async ({ page }) => {
  await withAgents(page);
  const mock = new LiveMock(planText);
  mock.agentLabels = { codex: 'Codex' };
  mock.edits = [{ find: 'Monday', insert: 'Tuesday' }];
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'Monday');
  // The field settles under the selection without taking focus, and Tab from the text reaches it.
  await expect(field(page)).toHaveAttribute('placeholder', 'Tell an agent what to do…');
  await expect(editor).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(field(page)).toBeFocused();
  // @ names the agent, picked from the configured agents, and shows it as a chip.
  await page.keyboard.type('@co');
  const list = page.getByRole('listbox', { name: 'Agents' });
  await expect(list.getByRole('option')).toHaveText(['Codex']);
  await page.keyboard.press('Enter');
  await expect(list).toHaveCount(0);
  await expect(page.locator('.live-instruct-chip')).toHaveText('To @Codex');
  await expect(field(page)).toHaveValue('');
  // Backspace at the start takes the agent off again; picking it once more puts it back.
  await page.keyboard.press('Backspace');
  await expect(page.locator('.live-instruct-chip')).toHaveCount(0);
  await page.keyboard.type('@Co');
  await page.keyboard.press('Tab');
  await expect(field(page)).toHaveAccessibleDescription('To @Codex');
  await page.keyboard.type('Move this to Tuesday.');
  await page.keyboard.press('Enter');
  await expect(field(page)).toHaveCount(0);
  await expect(editor).toBeFocused();
  expect(mock.delegated).toHaveLength(1);
  const [sent] = mock.delegated;
  expect(sent.key).toMatch(/^[A-Za-z0-9_-]{1,128}$/);
  expect(sent.csrf).toBeTruthy();
  expect(sent.body).toEqual({ page: 'plan.md', target: { kind: 'selection', from: at('Monday'), to: at('Monday') + 'Monday'.length, rev: 0, quote: 'Monday' }, agent: 'codex', instruction: 'Move this to Tuesday.', result: 'suggestions' });
  // The selection is left as it was.
  expect(await selectedPageText(editor)).toBe('Monday');
  // The suggestion bar says what came back once, with the reply note under it; there is no separate result line.
  await expect(suggestionBar(page)).toContainText('1 suggestion from Codex');
  await expect(suggestionBar(page).getByRole('textbox', { name: 'Describe the change for Codex' })).toBeVisible();
  await expect(atWork(page)).toHaveCount(0);
  await expect(results(page)).toHaveCount(0);
  await expect(page.locator('.live-agent-area')).toHaveCount(0);
  await suggestionBar(page).getByRole('button', { name: 'Review one' }).click();
  await expect(offer(page)).toHaveAccessibleName('Suggested by Codex (agent): replace “Monday” with “Tuesday”');
  await expectPageValue(editor, planBody);
});

// Words typed straight after the shortcut, or a change that arrived in between, used to land on the selected text.
test('Ctrl+Shift+Enter is in the field before the next key, so quick typing never replaces the selected text', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'Paint the hall.');
  const focused = await editor.evaluate((node) => {
    node.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, ctrlKey: true, shiftKey: true, bubbles: true, cancelable: true }));
    return document.activeElement?.id;
  });
  expect(focused).toBe('live-instruct');
  await page.keyboard.type('Say which colour.');
  await expect(field(page)).toHaveValue('Say which colour.');
  await expectPageValue(editor, planBody);
});

for (const [size, viewport] of [['a laptop', { width: 1280, height: 720 }], ['a phone', { width: 390, height: 844 }]] as const) test(`a selection that ends far below the screen still takes the instruction, on ${size}`, async ({ page }) => {
  await page.setViewportSize(viewport);
  const long = Array.from({ length: 400 }, (_, i) => `Line ${i + 1} of the plan.`).join('\n\n');
  const mock = new LiveMock(title + long);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page, true, long);
  await selectPageText(editor, [0, long.length]);
  await page.keyboard.press('Control+Shift+Enter');
  await page.keyboard.type('Make it shorter.');
  await expect(field(page)).toBeFocused();
  await expect(field(page)).toHaveValue('Make it shorter.');
  await expect(field(page)).toBeInViewport();
  await page.keyboard.press('Enter');
  await expect.poll(() => mock.delegated.length).toBe(1);
  expect(mock.delegated[0].body.target).toMatchObject({ kind: 'selection', to: (title + long).length });
  await expectPageValue(editor, long);
});

test('a claim names the working agent and its suggestions', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.run = 'hold';
  const editor = await openPlan(page, mock);
  await expect(page.getByRole('button', { name: 'Assign', exact: true })).toHaveText('Assign');
  await expect(page.locator('.page-agent svg')).toHaveCount(0);
  await instruct(page, editor, 'Monday', 'Change the day.');
  await expect(atWork(page)).toContainText('Any agent');
  mock.delegationOf('d-1')!.agent = { id: 'codex', kind: 'agent', name: 'Codex' };
  mock.delegate('working', 'Making the change');
  await expect(atWork(page)).toContainText('Codex');
  const face = editor.locator('.writing-agent [data-kind="agent"]');
  await expect(face).toHaveAccessibleName('Codex');
  await expect(editor.locator('.cm-line').filter({ has: page.locator('.writing-agent') })).toContainText('Monday');
  mock.finish('d-1', [{ find: 'Monday', insert: 'Tuesday' }]);
  await expect(face).toHaveCount(0);
  await expect(editor.locator('.live-suggest-chip [data-kind="agent"]')).toBeVisible();
  await expect(suggestionBar(page)).toContainText('1 suggestion from Codex');
});

test('without @ the automatic agent takes the instruction; Ctrl+Shift+Enter moves into the field and Escape leaves the selection', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'Paint the hall.');
  await page.keyboard.press('Control+Shift+Enter');
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('Say which colour.');
  await page.keyboard.press('Escape');
  await expect(field(page)).toHaveCount(0);
  await expect(editor).toBeFocused();
  expect(await selectedPageText(editor)).toBe('Paint the hall.');
  // Clicking away dismisses it too; a new selection brings it back with the draft.
  await selectPageText(editor, 'hall');
  await expect(field(page)).toHaveValue('Say which colour.');
  await page.getByRole('heading', { name: 'Renovation plan', level: 1 }).click();
  await expect(field(page)).toHaveCount(0);
  await placePageCursor(editor, 0);
  await selectPageText(editor, 'hall');
  await field(page).press('Enter');
  await expect.poll(() => mock.delegated.map((request) => [request.body.agent, request.body.instruction, request.body.target])).toEqual([['automatic', 'Say which colour.', { kind: 'selection', from: at('hall'), to: at('hall') + 4, rev: 0, quote: 'hall' }]]);
  await expect(results(page)).toContainText('Any agent');
});

test('the field refuses an empty or over-long instruction and says plainly why the server refused one', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'Monday');
  await field(page).press('Enter');
  await expect(page.locator('.live-instruct')).toContainText('Say what the agent should do.');
  await field(page).fill('x'.repeat(4097));
  await expect(page.locator('.live-instruct')).toContainText('4,097 / 4,096 bytes');
  await expect(page.getByRole('button', { name: 'Send to the agent' })).toBeDisabled();
  // The limit is in bytes: 1,366 euro signs are 4,098 bytes in fewer than 4,096 characters.
  await field(page).fill('€'.repeat(1366));
  await expect(page.locator('.live-instruct')).toContainText('4,098 / 4,096 bytes');
  await expect(page.getByRole('button', { name: 'Send to the agent' })).toBeDisabled();
  await field(page).fill('Move this to Tuesday.');
  await expect(page.locator('.live-instruct')).not.toContainText('bytes');
  mock.executionReady = false;
  await field(page).press('Enter');
  await expect(page.locator('.live-instruct')).toContainText("Agents can't start yet. Finish agent setup, then try again.");
  // Someone changes the selected words before the request is sent.
  mock.executionReady = true;
  mock.remote([at('Monday') + 3, [0, 'X'], planText.length - at('Monday') - 3]);
  await expectPageValue(editor, 'Buy tiles on MonXday.\nPaint the hall.');
  await expect(field(page)).toBeFocused();
  // The selection follows the change, so the request carries the text as it is now. A change that arrives at the
  // server after the request was sent still refuses it.
  await page.route('**/delegations', (route) => route.fulfill({ status: 409, json: { error: { code: 'target_changed', message: 'The target changed.' } } }), { times: 1 });
  await field(page).press('Enter');
  await expect(page.locator('.live-instruct')).toContainText('The text changed; select it again.');
  await expect(atWork(page)).toHaveCount(0);
  // A request whose answer is lost on the network is sent again with the same key, and starts the work once.
  await page.keyboard.press('Escape');
  mock.run = 'hold';
  mock.failDelegations = 1;
  await instruct(page, editor, 'tiles', 'Say which tiles.');
  await expect(atWork(page)).toContainText('Any agent');
  const retried = mock.delegated.slice(-2);
  expect(retried[1].key).toBe(retried[0].key);
  expect(retried[1].body).toEqual(retried[0].body);
  expect(mock.delegationOf('d-1')?.instruction).toBe('Say which tiles.');
});

test('the person who asked can cancel an agent\'s work, and a cancel after it ended is quiet', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.run = 'hold';
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'hall');
  await field(page).fill('Say which colour.');
  await axeClean(page);
  await field(page).press('Enter');
  await expect(atWork(page)).toContainText('Making the change on “hall”');
  await axeClean(page);
  await atWork(page).getByRole('button', { name: "Cancel Any agent's work" }).click();
  await expect(atWork(page)).toHaveCount(0);
  await expect(results(page)).toContainText('Cancelled');
  expect(mock.cancels).toEqual(['d-1']);
  await results(page).getByRole('button', { name: "Dismiss Any agent's result" }).click();
  await expect(results(page)).toHaveCount(0);
  // A second request ends while its Cancel is on its way: the server answers delegation_finished, and the page shows
  // the outcome without an error.
  await instruct(page, editor, 'tiles', 'Say which tiles.');
  await expect(atWork(page)).toContainText('Making the change');
  await page.route('**/delegations/d-2/cancel', async (route) => {
    mock.finish('d-2', []);
    await route.fulfill({ status: 409, json: { error: { code: 'delegation_finished', message: 'This delegation has already ended.' } } });
  });
  await atWork(page).getByRole('button', { name: "Cancel Any agent's work" }).click();
  await expect(results(page)).toContainText('No changes.');
  await expect(page.locator('.live-agent-area [data-message="error"]')).toHaveCount(0);
});

test('a reply note on a finished delegation goes back to the same agent about the same text', async ({ page }) => {
  await withAgents(page);
  const mock = new LiveMock(planText);
  mock.agentLabels = { codex: 'Codex' };
  mock.edits = [{ find: 'Monday', insert: 'Tuesday' }];
  const editor = await openPlan(page, mock);
  await instruct(page, editor, 'Monday', '@codex Move this to Tuesday.');
  await expect(suggestionBar(page)).toContainText('1 suggestion from Codex');
  expect(mock.delegated[0].body.agent).toBe('codex');
  expect(mock.delegated[0].body.instruction).toBe('Move this to Tuesday.');
  const reply = suggestionBar(page).getByRole('textbox', { name: 'Describe the change for Codex' });
  await expect(reply).toHaveAttribute('placeholder', 'Describe the change');
  await expect(suggestionBar(page).locator('.live-instruct-chip')).toHaveText('To @Codex');
  await reply.fill('Wednesday, not Tuesday.');
  await reply.press('Enter');
  await expect.poll(() => mock.delegated.length).toBe(2);
  expect(mock.delegated[1].body).toEqual({ ...mock.delegated[0].body, instruction: 'Wednesday, not Tuesday.', parent_id: 'd-1' });
  expect(mock.delegated[1].key).not.toBe(mock.delegated[0].key);
  await expect(suggestionBar(page)).toContainText('2 suggestions from Codex');
  // The answered note goes; the new work's own reply field takes its place.
  await expect(reply).toHaveCount(1);
  await expect(reply).toHaveValue('');
});

test('a person who can only read is not offered the field, Cancel or a reply', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.canEdit = false;
  mock.delegate('working', 'Reading the page');
  const editor = await openPlan(page, mock);
  await expect(atWork(page)).toContainText('Reading the page');
  await selectPageText(editor, 'Monday');
  await page.keyboard.press('Control+Shift+Enter');
  await page.waitForTimeout(400);
  await expect(field(page)).toHaveCount(0);
  await expect(atWork(page).getByRole('button')).toHaveCount(0);
  mock.delegate('done');
  await expect(results(page)).toBeVisible();
  await expect(results(page).getByRole('textbox')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Assign this to an agent' })).toHaveCount(0);
  expect(mock.delegated).toEqual([]);
});

test('on a phone the field docks at the bottom; it, an agent at work and its outcome pass axe in light and dark', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = new LiveMock(planText);
  mock.run = 'hold';
  const editor = await openPlan(page, mock);
  await selectPageText(editor, 'Monday');
  await expect(page.locator('.live-instruct')).toHaveClass(/is-dock/);
  const dock = (await page.locator('.live-instruct').boundingBox())!;
  expect(dock.x).toBe(0);
  expect(dock.width).toBe(390);
  expect(Math.round(dock.y + dock.height)).toBe(844);
  const send = (await page.getByRole('button', { name: 'Send to the agent' }).boundingBox())!;
  expect(Math.min(send.width, send.height)).toBeGreaterThanOrEqual(44);
  await field(page).fill('Move this to Tuesday.');
  await expectNoHorizontalScroll(page);
  await axeClean(page);
  await field(page).press('Enter');
  await expect(field(page)).toHaveCount(0);
  await expect(atWork(page)).toContainText('Making the change');
  await expectNoHorizontalScroll(page);
  await axeClean(page);
  mock.finish('d-1', [{ find: 'Monday', insert: 'Tuesday' }]);
  await expect(suggestionBar(page)).toContainText('1 suggestion from Any agent');
  // The chip stays small enough for its line of text.
  const chip = (await page.locator('.live-suggest-chip').boundingBox())!;
  expect(Math.max(chip.width, chip.height)).toBeLessThanOrEqual(24.5);
  // The reply's Send and Dismiss are 44 px targets on a phone.
  for (const button of [suggestionBar(page).getByRole('button', { name: 'Send to the agent' }), suggestionBar(page).getByRole('button', { name: "Dismiss Any agent's result" })]) {
    const box = (await button.boundingBox())!;
    expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
  }
  await expectNoHorizontalScroll(page);
  await axeClean(page);
});

// CoordsView is the part of the editor's view that says where a position is drawn.
type CoordsView = { coordsAtPos(pos: number): { left: number; top: number; bottom: number } | null };
const coordsAt = (editor: Locator, pos: number) =>
  editor.evaluate((node, at) => (node as HTMLElement & { cmTile: { root: { view: CoordsView } } }).cmTile.root.view.coordsAtPos(at)!, pos);

test('the field sits under the selection where it starts, moves the next line down, and grows as a long instruction wraps', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  const next = page.locator('.cm-line', { hasText: 'Paint the hall.' });
  const nextBefore = (await next.boundingBox())!;
  await selectPageText(editor, 'Monday');
  await expect(field(page)).toBeVisible();
  const start = await coordsAt(editor, planBody.indexOf('Monday'));
  const box = page.locator('.live-instruct');
  const shown = (await box.boundingBox())!;
  expect(Math.abs(shown.x - start.left)).toBeLessThanOrEqual(1);
  expect(shown.y).toBeGreaterThanOrEqual(start.bottom);
  // The text below is moved down, never covered.
  await expect.poll(async () => (await next.boundingBox())!.y).toBeGreaterThanOrEqual(shown.y + shown.height);
  expect((await next.boundingBox())!.y).toBeGreaterThan(nextBefore.y);
  // A long instruction wraps: the field grows, its start stays in view, and the next line moves further down.
  const oneLine = shown.height;
  await field(page).fill('Find two plumbers who are free next week, ask each for a quote, and add their hourly rates here.');
  await expect.poll(async () => (await box.boundingBox())!.height).toBeGreaterThan(oneLine + 10);
  expect(await field(page).evaluate((node) => node.scrollTop)).toBe(0);
  const grown = (await box.boundingBox())!;
  await expect.poll(async () => (await next.boundingBox())!.y).toBeGreaterThanOrEqual(grown.y + grown.height);
  // It stops growing at four lines and scrolls after that.
  await field(page).fill('word '.repeat(200));
  await expect.poll(() => field(page).evaluate((node) => getComputedStyle(node).overflowY)).toBe('auto');
  const most = (await box.boundingBox())!.height;
  expect(most).toBeLessThan(oneLine * 4);
  // Shift+Enter starts a new line; Enter sends.
  await field(page).fill('Two plumbers.');
  await field(page).press('Shift+Enter');
  await page.keyboard.type('With rates.');
  await field(page).press('Enter');
  await expect(field(page)).toHaveCount(0);
  expect(mock.delegated.map((request) => request.body.instruction)).toEqual(['Two plumbers.\nWith rates.']);
  // The room under the text goes with the field.
  await expect(page.locator('.live-instruct-gap')).toHaveCount(0);
});

test('on a live page the field is the only hand-off for selected text, and Assign stays', async ({ page }) => {
  await page.addInitScript(() => {
    const record: string[] = [];
    (window as unknown as { said: string[] }).said = record;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) if (region.textContent) record.push(region.textContent);
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
  await withAgents(page);
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  await expect(page.getByRole('button', { name: 'Assign', exact: true })).toBeVisible();
  // Selecting text never announces a hand-off button that a live page does not have.
  await selectPageText(editor, 'Paint the hall');
  await expect(field(page)).toBeVisible();
  await page.waitForTimeout(800);
  expect(await page.evaluate(() => (window as unknown as { said: string[] }).said.join(' '))).not.toContain('Assign this to an agent');
  // A selection in Preview offers no hand-off either.
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await page.locator('.page-body p').first().evaluate((paragraph) => {
    const range = document.createRange();
    range.selectNodeContents(paragraph);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
  });
  await page.waitForTimeout(400);
  await expect(page.getByRole('region', { name: 'Selected text' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Assign this to an agent' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Assign', exact: true })).toBeVisible();
  expect(mock.delegated).toEqual([]);
});

test('text this tab typed that the server has not accepted yet is never sent as an empty target', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  mock.hold('client-1');
  await placePageCursor(editor);
  await page.keyboard.type(' Soon');
  await selectPageText(editor, ' Soon');
  await page.keyboard.press('Control+Shift+Enter');
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('Say when.');
  await page.keyboard.press('Enter');
  await expect(page.locator('.live-instruct')).toContainText('Select the text again.');
  expect(mock.delegated).toEqual([]);
  mock.release('client-1');
});

test('a pointer press whose end the page never hears does not stop a keyboard selection from showing the field', async ({ page }) => {
  const mock = new LiveMock(planText);
  const editor = await openPlan(page, mock);
  // The window loses focus mid-press.
  await page.locator('.page-editor').dispatchEvent('pointerdown');
  await page.evaluate(() => window.dispatchEvent(new Event('blur')));
  await selectPageText(editor, 'Monday');
  await expect(field(page)).toBeVisible();
  await placePageCursor(editor, 0);
  await expect(field(page)).toHaveCount(0);
  // Escape forgets a lost press too.
  await page.locator('.page-editor').dispatchEvent('pointerdown');
  await page.keyboard.press('Escape');
  await selectPageText(editor, 'hall');
  await expect(field(page)).toBeVisible();
});

// A note that is renamed or removed while it is open (#981). The mock keeps the note's text and epoch under its new
// name, as the server does.
const gone = (page: Page) => page.getByRole('region', { name: 'Note not here any more' });
const goneWords = 'This note was renamed or removed. Copy your text to keep it.';

async function openMoving(page: Page, mock: LiveMock, assetID: string | undefined = 'A-7') {
  mock.assetID = assetID;
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  return editor;
}

// liveCalls counts the calls to the note's live routes from now on.
function liveCalls(page: Page) {
  const calls: string[] = [];
  page.on('request', (request) => { if (new URL(request.url()).pathname.includes('/live')) calls.push(`${request.method()} ${request.url()}`); });
  return calls;
}

test('a removed note says so, keeps the text not sent, and stops asking the server', async ({ page }) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await page.keyboard.type(' and');
  await expect.poll(() => mock.text).toBe(pageText + ' and');
  mock.hold('client-1');
  await page.keyboard.type(' grout');
  mock.remove();
  mock.release('client-1');
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(editor, body + ' and grout');
  await expect(status(page)).toHaveText('Not sent');
  await expect(page.getByRole('alert')).toContainText(goneWords);
  const calls = liveCalls(page);
  // Typing more is not possible, so no more text can be lost.
  await editor.press('End');
  await page.keyboard.type('!');
  await expectPageValue(editor, body + ' and grout');
  await expect(gone(page).getByRole('button')).toHaveText(['Copy']);
  await gone(page).getByRole('button', { name: 'Copy', exact: true }).click();
  await expect(gone(page)).toContainText('Copied');
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(pageText + ' and grout');
  await page.waitForTimeout(3_000);
  expect(calls).toEqual([]);
  // Leaving still warns, because these words are only in this tab.
  await page.getByRole('link', { name: 'Back to pages' }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expectPageValue(editor, body + ' and grout');
  expect(calls).toEqual([]);
});

test('a note removed while nobody types says so, and can be left at once', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await expect(status(page)).toHaveText('Saved');
  mock.remove();
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(editor, body);
  await expect(status(page)).toHaveCount(0);
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await expect(editor).toHaveCount(0);
});

test('a note removed while this tab was offline keeps the waiting text', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await typeOffline(page, mock, ' and grout');
  mock.remove();
  mock.offline = false;
  await expect(gone(page)).toContainText(goneWords);
  await expect(gate(page)).toHaveCount(0);
  await expectPageValue(editor, body + ' and grout');
  await expect(page.locator('.live-waiting-text')).toHaveText(' and grout');
});

test('a comment half written when the note is removed can still be copied', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await selectPageText(editor, 'tiles');
  await page.getByRole('group', { name: 'Formatting' }).getByRole('button', { name: 'Comment', exact: true }).click();
  const field = page.getByRole('group', { name: 'New comment', exact: true }).getByRole('textbox', { name: 'Comment', exact: true });
  await field.fill('Which colour?');
  mock.remove();
  await expect(gone(page)).toContainText(goneWords);
  await expect(field).toHaveValue('Which colour?');
  await expect(page.getByText('You can no longer comment here.', { exact: true })).toBeVisible();
});

test('a note that the server cannot identify is not opened live', async ({ page }) => {
  const mock = new LiveMock(pageText);
  mock.identity = '';
  await routeNotebook(page, mock);
  await placePageCursor(await openNotebookPage(page));
  await page.keyboard.type('!');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
  await page.waitForTimeout(1_000);
  expect(mock.openCount).toBe(1);
  expect(mock.posts).toEqual([]);
});

test('a renamed note goes on under its new name, with the text typed meanwhile', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await page.keyboard.type(' and');
  await expect.poll(() => mock.text).toBe(pageText + ' and');
  mock.hold('client-1');
  await page.keyboard.type(' grout');
  mock.rename('kitchen plan.md');
  // The step sent to the old name is refused there, so it goes to the new one without a question.
  mock.release('client-1');
  await expect.poll(() => new URL(page.url()).hash).toBe('#notebook/house-plan/kitchen%20plan.md');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
  // The editor is the same one: focus, caret and undo go on.
  await editor.focus();
  await page.keyboard.type('!');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout!');
  await expect(gone(page)).toHaveCount(0);
  await expect(gate(page)).toHaveCount(0);
  // The address is the new one, so a reload opens the same note.
  await page.reload();
  await expectPageValue(page.getByLabel('Page text'), body + ' and grout!');
});

test('a renamed note waits for a slow answer to the change on its way', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  mock.hold('client-1');
  await page.keyboard.type(' and grout');
  await expect(status(page)).toHaveText('Sending…');
  mock.rename('kitchen.md');
  // Longer than the first pauses before the note is opened again.
  await page.waitForTimeout(1_500);
  expect(mock.openCount).toBe(1);
  mock.release('client-1');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
  await expect(gate(page)).toHaveCount(0);
});

test('a cursor refused under the old name does not ask about the change on its way', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  let answerCursor = () => {};
  mock.placing = new Promise((resolve) => { answerCursor = resolve; });
  mock.hold('client-1');
  const cursor = page.waitForRequest((request) => request.url().endsWith('/presence'));
  await page.keyboard.type(' and grout');
  await cursor;
  const refused = page.waitForResponse((response) => response.url().endsWith('/presence') && response.status() === 404);
  mock.rename('kitchen.md');
  answerCursor();
  await refused;
  await page.waitForTimeout(1_500);
  expect(mock.openCount).toBe(1);
  mock.release('client-1');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
  await expect(gate(page)).toHaveCount(0);
});

test('typing in a note renamed before the change was sent needs no Send', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  mock.file = 'kitchen.md';
  await page.keyboard.type(' and grout');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
  await expect(gate(page)).toHaveCount(0);
  await page.keyboard.press('Control+z');
  await expect.poll(() => mock.text).toBe(pageText);
});

test('text that waited while offline still waits for Send after a rename', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  await typeOffline(page, mock, ' and grout');
  mock.rename('kitchen.md');
  mock.offline = false;
  await expect(gate(page)).toBeVisible();
  expect(mock.text).toBe(pageText);
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expect(status(page)).toHaveText('Saved');
});

test('another note that took the old name never gets this text', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  const other = new LiveMock('# Another note\n\nIts own words');
  other.assetID = 'A-8';
  other.epoch = 'epoch-9';
  mock.file = 'kitchen.md';
  await other.attach(page, 'house-plan', 'plan.md');
  mock.rename('kitchen.md');
  await page.keyboard.type(' and grout');
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  await expectPageValue(editor, body + ' and grout');
  // The first note is removed too. This tab then stops, and does not go on in the other note.
  mock.hold('client-2');
  await page.keyboard.type('!');
  mock.remove();
  mock.release('client-2');
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(editor, body + ' and grout!');
  expect(other.text).toBe('# Another note\n\nIts own words');
  // A change sent before this tab knew of the rename is refused there, because that note does not know this tab.
  expect(other.rev).toBe(0);
});

test('a note whose old name another note took while it was removed stays out of that note', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  const other = new LiveMock('# Another note\n\nIts own words');
  other.assetID = 'A-8';
  other.epoch = 'epoch-9';
  await typeOffline(page, mock, ' and grout');
  await other.attach(page, 'house-plan', 'plan.md');
  mock.remove();
  mock.offline = false;
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(editor, body + ' and grout');
  expect(other.posts).toEqual([]);
});

test('a change that may have landed before a rename waits for Send', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  mock.hold('client-1');
  await page.keyboard.type('!');
  await expect.poll(() => mock.posts.length).toBe(1);
  mock.rename('kitchen.md');
  // The answer never comes, so the page asks once it was offline for ten seconds.
  await expect(gate(page)).toBeVisible({ timeout: 13_000 });
  expect(mock.text).toBe(pageText);
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => mock.text).toBe(pageText + '!');
  mock.release('client-1');
  await expect(status(page)).toHaveText('Saved');
  expect(mock.text).toBe(pageText + '!');
});

// A server with memory storage gives its asset IDs anew after a restart, so this note's old ID can be another note's.
test('after a restart that gives other asset IDs, no other note gets this text', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  const other = new LiveMock('# Another note\n\nIts own words');
  other.assetID = 'A-7';
  other.epoch = 'epoch-9';
  await other.attach(page, 'house-plan', 'other.md');
  await typeOffline(page, mock, '!');
  mock.assetID = 'A-3';
  mock.identity = 'another note';
  mock.restart();
  mock.offline = false;
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(editor, body + '!');
  expect(new URL(page.url()).hash).toBe('#notebook/house-plan/plan.md');
  // The only step was sent while offline and did not arrive.
  expect(mock.text).toBe(pageText);
  expect(other.posts).toEqual([]);
});

test('another note with the same text at the old name never gets this text', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  const other = new LiveMock(pageText);
  other.assetID = 'A-8';
  other.epoch = 'epoch-9';
  await other.attach(page, 'house-plan', 'plan.md');
  mock.rename('kitchen.md');
  await expect.poll(() => mock.openCount).toBe(2);
  await page.keyboard.type('!');
  await expect.poll(() => mock.text).toBe(pageText + '!');
  expect(new URL(page.url()).hash).toBe('#notebook/house-plan/kitchen.md');
  expect(other.posts).toEqual([]);
});

test('text typed while a renamed note cannot be opened waits for Send', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  mock.busy = 1_000;
  mock.file = 'kitchen.md';
  await page.keyboard.type(' and');
  await expect.poll(() => mock.busy).toBeLessThan(1_000);
  await page.keyboard.type(' grout');
  await expectPageValue(editor, body + ' and grout');
  mock.busy = 0;
  await expect(gate(page)).toBeVisible();
  expect(mock.text).toBe(pageText);
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => mock.text).toBe(pageText + ' and grout');
});

test('a note renamed and named back has its first address again', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await openMoving(page, mock);
  const hash = () => new URL(page.url()).hash;
  mock.rename('kitchen.md');
  await expect.poll(hash).toBe('#notebook/house-plan/kitchen.md');
  mock.rename('plan.md');
  await expect.poll(hash).toBe('#notebook/house-plan/plan.md');
  await page.keyboard.type('!');
  await expect.poll(() => mock.text).toBe(pageText + '!');
});

for (const [answer, busyAs, busy] of [['503', 503, 3], ['one 404', 404, 1]] as const) {
  test(`a server that answers ${answer} for a moment is asked again, and the note goes on`, async ({ page }) => {
    const mock = new LiveMock(pageText);
    await openMoving(page, mock);
    mock.busyAs = busyAs;
    mock.busy = busy;
    mock.drop();
    await expect.poll(() => mock.openCount, { timeout: 15_000 }).toBe(2);
    await expect(status(page)).toHaveText('Saved');
    await expect(gone(page)).toHaveCount(0);
    await page.keyboard.type('!');
    await expect.poll(() => mock.text).toBe(pageText + '!');
  });
}

// Two notes can have the same name, text and asset ID one after the other: two empty ones, when a server with memory
// storage restarts.
test('after a restart, another empty note with the same name and asset ID never gets this text', async ({ page }) => {
  const mock = new LiveMock('');
  mock.assetID = 'A-7';
  await routeNotebook(page, mock);
  await placePageCursor(await openNotebookPage(page, true, '', 'Plan'));
  await typeOffline(page, mock, 'Order grout');
  mock.restart();
  mock.identity = 'another note';
  const sent = mock.posts.length;
  mock.offline = false;
  await expect(gone(page)).toContainText(goneWords);
  await expectPageValue(page.getByLabel('Page text'), 'Order grout');
  expect(mock.posts.length).toBe(sent);
  expect(mock.text).toBe('');
});

test('a note is not followed while the server cannot say which one it is', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  const { identity } = mock;
  await typeOffline(page, mock, '!');
  // Another epoch, as after a restart. Until the server knows the note again, this can be another one.
  mock.restart();
  mock.identity = '';
  const sent = mock.posts.length;
  mock.offline = false;
  await expect.poll(() => mock.openCount, { timeout: 15_000 }).toBeGreaterThan(2);
  await expect(status(page)).toHaveText('Offline · 1 change waiting');
  await expectPageValue(editor, body + '!');
  expect(mock.posts.length).toBe(sent);
  mock.identity = identity;
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click({ timeout: 15_000 });
  await expect.poll(() => mock.text).toBe(pageText + '!');
});

test('a note renamed and changed by others during a long absence goes on', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const editor = await openMoving(page, mock);
  await typeOffline(page, mock, ' and grout');
  mock.restart();
  mock.remote([[0, 'New '], pageText.length]);
  mock.rename('kitchen.md');
  mock.offline = false;
  await gate(page).getByRole('button', { name: 'Send', exact: true }).click({ timeout: 15_000 });
  await expect.poll(() => mock.text).toBe('New ' + pageText + ' and grout');
  expect(new URL(page.url()).hash).toBe('#notebook/house-plan/kitchen.md');
  await expect(gone(page)).toHaveCount(0);
  await expect(editor).toBeVisible();
});

for (const [how, wait, busy] of [['slow', 10_500, 0], ['refused once', 300, 1]] as const) {
  test(`text typed while a renamed note opens again waits for Send when that is ${how}`, async ({ page }) => {
    const mock = new LiveMock(pageText);
    const editor = await openMoving(page, mock);
    let open = () => {};
    mock.opening = new Promise((resolve) => { open = resolve; });
    const asked = page.waitForRequest((request) => request.url().endsWith('/kitchen.md/live'));
    mock.rename('kitchen.md');
    await asked;
    await page.keyboard.type(' and grout');
    await page.waitForTimeout(wait);
    mock.busy = busy;
    open();
    await expect(gate(page)).toBeVisible();
    await expectPageValue(editor, body + ' and grout');
    expect(mock.text).toBe(pageText);
    await gate(page).getByRole('button', { name: 'Send', exact: true }).click();
    await expect.poll(() => mock.text).toBe(pageText + ' and grout');
  });
}

test('two people in a renamed note both go on and see each other\'s words', async ({ page }) => {
  const mock = new LiveMock(pageText);
  const first = await openMoving(page, mock);
  const other = await page.context().newPage();
  await routeNotebook(other, mock);
  const second = await openNotebookPage(other, false);
  mock.rename('kitchen.md');
  await expect.poll(() => mock.openCount).toBe(4);
  await expect(status(page)).toHaveText('Saved');
  await expect(status(other)).toHaveText('Saved');
  await page.keyboard.type(' and grout');
  await expectPageValue(second, body + ' and grout');
  await placePageCursor(second, 0);
  await other.keyboard.type('Grey ');
  await expectPageValue(first, 'Grey ' + body + ' and grout');
  await other.close();
});

for (const [screen, width, height] of [['phone', 390, 844], ['iPad', 820, 1180]] as const) {
  test(`a removed note passes axe and fits a ${screen}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const mock = new LiveMock(pageText);
    await openMoving(page, mock);
    await typeOffline(page, mock, ' and grout');
    mock.remove();
    mock.offline = false;
    await expect(gone(page)).toBeVisible();
    await expectNoHorizontalScroll(page);
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme });
      const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(results.violations.map((violation) => violation.id)).toEqual([]);
    }
    await page.keyboard.press('Tab');
    await gone(page).getByRole('button', { name: 'Copy', exact: true }).focus();
    await expect(gone(page).getByRole('button', { name: 'Copy', exact: true })).toBeFocused();
  });
}
