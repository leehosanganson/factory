import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import type { Locator, Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue, placePageCursor } from './page-editor.js';
import { LiveMock } from './live-mock.js';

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
async function openNotebookPage(page: Page, signIn = true, expected = body) {
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  if (signIn) {
    await page.getByLabel('Access token').fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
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
  await expect(page.getByRole('img', { name: 'Suggested by Research agent' })).toHaveCount(2);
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

test('another person shows with a named cursor and a face, and this tab sends its own cursor', async ({ page }) => {
  const mock = new LiveMock(planText);
  const ben = { id: 'u-ben', name: 'Ben', kind: 'person' } as const;
  mock.join('c-ben-1', ben, { anchor: at('Paint'), head: at('Paint') + 'Paint'.length });
  const editor = await openPlan(page, mock);
  await expect(page.locator('.live-caret-name')).toHaveText('Ben');
  await expect(page.locator('.live-remote-selection')).toHaveText('Paint');
  await expect(page.getByRole('list', { name: 'Also on this page' }).getByRole('listitem')).toHaveText(['B' + 'Ben']);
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
  await expect(page.getByRole('list', { name: 'Also on this page' })).toHaveCount(0);
});

test('an agent at work shows with its activity, and its suggestions arrive when it finishes', async ({ page }) => {
  const mock = new LiveMock(planText);
  mock.delegate('working', 'Reading the page');
  await openPlan(page, mock);
  const agents = page.getByRole('list', { name: 'Agents at work' });
  await expect(agents).toContainText('Research agent');
  await expect(agents).toContainText('Reading the page');
  await expect(page.getByRole('list', { name: 'Also on this page' })).toContainText('Research agent: Reading the page');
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
  await expect(page.getByRole('list', { name: 'Also on this page' })).toHaveCount(0);
});
