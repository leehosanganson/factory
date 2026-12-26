import { pageChanges } from '../src/page-changes.js';
import { makerWords, type Maker } from '../src/version-makers.js';
import { openPageHistory, visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
import { checkScreen } from './notebook-screens.js';
import { colour } from './colours.js';

// The History screens of a page, against mocked folder routes. The mock keeps versions in memory and checks the
// base hash the way the Worker does, so a stale restore is refused for real.
const currentText = '# Renovation plan\n\nThe kitchen needs new **cabinets**.';
const draftText = '# Renovation plan\n\nA first draft with *rough* numbers.';
const startText = '# Renovation plan\n\nStart here.';
const newestID = 'a'.repeat(40);
const oldestID = 'b'.repeat(40);
const staleRestore = 'This page changed since you opened its History. Look at the newest version first, then restore again if you still want to.';
const restored = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';
const leaveText = 'Your unsaved text stays in this tab until you save or discard it.';

type Stored = { id: string; time: string; who: string; makers?: Maker[]; description: string; content: string; added?: number; removed?: number };
type Mock = { current: string; history: Stored[]; truncated: boolean; restores: { version: string; baseHash: string }[] };

const sha = (content: string) => createHash('sha256').update(content).digest('hex');

function freshMock(): Mock {
  return {
    current: currentText,
    history: [
      { id: newestID, time: '2026-12-09T10:00:00Z', who: 'you', description: 'You edited Renovation plan', content: draftText },
      { id: oldestID, time: '2026-12-08T09:00:00Z', who: 'Factory', description: 'Factory started the plan', content: startText },
    ],
    truncated: false,
    restores: [],
  };
}

// withNewest adds the save the page shows now, so the two versions under it are both old ones.
function withNewest(mock: Mock): Mock {
  mock.history.unshift({ id: 'c'.repeat(40), time: '2026-12-10T09:00:00Z', who: 'Mira', description: 'Mira edited Renovation plan', content: mock.current });
  return mock;
}

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo(content: string) {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(content), size: Buffer.byteLength(content), updated_at: '2026-12-10T09:00:00Z' };
}

function versionInfo({ id, time, who, makers, description, added, removed }: Stored) {
  return { id, time, who, makers, description, added, removed };
}

// serveNotebook answers the folder routes for the one notebook, as the Worker would for its History.
async function serveNotebook(route: Route, mock: Mock) {
  const request = route.request();
  const path = new URL(request.url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts.length === 0) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (parts[0] !== 'house-plan') return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This notebook is not in your projects folder.' } } });
  if (parts[1] === 'pages' && parts.length === 2) return route.fulfill({ json: { pages: [pageInfo(mock.current)], truncated: false, skipped: [] } });
  if (parts[1] !== 'pages' || parts[2] !== 'plan.md') return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
  if (parts.length === 3) return route.fulfill({ json: { page: pageInfo(mock.current), content: mock.current } });
  if (parts[3] !== 'history') return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
  if (parts.length === 4) return route.fulfill({ json: { versions: mock.history.map(versionInfo), truncated: mock.truncated } });
  const old = mock.history.find((entry) => entry.id === parts[4]);
  if (!old) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This version is not in this page’s History.' } } });
  if (parts.length === 5) return route.fulfill({ json: { version: versionInfo(old), content: old.content } });
  if (parts.length === 6 && parts[5] === 'restore') {
    const body = request.postDataJSON() as { base_hash: string };
    mock.restores.push({ version: old.id, baseHash: body.base_hash });
    if (body.base_hash !== sha(mock.current)) {
      return route.fulfill({ status: 409, json: { error: { code: 'page_changed', message: 'This page changed while you were editing. Reload it to see the new version.' } } });
    }
    mock.current = old.content;
    return route.fulfill({ json: { page: pageInfo(mock.current) } });
  }
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
}

async function open(page: Page, mock: Mock) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await expect(page.getByRole('heading', { name: 'Assets', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

async function openHistory(page: Page) {
  await openPageHistory(page);
  await expect(page.getByRole('heading', { name: 'History', exact: true, level: 1 })).toBeVisible();
}

async function openVersion(page: Page, description: string, title: string | RegExp = /^Version from /) {
  await page.getByRole('link', { name: description, exact: true }).click();
  await expect(page.locator('.old-version h1')).toHaveText(title);
}

test('edit sizes and times line up from row to row', async ({ page }) => {
  const mock = withNewest(freshMock());
  mock.history[0].added = 2; mock.history[0].removed = 1; mock.history[1].added = 114; mock.history[1].removed = 27;
  mock.history.splice(1, 0, { id: 'd'.repeat(40), time: '2026-12-09T16:00:00Z', who: 'Claude Code', description: 'Claude Code rewrote the part about the kitchen, the budget and the order of work for the spring', content: startText, added: 38 });
  await open(page, mock);
  await openHistory(page);
  const rows = page.locator('.history-row');
  await expect(rows).toHaveCount(4);
  const rights = await rows.locator('.history-added').evaluateAll(all => all.map(item => Math.round(item.getBoundingClientRect().right)));
  expect(new Set(rights).size).toBe(1);
  // On a phone the time stays beside the name, with or without an edit size below it.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => rows.evaluateAll(all => Math.max(...all.map(row => row.querySelector('time')!.getBoundingClientRect().top - row.getBoundingClientRect().top)))).toBeLessThan(8);
});

test('the page toolbar opens History, and a new save shows up in the open list', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await open(page, mock);
  const live: string[] = [];
  await page.getByRole('link', { name: 'History', exact: true }).press('Enter');
  const rows = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  await expect(rows).toHaveCount(2);
  page.on('request', request => { if (request.url().includes('/live')) live.push(request.url()); });
  const first = page.getByRole('link', { name: 'You edited Renovation plan' });
  await first.focus();
  withNewest(mock);
  await page.clock.runFor(30_000);
  await expect(rows).toHaveCount(3);
  await expect(rows.first()).toContainText('Made by Mira');
  await expect(first).toBeFocused();
  // A read that fails leaves the list.
  await page.route('**/plan.md/history', route => route.fulfill({ status: 500, json: { error: { message: 'History unavailable.' } } }), { times: 1 });
  const refused = page.waitForResponse(response => response.status() === 500);
  await page.clock.runFor(30_000);
  await refused;
  await expect(page.getByText('History unavailable.')).toHaveCount(0);
  await expect(rows).toHaveCount(3);
  // Whoever reads the list is not on the page as an editor.
  expect(live).toEqual([]);
});

test('no second refresh starts while one is running', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await open(page, mock);
  await openHistory(page);
  const rows = page.locator('.history-row');
  await expect(rows).toHaveCount(2);
  const held: Route[] = [];
  await page.route('**/plan.md/history', route => { held.push(route); });
  await page.clock.runFor(30_000);
  await expect.poll(() => held.length).toBe(1);
  await page.clock.runFor(60_000);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await page.waitForTimeout(200);
  expect(held).toHaveLength(1);
  // The answer shows, and the next refresh runs as usual.
  withNewest(mock);
  await held[0].fallback();
  await expect(rows).toHaveCount(3);
  await page.clock.runFor(30_000);
  await expect.poll(() => held.length).toBe(2);
});

test('a slow older answer does not replace a newer list', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await open(page, mock);
  const older = mock.history.map(versionInfo);
  await page.route('**/plan.md/history', route => route.fulfill({ status: 500, json: { error: { message: 'History unavailable.' } } }), { times: 1 });
  await openHistory(page);
  const again = page.getByRole('button', { name: 'Try again' });
  await expect(again).toBeVisible();
  // A refresh waits for its answer while the person asks again.
  const held: Route[] = [];
  await page.route('**/plan.md/history', route => { held.push(route); }, { times: 1 });
  await page.clock.runFor(30_000);
  await expect.poll(() => held.length).toBe(1);
  withNewest(mock);
  await again.click();
  const rows = page.locator('.history-row');
  await expect(rows).toHaveCount(3);
  await held[0].fulfill({ json: { versions: older, truncated: false } });
  await page.waitForTimeout(200);
  await expect(rows).toHaveCount(3);
});

test('a version says how many lines it added and removed', async ({ page }) => {
  const mock = withNewest(freshMock());
  mock.history[0].added = 2;
  mock.history[0].removed = 1;
  mock.history[1].added = 1;
  await open(page, mock);
  await openHistory(page);
  const rows = page.locator('.history-row');
  await expect(rows.first().getByRole('img', { name: '2 lines added, 1 line removed' })).toHaveText('+2−1');
  await expect(rows.nth(1).getByRole('img', { name: '1 line added', exact: true })).toHaveText('+1');
  await expect(rows.last().locator('.history-size')).toHaveCount(0);
});

test('a list that cannot be read can be tried again', async ({ page }) => {
  await open(page, freshMock());
  await page.route('**/plan.md/history', route => route.fulfill({ status: 500, json: { error: { message: 'History unavailable.' } } }), { times: 1 });
  await openHistory(page);
  await expect(page.getByText('History unavailable.')).toBeVisible();
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.history-row')).toHaveCount(2);
  await expect(page.getByText('History unavailable.')).toHaveCount(0);
});

test('a long subject stays readable even beside several long names', async ({ page }) => {
  const mock = freshMock();
  mock.history[0].makers = [{ name: 'Alexandria Elizabeth Montgomery-Smith' }, { name: 'Mira Chen', agent: 'Architectural Research Assistant' }];
  mock.history[0].description = 'Revised kitchen schedule and checked the planning rules for the extension';
  await open(page, mock);
  await openHistory(page);
  const row = page.locator('.history-row').first();
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await expect(row.getByRole('link')).toBeVisible();
    expect((await row.getByRole('link').boundingBox())!.width).toBeGreaterThan(150);
    expect((await row.boundingBox())!.height).toBeLessThan(300);
  }
});

test('Changes shows words, rewrites and nearby text by default', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = '# Renovation plan\n\nConfirm estimates.\n\n## Kitchen\n\nOrder the blue cabinets.\n\n- Fit shelves\n- Replace sink\n\nCheck the delivery date.';
  mock.history[0].content = '# Renovation plan\n\nConfirm estimates.\n\n## Kitchen\n\nOrder the green cabinets.\n\n- Fit shelves\n- Replace sink\n\nMeasure the windows.';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'You edited Renovation plan', 'Current version');
  const article = page.getByRole('article', { name: 'Page changes' });
  await expect(article).toBeVisible();
  await expect(article.locator('time')).toHaveAttribute('datetime', mock.history[1].time);
  await expect(article.locator('del')).toHaveText(['Removed: blue', 'Removed: Check the delivery date.']);
  await expect(article.locator('ins')).toHaveText(['Added: green', 'Added: Measure the windows.']);
  // The page editor's tracked-change colours: the accent on its tint for new text, muted grey for removed text.
  await expect(article.locator('del').first()).toHaveCSS('text-decoration-line', 'line-through');
  await expect(article.locator('del').first()).toHaveCSS('color', await colour(page, 'muted'));
  await expect(article.locator('ins').first()).toHaveCSS('text-decoration-line', 'underline');
  await expect(article.locator('ins').first()).toHaveCSS('color', await colour(page, 'accent'));
  await expect(article.locator('ins').first()).toHaveCSS('background-color', await colour(page, 'accent-tint'));
  await expect(article.getByRole('heading', { name: 'Kitchen' })).toBeVisible();
  await expect(article.getByRole('listitem')).toHaveCount(2);
  await expect(article).not.toContainText('Confirm estimates.');
  await article.getByRole('button', { name: 'Show unchanged text starting with Renovation plan Confirm estimates', exact: true }).press('Enter');
  await expect(article).toContainText('Confirm estimates.');
  await page.getByRole('button', { name: 'Whole page' }).press('Space');
  await expect(page.getByRole('article')).toContainText('Order the green cabinets.');
  await page.getByRole('button', { name: 'Changes', exact: true }).press('Enter');
  await expect(article).toBeVisible();
});

test('note pictures in Changes and Whole page', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = 'Plan';
  mock.history[0].content = 'Plan\n\n![Oak](Oak.gif)';
  await open(page, mock);
  await page.route('**/house-plan/pictures/Oak.gif', route => route.fulfill({ body: Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64'), contentType: 'image/gif' }));
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  await expect(page.getByAltText('Oak')).toBeVisible();
  await page.getByRole('button', { name: 'Whole page' }).click();
  await expect(page.getByAltText('Oak')).toBeVisible();
});

test('Changes names a new type, and Whole page leaves it out', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = '# Renovation plan\n\nBlue it is.\n';
  mock.history[0].content = mock.current = '---\ntype: decision\n---\n# Renovation plan\n\nBlue it is.\n';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  await expect(page.getByRole('article')).toContainText('type: decision');
  await page.getByRole('button', { name: 'Whole page' }).click();
  await expect(page.getByRole('article')).toHaveText('Blue it is.');
  await expect(page.getByRole('article').locator('hr')).toHaveCount(0);
});

test('Changes keeps table cells, link destinations and formatting changes visible', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = 'Room | Cost\n--- | ---\nBath | 42\n\nBudget\n\n[Plan](a.md)';
  mock.history[0].content = 'Room | Cost\n--- | ---\nBath | 57\n\n**Budget**\n\n[Plan](b.md)';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const article = page.getByRole('article');
  await expect(article.locator('del')).toHaveText(['Removed: 42', 'Removed: Budget', /a.md/]);
  await expect(article.locator('ins')).toHaveText(['Added: 57', 'Added: **Budget**', /b.md/]);
  await expect(article).not.toContainText('---');
  await expect(article).not.toContainText('|');
});

test('added and removed paragraphs stay separate from unchanged text and code', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = 'Take down the old shelves.\n\nKeep the chairs.\n\n~~~\n<old>\n~~~';
  mock.history[0].content = 'Keep the chairs.\n\n~~~\n<new>\n~~~\n\nPaint the walls.';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const article = page.getByRole('article');
  await expect(article.locator('del')).toHaveText(['Removed: Take down the old shelves.', /<old>/]);
  await expect(article.locator('ins')).toHaveText([/<new>/, 'Added: Paint the walls.']);
  await expect(article.locator('old, new')).toHaveCount(0);
  await expect(article.getByText('Keep the chairs.', { exact: true })).toBeVisible();
});

test('identical versions say so', async ({ page }) => {
  const mock = namedHistory();
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[1].description);
  await expect(page.getByRole('article')).toContainText('Both versions have the same text.');
});

test('unreadable previous version leaves the saved page available', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  await page.route('**/history/' + oldestID, route => route.fulfill({ status: 404 }));
  await openVersion(page, mock.history[0].description, 'Current version');
  await expect(page.locator('.old-version')).toContainText("This is the whole version. Factory could not read the one before it, so it can't show what changed.");
  await expect(page.getByRole('article')).toContainText('A first draft');
  await expect(page.getByRole('group', { name: 'Version view' })).toHaveCount(0);
});

for (const view of ['Changes', 'Whole page']) {
  test('Restore from ' + view + ' uses the selected save', async ({ page }) => {
    const mock = withNewest(freshMock());
    await open(page, mock);
    await openHistory(page);
    await openVersion(page, mock.history[1].description);
    await page.getByRole('button', { name: view, exact: true }).click();
    await page.getByRole('button', { name: 'Restore', exact: true }).click();
    await page.getByRole('region', { name: 'Confirm restore', exact: true }).getByRole('button', { name: 'Restore', exact: true }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: restored })).toBeVisible();
    expect(mock.restores).toEqual([{ version: newestID, baseHash: sha(currentText) }]);
    expect(mock.current).toBe(draftText);
  });
}

test('a page with too much changed shows the whole version, with nothing crossed out', async ({ page }) => {
  const mock = withNewest(freshMock());
  mock.history[2].content = '# Renovation plan\n\n' + 'Old notes.\n\n'.repeat(1001) + 'The old end.';
  mock.history[1].content = '# Renovation plan\n\n' + 'New plans.\n\n'.repeat(1001) + 'The end.';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[1].description);
  await expect(page.locator('.old-version > .page-messages')).toHaveText('This page is too long to show its changes. This is the whole version.');
  const text = page.getByRole('article', { name: 'Old version text' });
  await expect(text.getByText('New plans.')).toHaveCount(1001);
  await expect(text.locator('del, ins')).toHaveCount(0);
  await expect(page.getByRole('group', { name: 'Version view' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toBeVisible();
  // The last line of a long page scrolls clear of the bar at the foot of a phone.
  await page.setViewportSize({ width: 390, height: 844 });
  const bar = page.locator('.phone-bar');
  await expect(bar).toBeVisible();
  await expect.poll(async () => {
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const line = (await text.getByText('The end.', { exact: true }).boundingBox())!, box = (await bar.boundingBox())!;
    return line.y > 0 && line.y + line.height <= box.y && Math.round(box.y + box.height) === 844;
  }).toBe(true);
});

function namedHistory() {
  const mock = freshMock();
  mock.history = [
    { who: 'Mira', makers: [{ name: 'Mira' }], description: 'Edited Renovation plan' },
    { who: 'you', makers: [{ name: 'you' }], description: 'Restored an earlier version of Renovation plan' },
    { who: 'Mira and Leo', makers: [{ name: 'Mira' }, { name: 'Leo' }], description: 'Updated the budget' },
    { who: 'Claude Code, approved by Mira', makers: [{ name: 'Mira', agent: 'Claude Code' }], description: 'Added a materials list' },
    { who: 'Mira, Leo and 3 others', makers: [{ name: 'Mira' }, { name: 'Leo' }, { name: 'you' }, { name: 'Ana' }, { name: 'Mira', agent: 'Claude Code' }], description: 'Updated the schedule' },
    { who: 'Before names were recorded', description: 'Started the plan' },
  ].map((entry, index) => ({ ...entry, id: String(index + 1).repeat(40), time: `2026-12-0${9 - index}T09:00:00Z`, content: draftText }));
  return mock;
}

test('a long History row names every agent and who approved it', async ({ page }) => {
  const mock = freshMock();
  const agents = [{ name: 'Mira', agent: 'Claude Code' }, { name: 'Leo', agent: 'Codex' }, { name: 'Ana', agent: 'Pi' }];
  const people = ['Mira', 'Leo', 'you', 'Ana'].map((name) => ({ name }));
  mock.history = [[...people, ...agents], agents].map((makers, index) => ({ who: 'Several', makers, description: 'Updated the schedule', id: String(index + 1).repeat(40), time: `2026-12-0${9 - index}T09:00:00Z`, content: draftText }));
  await open(page, mock);
  await openHistory(page);
  const rows = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  const parts = (i: number) => rows.nth(i).locator('.maker-name, .maker-approved, .maker-more').evaluateAll((all) => all.map((part) => part.className === 'maker-approved' ? 'approved' : part.textContent));
  const approved = ['Claude Code', 'approved', 'Mira', 'Codex', 'approved', 'Leo', 'Pi', 'approved', 'Ana'];
  await expect(rows).toHaveCount(2);
  expect(await parts(0)).toEqual(['Mira', '+3', ...approved]);
  expect(await parts(1)).toEqual(approved);
});

test('an agent a person connected has its own face beside both names', async ({ page }) => {
  const mock = freshMock();
  mock.history[0] = { ...mock.history[0], who: 'Claude, for Mira and Leo', makers: [{ name: 'Claude, for Mira', direct: true }, { name: 'Leo' }] };
  await open(page, mock);
  await openHistory(page);
  const row = page.getByRole('list', { name: 'Versions' }).getByRole('listitem').first();
  await expect(row).toContainText('Made by Claude, for Mira and Leo');
  await expect(row.locator('.maker-name')).toHaveText(['Claude, for Mira', 'Leo']);
  await expect(row.locator('.maker .agent-face')).toHaveAttribute('title', 'Claude, for Mira');
  await expect(row.locator('.maker .ticket-face:not(.agent-face)')).toHaveText(['LO']);
});

test('History names writers, approvers and restorers without guessing missing names', async ({ page }) => {
  const mock = namedHistory();
  await open(page, mock);
  await openHistory(page);
  const rows = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  const full = "Made by Mira, Leo, you and Ana. Mira approved Claude Code's changes.";
  for (const [i, text] of ['Made by Mira', 'Made by you', 'Made by Mira and Leo', "Claude Code's changes, approved by Mira", full, 'Before names were recorded'].entries()) {
    await expect(rows.nth(i)).toContainText(text);
  }
  await expect(rows.last()).not.toContainText('Made by');
  // On screen each maker is a face and a name. A tick parts an agent from who approved it, and a long row counts the rest.
  const names = (i: number) => rows.nth(i).locator('.maker-name, .maker-approved, .maker-more').evaluateAll((parts) => parts.map((part) => part.className === 'maker-approved' ? 'approved' : part.textContent));
  expect(await names(1)).toEqual(['You']);
  expect(await names(3)).toEqual(['Claude Code', 'approved', 'Mira']);
  // Only people are counted, so an agent and who approved it are never behind the count.
  expect(await names(4)).toEqual(['Mira', '+3', 'Claude Code', 'approved', 'Mira']);
  await expect(rows.nth(3).locator('.agent-face')).toHaveCount(1);
  // The title shows when it says more than who edited this page.
  await expect(rows.nth(0).getByRole('link', { name: 'Edited Renovation plan', exact: true }).locator('.sr-only')).toHaveCount(1);
  await expect(rows.nth(2).getByRole('link', { name: 'Updated the budget', exact: true }).locator('.sr-only')).toHaveCount(0);
  await expect(rows.nth(4)).toHaveAttribute('title', full);
  await expect(rows.nth(0)).toHaveAttribute('title', 'Made by Mira');
  await expect(rows.nth(4).getByText(full, { exact: true })).toBeAttached();
  await openVersion(page, 'Updated the schedule');
  await expect(page.locator('.page-subtitle')).toContainText(full);
});

test('History lists each version with its time and who made it', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  const versions = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  await expect(versions).toHaveCount(2);
  await expect(versions.nth(0)).toContainText('You edited Renovation plan');
  await expect(versions.nth(0)).toContainText('Made by you');
  await expect(versions.nth(0).locator('time')).toHaveAttribute('dateTime', '2026-12-09T10:00:00Z');
  await expect(versions.nth(1)).toContainText('Factory started the plan');
  await expect(versions.nth(1)).toContainText('Made by Factory');
  await expect(page.getByText('Only the newest 50 versions are listed')).toHaveCount(0);
  await checkScreen(page, 'history-list');
});

test('a cut-short History says so in plain words', async ({ page }) => {
  const mock = freshMock();
  mock.truncated = true;
  await open(page, mock);
  await openHistory(page);
  await expect(page.getByText('Only the newest 50 versions are listed. Older versions are not shown here.')).toBeVisible();
  await openVersion(page, mock.history[1].description);
  await expect(page.locator('.old-version')).toContainText("This is the whole version. The one before it is no longer listed, so Factory can't show what changed.");
  await expect(page.getByRole('article')).toContainText('Start here.');
  await expect(page.getByRole('group', { name: 'Version view' })).toHaveCount(0);
});

test('an old version opens read-only, labelled as an old version', async ({ page }) => {
  const mock = withNewest(freshMock());
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'You edited Renovation plan');
  await page.getByRole('button', { name: 'Whole page' }).click();
  const text = page.getByRole('article', { name: 'Old version text' });
  await expect(text).toContainText('A first draft with rough numbers.');
  await expect(text.locator('em')).toHaveText('rough');
  const saved = page.locator('.page-subtitle');
  await expect(saved).toContainText('Renovation plan');
  await expect(saved).toContainText('Made by you');
  await expect(page.getByRole('heading', { level: 1 }).locator('time')).toHaveAttribute('datetime', mock.history[1].time);
  await expect(page.locator('main').getByText('Old version', { exact: true })).toHaveCount(0);
  await expect(page.getByLabel('Page text')).toHaveCount(0);
  await page.emulateMedia({ media: 'print' });
  await expect(page.getByRole('navigation', { name: 'Pages' })).toBeVisible();
  await expect(saved).toBeVisible();
  await page.emulateMedia({ media: 'screen' });
  await expect(page.getByRole('button', { name: 'Edit page', exact: true })).toHaveCount(0);
  await checkScreen(page, 'old-version', { tap: 'phone' });
});

test('the newest version is the current version and has no Restore', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await openVersion(page, 'You edited Renovation plan', 'Current version');
  await expect(page.getByRole('article', { name: 'Page changes' })).toBeVisible();
  await expect(page.locator('main').getByText('Old version')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Whole page', exact: true }).click();
  await expect(page.getByRole('article', { name: 'Current version text' })).toContainText('A first draft with rough numbers.');
});

test('the header of an old version holds its tools, with Restore as the one solid button', async ({ page }) => {
  const mock = withNewest(freshMock());
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[1].description);
  const head = page.locator('.old-version > .page-head');
  const tools = head.getByRole('button');
  await expect(tools).toHaveText(['Changes', 'Whole page', 'Restore']);
  const solid = async () => page.locator('.old-version button').evaluateAll((buttons, fill) => buttons.filter((button) => getComputedStyle(button).backgroundColor === fill).map((button) => button.textContent), await colour(page, 'action'));
  for (const width of [1280, 390, 320]) {
    await page.setViewportSize({ width, height: 844 });
    await expect.poll(solid).toEqual(['Restore']);
    const boxes = await tools.evaluateAll((buttons) => buttons.map((button) => { const box = button.getBoundingClientRect(); return { top: box.top, height: box.height, right: box.right }; }));
    for (const box of boxes) {
      expect(box.right).toBeLessThanOrEqual(width);
      if (width < 941) expect(box.height).toBeGreaterThanOrEqual(44);
      else expect(box.height).toBeLessThanOrEqual(30);
    }
    // One line of tools, and no sideways scroll.
    expect(Math.abs(boxes[0].top - boxes[2].top)).toBeLessThanOrEqual(3);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
    // Just after a resize the menu can still be on its way out of the page, so wait for the text to settle.
    await expect.poll(async () => (await page.getByRole('article').boundingBox())!.y).toBeLessThan(220);
  }
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await expect.poll(solid).toEqual(['Restore']);
});

test('several folds of unchanged text each say what they start with', async ({ page }) => {
  const mock = freshMock();
  const text = (paint: string, tiles: string) => `First steps.\n\nCall the builder.\n\nPaint it ${paint}.\n\nOrder the lamps.\n\nMeasure the hall and the stairs again.\n\nPick a rug.\n\nUse ${tiles} tiles.`;
  mock.history[1].content = text('white', 'small');
  mock.history[0].content = text('cream', 'large');
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const folds = page.getByRole('article').getByRole('button');
  await expect(folds).toHaveCount(2);
  await expect(folds.nth(0)).toHaveAccessibleName('Show 1 unchanged paragraph starting with First steps');
  await expect(folds.nth(1)).toHaveAccessibleName('Show 1 unchanged paragraph starting with Measure the hall and the stairs');
});

test('a version that cannot be read says so in the same frame', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await page.evaluate((id) => { location.hash = '#notebook/house-plan/plan.md/history/' + id; }, 'd'.repeat(40));
  await expect(page.locator('.old-version .page-messages [data-message="error"]')).toContainText('This version is not in this page’s History.');
  await expect(page.getByRole('link', { name: 'Back to History', exact: true })).toBeVisible();
  await expect(page.locator('.old-version').getByRole('button')).toHaveText(['Try again']);
  await expect(page.locator('.page-subtitle')).toHaveText('Renovation plan');
});

test('Try again reads the version once more and keeps focus', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  let failures = 2;
  await page.route('**/history/' + newestID, (route) => failures-- > 0 ? route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Factory could not read this version.' } } }) : route.fallback());
  await page.getByRole('link', { name: 'You edited Renovation plan', exact: true }).click();
  const again = page.locator('.old-version').getByRole('button', { name: 'Try again', exact: true });
  await expect(again).toBeVisible();
  await expect(again).not.toBeFocused();
  await again.press('Enter');
  // It fails again, and focus is on the button, not lost with the message that was replaced.
  await expect.poll(() => failures).toBe(0);
  await expect(again).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('article', { name: 'Page changes' })).toBeFocused();
  await expect(page.locator('.old-version [data-message="error"]')).toHaveCount(0);
});

test('a click anywhere on a History row opens its version', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  const row = page.getByRole('list', { name: 'Versions' }).getByRole('listitem').first();
  const link = row.getByRole('link');
  // Keyboard focus rings the row once, not the link inside it as well.
  await page.keyboard.press('Tab');
  await link.focus();
  await expect(link).toHaveCSS('outline-style', 'none');
  await expect(link).toHaveCSS('box-shadow', 'none');
  expect(await link.evaluate((element) => getComputedStyle(element, '::after').outlineStyle)).toBe('solid');
  const box = (await row.boundingBox())!;
  await row.click({ position: { x: box.width - 6, y: box.height - 6 } });
  await expect(page.getByRole('heading', { name: 'Current version', exact: true, level: 1 })).toBeVisible();
});

test('a page link in an old version opens the page, and one to a missing page says so', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = '# Renovation plan\n\nSee [the plan](plan.md) and [the garden](garden.md).';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  const text = page.getByRole('article', { name: 'Old version text' });
  const missing = text.getByRole('link', { name: 'the garden (missing page)', exact: true });
  await expect(missing).toHaveAttribute('title', 'Missing page');
  await expect(missing).toHaveCSS('text-decoration-style', 'dashed');
  await text.getByRole('link', { name: 'the plan', exact: true }).click();
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
  await expectPageValue(page.getByLabel('Page text'), 'The kitchen needs new **cabinets**.');
});

test('Restore asks first, and Cancel writes nothing', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await expect(page.getByRole('article')).toContainText('Start here.');
  await expect(page.getByRole('group', { name: 'Version view' })).toHaveCount(0);
  await expect(page.locator('.old-version')).not.toContainText('no longer listed');
  const confirm = page.getByRole('region', { name: 'Confirm restore', exact: true });
  await expect(confirm).toContainText('The page will show this old version.');
  await expect(confirm.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
  await checkScreen(page, 'restore-confirm', { tap: 'phone' });
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toBeFocused();
  expect(mock.restores).toEqual([]);
  expect(mock.current).toBe(currentText);
});

test('Restore saves the old version as a new save and returns to the page with a notice', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('region', { name: 'Confirm restore', exact: true }).getByRole('button', { name: 'Restore', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: restored })).toBeVisible();
  await expect(page.locator('.markdown')).toContainText('Start here.');
  expect(mock.restores).toEqual([{ version: oldestID, baseHash: sha(currentText) }]);
  expect(mock.current).toBe(startText);
  // The notice is shown once: a later visit to the page does not repeat it.
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: restored })).toHaveCount(0);
});

test('a stale Restore is refused, writes nothing, and offers Open History', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  // Someone else changes the page after this person opened its History.
  mock.current = '# Renovation plan\n\nChanged by someone else.';
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('region', { name: 'Confirm restore', exact: true }).getByRole('button', { name: 'Restore', exact: true }).click();
  await expect(page.locator('[data-message="error"] > span')).toHaveText(staleRestore);
  await expect(page.locator('[data-message="error"]')).toHaveCSS('color', await colour(page, 'ink'));
  await expect(page.getByRole('button', { name: 'Open History', exact: true })).toBeFocused();
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Confirm restore', exact: true })).toHaveCount(0);
  expect(mock.restores).toEqual([{ version: oldestID, baseHash: sha(currentText) }]);
  expect(mock.current).toBe('# Renovation plan\n\nChanged by someone else.');
  await checkScreen(page, 'stale-restore', { tap: 'phone' });
  await page.getByRole('button', { name: 'Open History', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'History', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByRole('list', { name: 'Versions' }).getByRole('listitem')).toHaveCount(2);
});

test('leaving an unsaved notebook for a request prompts only once', async ({ page }) => {
  await open(page, freshMock());
  await page.getByLabel('Page text').fill('Half a thought before review.');
  // Cards are only on the board. Follow the same request address directly from the editor.
  await page.evaluate(() => { location.hash = '#request/notebook-task'; });
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText(leaveText);
  await leave.getByRole('button', { name: 'Leave', exact: true }).click();
  const peek = page.getByRole('dialog', { name: 'Request review' });
  await expect(peek).toBeVisible();
  await peek.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page).toHaveURL(/#workbench$/);
  await expect(leave).toHaveCount(0);
});

test('unsaved text on the page still asks before leaving for History', async ({ page }) => {
  await open(page, freshMock());
  await page.getByLabel('Page text').fill('Half a thought before history.');
  await page.getByRole('link', { name: 'History', exact: true }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText(leaveText);
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(leave).toHaveCount(0);
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought before history.');
});

// The comparison itself, without a browser.
const spacing = (alone = false) => ({ kind: 'spacing', alone });
const edit = (...pieces: [kind: 'same' | 'added' | 'removed', text: string][]) => ({ kind: 'edit', pieces: pieces.map(([kind, text]) => ({ kind, text })) });
const context = (text: string) => ({ kind: 'context', text });

test('the comparison never shows part of a character as unchanged', () => {
  const swap = (was: string, now: string) => pageChanges(`Fly ${was} today with us`, `Fly ${now} today with us`);
  for (const [was, now] of [['\u{1F1EB}\u{1F1F7}', '\u{1F1E9}\u{1F1EA}'], ['\u{1F1EB}\u{1F1F7}', '\u{1F1EB}\u{1F1EE}'], ['👋🏻', '👋🏿'], ['👋', '👋🏿'], ['👩‍👩‍👧', '👩‍👩‍👦'], ['cafe', 'cafe\u0301'], ['e\u0301', 'e\u0300']]) {
    expect(swap(was, now)).toEqual([edit(['same', 'Fly '], ['removed', was], ['added', now], ['same', ' today with us'])]);
  }
});

test('the comparison handles repeated lines, empty pages and code', () => {
  expect(pageChanges('Buy milk.\n\nBuy milk.', 'Buy milk.\n\nBuy milk.\n\nBuy milk.')!.filter(({ kind }) => kind !== 'context' && kind !== 'hidden')).toEqual([edit(['added', 'Buy milk.'])]);
  expect(pageChanges('', '# Plan\n\nStart.')).toEqual([edit(['added', '# Plan']), edit(['added', 'Start.'])]);
  expect(pageChanges('# Plan\n\nStart.', '')).toEqual([edit(['removed', '# Plan']), edit(['removed', 'Start.'])]);
  // Spaces matter in code, and a line that looks like a heading or a table there is code.
  const code = (body: string) => '```\n' + body + '\n```';
  expect(pageChanges(code('# a\n\nx  y'), code('# a\n\nx y'))).toEqual([edit(['removed', code('# a\n\nx  y')]), edit(['added', code('# a\n\nx y')])]);
  expect(pageChanges(code('a | b\n--- | ---'), code('a | c\n--- | ---'))!.map(({ kind }) => kind)).toEqual(['edit', 'edit']);
});

test('the comparison says when spacing or line endings changed', () => {
  for (const [was, now] of [['A\n\nB', 'A\n\n\nB'], ['A\r\n\r\nB', 'A\n\nB'], ['A\n', 'A'], ['One two\nthree', 'One two three'], ['# A', '# A  '], ['|R|C|\n|-|-|\n|a|b|', '| R | C |\n| --- | --- |\n| a | b |']]) {
    expect(pageChanges(was, now)![0], JSON.stringify([was, now])).toEqual(spacing(true));
    expect(pageChanges(was, now)!.some(({ kind }) => kind === 'edit' || kind === 'table')).toBe(false);
  }
  expect(pageChanges('', '\n')).toEqual([spacing(true)]);
  expect(pageChanges('A\n', 'A')).not.toEqual([]);
  expect(pageChanges('A', 'A')).toEqual([]);
  // Beside another edit as well, but not for the blank lines a new paragraph brings.
  const words = edit(['same', 'Order '], ['removed', 'blue'], ['added', 'green']);
  expect(pageChanges('A\n\nOrder blue', 'A\n\n\nOrder green')).toEqual([spacing(), context('A'), words]);
  expect(pageChanges('A\r\n\r\nOrder blue', 'A\n\nOrder green')).toEqual([spacing(), context('A'), words]);
  expect(pageChanges('A\n\n\nB\n\nOrder blue', 'A\n\nB\n\nOrder green')![0]).toEqual(spacing());
  expect(pageChanges('A\n\nOrder blue', 'A\n\nOrder green')).toEqual([context('A'), words]);
  expect(pageChanges('A\n\nC', 'A\n\nNew one\n\nC')).toEqual([context('A'), edit(['added', 'New one']), context('C')]);
  expect(pageChanges('A\n\nB\n\nC', 'A\n\nC')).toEqual([context('A'), edit(['removed', 'B']), context('C')]);
});

test('the comparison keeps list depth and heading level', () => {
  expect(pageChanges('- Tiles\n  - blue ones', '- Tiles\n  - green ones')).toEqual([context('- Tiles'), edit(['same', '  - '], ['removed', 'blue'], ['added', 'green'], ['same', ' ones'])]);
  expect(pageChanges('- A\n- B', '- A\n    - B')).toEqual([context('- A'), edit(['removed', '- B']), edit(['added', '    - B'])]);
  expect(pageChanges('## Kitchen plan', '### Kitchen plan')).toEqual([edit(['removed', '## Kitchen plan']), edit(['added', '### Kitchen plan'])]);
});

const table = (...rows: string[]) => [rows[0], rows[0].replace(/[^|]+/g, ' --- '), ...rows.slice(1)].join('\n');
// drawn is a table change as one line per row, with -removed- and +added+ cells.
function drawn(was: string, now: string) {
  return pageChanges(was, now)!.map((change) => change.kind === 'table'
    ? change.rows.map(({ cells }) => cells.map((pieces) => pieces.map(({ kind, text }) => kind === 'same' ? text : kind === 'added' ? `+${text}+` : `-${text}-`).join('')).join(' | '))
    : change);
}

test('the comparison marks only the changed cells and rows of a table', () => {
  const was = table('Room | Cost', 'Bath | 42', 'Hall | 12', 'Loft | 9');
  expect(drawn(was, table('Room | Cost', 'Bath | 57', 'Hall | 12', 'Loft | 9'))).toEqual([['Room | Cost', 'Bath | -42-+57+', 'Hall | 12', 'Loft | 9']]);
  expect(drawn(was, table('Room | Cost', 'Bath | 42', 'Shed | 3', 'Hall | 12'))).toEqual([['Room | Cost', 'Bath | 42', '+Shed+ | +3+', 'Hall | 12', '-Loft- | -9-']]);
  expect(drawn(was, table('Room | Price', 'Bath | 42', 'Hall | 12', 'Loft | '))).toEqual([['Room | -Cost-+Price+', 'Bath | 42', 'Hall | 12', 'Loft | -9-']]);
  expect(drawn(table('A | B', '1 | 2'), table('A | B', '1 | 2', ' | '))).toEqual([['A | B', '1 | 2', '+Empty row+ | ']]);
  // Text past the last column is not on the page, but a change to it still shows.
  expect(drawn(table('A | B', '1 | 2 | 3'), table('A | B', '1 | 2 | 4'))).toEqual([['A | B', '1 | 2 | -3-+4+']]);
  // A paragraph that goes from above a table does not stop the two tables from being compared, and a new table is a table.
  expect(drawn('Gone.\n\n' + table('A | B', '1 | 2'), table('A | B', '1 | 3'))).toEqual([edit(['removed', 'Gone.']), ['A | B', '1 | -2-+3+']]);
  expect(drawn('Text.', 'Text.\n' + table('A | B', '1 | 2'))).toEqual([context('Text.'), ['+A+ | +B+', '+1+ | +2+']]);
});

test('a column that comes or goes is marked on its own', () => {
  const two = table('Room | Cost', 'Bath | 42', 'Hall | 12');
  const added = (head: string, bath: string, hall: string) => drawn(two, table(head, bath, hall));
  expect(added('Done | Room | Cost', 'yes | Bath | 42', 'no | Hall | 12')).toEqual([['+Done+ | Room | Cost', '+yes+ | Bath | 42', '+no+ | Hall | 12']]);
  expect(added('Room | Done | Cost', 'Bath | yes | 42', 'Hall | no | 12')).toEqual([['Room | +Done+ | Cost', 'Bath | +yes+ | 42', 'Hall | +no+ | 12']]);
  expect(added('Room | Cost | Done', 'Bath | 42 | yes', 'Hall | 12 | ')).toEqual([['Room | Cost | +Done+', 'Bath | 42 | +yes+', 'Hall | 12 | ']]);
  expect(drawn(table('Room | Cost | Done', 'Bath | 42 | yes', 'Hall | 12 | no'), two)).toEqual([['Room | Cost | -Done-', 'Bath | 42 | -yes-', 'Hall | 12 | -no-']]);
  // A cell and a row change as well.
  expect(drawn(two, table('Room | Cost | Done', 'Bath | 57 | yes', 'Shed | 3 | no', 'Hall | 12 | no'))).toEqual([['Room | Cost | +Done+', 'Bath | -42-+57+ | +yes+', '+Shed+ | +3+ | +no+', 'Hall | 12 | +no+']]);
  expect(drawn(table('Room | Cost | Done', 'Bath | 42 | yes', 'Hall | 12 | no'), table('Room | Owner | Cost', 'Bath | Leo | 42'))).toEqual([['Room | +Owner+ | Cost | -Done-', 'Bath | +Leo+ | 42 | -yes-', '-Hall- |  | -12- | -no-']]);
  const change = pageChanges(two, table('Room | Cost | Done', 'Bath | 42 | yes', 'Hall | 12 | no'))![0];
  expect(change.kind === 'table' && change.columns).toEqual(['same', 'same', 'added']);
});

test('columns that cannot be matched by name show the old table, then the new one', () => {
  const kinds = (was: string, now: string) => pageChanges(was, now)!.map((change) => change.kind === 'table' && change.rows[0].kind);
  for (const [was, now] of [
    [table('A | A', '1 | 2'), table('A | A | B', '1 | 2 | 3')],
    ['| Room | |\n|---|---|\n| Bath | 2 |', '| Room | | B |\n|---|---|---|\n| Bath | 2 | 3 |'],
    [table('Room | Cost', 'Bath | 42'), table('Cost | Room', '42 | Bath')],
    [table('Room | Cost', 'Bath | 42'), table('Tool | Shop', 'Saw | Northside')],
  ]) expect(kinds(was, now), now).toEqual(['removed', 'added']);
  // Repeated names are no trouble while the columns stay.
  expect(drawn(table('A | A', '1 | 2'), table('A | A', '1 | 3'))).toEqual([['A | A', '1 | -2-+3+']]);
});

test('another alignment shows the new table and says so', () => {
  const words = 'Room | Cost\n--- | ---\nBath | 42', right = 'Room | Cost\n--- | ---:\nBath | 42';
  expect(drawn(words, right)).toEqual([{ kind: 'alignment' }, ['Room | Cost', 'Bath | 42']]);
  const changed = pageChanges(words, right)![1];
  expect(changed.kind === 'table' && changed.align).toEqual([undefined, 'right']);
  expect(pageChanges(words, right.replace('42', '57'))!.map(({ kind }) => kind)).toEqual(['alignment', 'table']);
  // A new column brings its own alignment, which is not a change of one.
  expect(pageChanges(words, 'Room | Cost | Done\n--- | --- | ---:\nBath | 42 | yes')!.map(({ kind }) => kind)).toEqual(['table']);
});

test('the comparison reads tables, tasks and quotes as the page does', () => {
  expect(drawn(table('A | B', 'x \\| y | 2'), table('A | B', 'x \\| y | 3'))).toEqual([['A | B', 'x | y | -2-+3+']]);
  expect(drawn(table('A | B', '1 | 2', '1 | 2'), table('A | B', '1 | 2', '1 | 2', '1 | 2'))).toEqual([['A | B', '1 | 2', '1 | 2', '+1+ | +2+']]);
  // Spaces inside a cell do not show, so they are spacing.
  expect(pageChanges(table('A | B', 'a  b | 2'), table('A | B', 'a b | 2'))![0]).toEqual(spacing(true));
  expect(pageChanges(table('A | B', 'a  b | 2'), table('A | B', 'a b | 3'))![0]).toEqual(spacing());
  expect(drawn(table('A | B', 'a  b | 2'), table('A | B', 'a b | 3'))[1]).toEqual(['A | B', 'a b | -2-+3+']);
  // The page reads a table of more than 20 columns as text, and so does the comparison. 20 columns are a table.
  const wide = (count: number, last: string) => { const cells = Array.from({ length: count }, (_, i) => `c${i}`); return table(cells.join(' | '), [...cells.slice(1), last].join(' | ')); };
  expect(pageChanges(wide(20, 'old'), wide(20, 'new'))!.map(({ kind }) => kind)).toEqual(['table']);
  expect(pageChanges(wide(21, 'old'), wide(21, 'new'))).toEqual([edit(['removed', wide(21, 'old')]), edit(['added', wide(21, 'new')])]);
  expect(pageChanges('- [ ] Paint', '- [x] Paint')).toEqual([edit(['removed', '- [ ] Paint']), edit(['added', '- [x] Paint'])]);
  expect(pageChanges('> Order blue\n> tiles', '> Order green\n> tiles')!.every(({ kind }) => kind === 'edit')).toBe(true);
  // A heading with a bar in it is a heading, and only the page's own closing line ends code.
  expect(pageChanges('# Plan | Notes\n--- | ---\n\nA', '# Plan | Notes\n--- | ---\n\nB')!.some(({ kind }) => kind === 'table')).toBe(false);
  expect(pageChanges('````\n```\n# a\n````\n\nEnd', '````\n```\n# a\n````\n\nLast')![0]).toEqual(context('````\n```\n# a\n````'));
});

test('a very long page shows only its change', () => {
  const lines = Array.from({ length: 1500 }, (_, i) => `Step ${i} is blue.`);
  const at = (...changed: number[]) => lines.map((line, i) => changed.includes(i) ? line.replace('blue', 'green') : line).join('\n\n');
  const step = (i: number) => edit(['same', `Step ${i} is `], ['removed', 'blue'], ['added', 'green'], ['same', '.']);
  const middle = pageChanges(at(), at(700))!;
  expect(middle).toEqual([{ kind: 'hidden', blocks: lines.slice(0, 699) }, context(lines[699]), step(700), context(lines[701]), { kind: 'hidden', blocks: lines.slice(702) }]);
  expect(pageChanges(at(), at(0))).toEqual([step(0), context(lines[1]), { kind: 'hidden', blocks: lines.slice(2) }]);
  expect(pageChanges(at(), at(1499))).toEqual([{ kind: 'hidden', blocks: lines.slice(0, 1498) }, context(lines[1498]), step(1499)]);
  expect(pageChanges(at(), at(0) + '\n')![0]).toEqual(spacing());
  // The cut falls between blocks, so a table, code or a paragraph at its edge stays whole.
  const around = (block: string) => [...lines.slice(0, 750), block, ...lines.slice(750)].join('\n\n');
  expect(drawn(around(table('Room | Cost', 'Bath | 42', 'Hall | 12')), around(table('Room | Cost', 'Bath | 42', 'Hall | 13')))[2]).toEqual(['Room | Cost', 'Bath | 42', 'Hall | -12-+13+']);
  const code = (word: string) => '```\nfirst\n\n' + word + '\n```';
  expect(pageChanges(around(code('old')), around(code('new')))!.slice(2, 4)).toEqual([edit(['removed', code('old')]), edit(['added', code('new')])]);
  expect(pageChanges(around('One\ntwo blue'), around('One\ntwo green'))![2]).toEqual(edit(['same', 'One\ntwo '], ['removed', 'blue'], ['added', 'green']));
});

test('the comparison stays bounded, and gives up on too much', () => {
  const page = (word: string, count: number) => '# Title\n\n' + `${word}\n\n`.repeat(count);
  expect(pageChanges(page('old', 1000), page('new', 1000))).toHaveLength(2001);
  expect(pageChanges(page('old', 1001), page('new', 1001))).toBeUndefined();
  const rows = (word: (row: number) => string) => table('Item | Name', ...Array.from({ length: 900 }, (_, i) => `${i} | ${word(i)}`));
  const sizes = (was: string, now: string) => pageChanges(was, now)!.map((change) => change.kind === 'table' && change.rows.length);
  expect(sizes(rows(() => 'old'), rows(() => 'new'))).toEqual([901, 901]);
  expect(sizes(rows(() => 'old'), rows((row) => row === 450 ? 'new' : 'old'))).toEqual([901]);
  const long = (word: string) => Array.from({ length: 600 }, (_, i) => word + i).join(' ');
  expect(pageChanges(long('old'), long('new'))).toEqual([edit(['removed', long('old')]), edit(['added', long('new')])]);
});

test('makers are said in plain sentences', () => {
  const say = (makers: Maker[]) => makerWords('', makers).join(' ');
  const claude = (name: string) => ({ name, agent: 'Claude Code' }), codex = (name: string) => ({ name, agent: 'Codex' });
  expect(say([{ name: 'Mira' }])).toBe('Made by Mira');
  expect(say([{ name: 'Mira' }, { name: 'Leo' }, { name: 'you' }, claude('Mira')])).toBe("Made by Mira, Leo and you. Mira approved Claude Code's changes.");
  expect(say([claude('Mira')])).toBe("Claude Code's changes, approved by Mira");
  expect(say([claude('Mira'), codex('you')])).toBe("Mira approved Claude Code's changes. You approved Codex's changes.");
  expect(say([claude('Mira'), codex('Mira')])).toBe("Claude Code's and Codex's changes, approved by Mira");
  expect(say([claude('Mira'), claude('Leo')])).toBe("Claude Code's changes, approved by Mira and Leo");
  expect(say([{ name: 'you' }, { name: 'you', agent: 'an agent' }])).toBe("Made by you. You approved an agent's changes.");
  expect(say([{ name: 'you', agent: 'an agent' }])).toBe("An agent's changes, approved by you");
  expect(say([{ name: 'Mira; Leo' }, { name: 'Tom and Jo' }])).toBe('Made by Mira; Leo and Tom and Jo');
  // A version from before the names were sent apart has only its line.
  expect(makerWords('Mira and Leo')).toEqual(['Made by Mira and Leo']);
  expect(makerWords('Before names were recorded')).toEqual(['Before names were recorded']);
});

// compare opens the Changes view of a page that went from one text to another.
async function compare(page: Page, was: string, now: string) {
  const mock = freshMock();
  mock.history[1].content = was;
  mock.history[0].content = now;
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  return page.getByRole('article', { name: 'Page changes' });
}

test('a very long page with one changed word opens on that change', async ({ page }) => {
  const text = (word: string) => Array.from({ length: 1500 }, (_, i) => `Step ${i} is ${i === 700 ? word : 'blue'}.`).join('\n\n');
  const article = await compare(page, text('blue'), text('green'));
  await expect(article.locator('.edited-text')).toHaveText('Step 700 is Removed: blueAdded: green.');
  await expect(article.getByRole('button')).toHaveText([/^Show 699 unchanged paragraphs/, /^Show 798 unchanged paragraphs/]);
  await expect(article.getByRole('button').first()).toHaveCSS('color', await colour(page, 'accent'));
});

test('unchanged text takes focus where it opens, without moving the page', async ({ page }) => {
  const text = (word: string) => Array.from({ length: 30 }, (_, i) => `Step ${i}.`).join('\n\n') + `\n\nPaint it ${word}.\n\n` + Array.from({ length: 30 }, (_, i) => `After ${i}.`).join('\n\n');
  const article = await compare(page, text('white'), text('cream'));
  const fold = article.getByRole('button', { name: /^Show 29 unchanged paragraphs starting with After 1/ });
  await fold.focus();
  const before = (await fold.boundingBox())!.y;
  await page.keyboard.press('Enter');
  const opened = article.getByRole('group', { name: 'Unchanged text' });
  await expect(opened).toBeFocused();
  await expect(opened.locator('p').first()).toHaveText('After 1.');
  expect(Math.abs((await opened.boundingBox())!.y - before)).toBeLessThan(12);
});

test('a changed table is a real table that scrolls inside itself', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const head = 'Room | Cost | Owner | Supplier | Delivery | Notes for the builder';
  const article = await compare(page, table(head, 'Bath | 42 | Mira | Northside | Monday | Call [first](https://example.com)'), table(head, 'Bath | 57 | Mira | Northside | Monday | Call [first](https://example.com)', 'Hall | 12 | Leo | Eastgate | Friday | None'));
  const frame = article.getByRole('region', { name: 'Changed table' });
  await expect(frame.getByRole('columnheader')).toHaveCount(6);
  await expect(frame.getByRole('row').nth(1).getByRole('cell').nth(1)).toHaveText('Removed: 42Added: 57');
  await expect(frame.getByRole('row').nth(1).locator('ins, del')).toHaveCount(2);
  await expect(frame.getByRole('row').nth(1).getByRole('link', { name: 'first' })).toBeVisible();
  await expect(frame.getByRole('row').nth(2).locator('ins')).toHaveCount(6);
  await expect(article).not.toContainText('---');
  expect(await frame.evaluate((element) => element.scrollWidth > element.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('an added column is marked in one table', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const article = await compare(page, table('Room | Cost', 'Bath | 42'), table('Room | Cost | Done', 'Bath | 42 | yes', 'Hall | 12 | '));
  const frame = article.getByRole('region');
  await expect(frame).toHaveCount(1);
  await expect(frame).toHaveAccessibleName('Changed table');
  await expect(frame.getByRole('columnheader')).toHaveText(['Room', 'Cost', 'Added: Done']);
  await expect(frame.getByRole('row').nth(1).locator('td')).toHaveText(['Bath', '42', 'Added: yes']);
  await expect(frame.locator('del')).toHaveCount(0);
  // The table fits, so the new column is in view and nothing says to scroll.
  expect(await frame.evaluate((element) => element.scrollWidth - element.clientWidth)).toBe(0);
  await expect(article.getByText('Scroll sideways to see more columns')).toHaveCount(0);
  await page.getByRole('button', { name: 'Whole page', exact: true }).click();
  await expect(page.getByRole('article').getByRole('columnheader')).toHaveCount(3);
  await expect(page.getByText('Scroll sideways to see more columns')).toHaveCount(0);
});

test('another alignment is said beside the new table', async ({ page }) => {
  const article = await compare(page, 'Room | Cost\n--- | ---\nBath | 42', 'Room | Cost\n--- | ---:\nBath | 42');
  await expect(article.getByText('The alignment of a table column changed.', { exact: true })).toBeVisible();
  await expect(article.getByRole('region')).toHaveCount(1);
  await expect(article.locator('ins, del')).toHaveCount(0);
  await expect(article.getByRole('cell', { name: '42' })).toHaveCSS('text-align', 'right');
});

test('changed lines keep the level, number, depth and spacing of the page', async ({ page }) => {
  const text = (word: string) => `# Plan\n\nIntro.\n\n## Kitchen\n\n### Order the ${word} doors\n\n1. Measure\n2. Buy the ${word} paint\n   - Ask for ${word} samples\n\nPay the ${word} builder.\n\n#### Last`;
  const article = await compare(page, text('old'), text('old').replace('old doors', 'new doors').replace('old paint', 'new paint').replace('old samples', 'new samples').replace('the old', 'the very old'));
  await expect(article.getByRole('heading', { level: 3 })).toHaveText(['Kitchen']);
  await expect(article.getByRole('heading', { level: 4 })).toHaveText(['Order the Removed: oldAdded: new doors']);
  await expect(article.getByRole('listitem')).toHaveText(['Measure', 'Buy the Removed: oldAdded: new paint', 'Ask for Removed: oldAdded: new samples']);
  expect(await article.locator('ol').evaluateAll((lists) => lists.map((list) => (list as HTMLOListElement).start))).toEqual([1, 2]);
  const indent = (name: string) => article.getByRole('listitem').filter({ hasText: name }).evaluate((element) => element.getBoundingClientRect().left);
  expect(await indent('samples')).toBeGreaterThan(await indent('paint'));
  const gap = (name: string) => page.getByRole('article').getByRole('heading', { name }).evaluate((element) => getComputedStyle(element).marginTop);
  const inChanges = [await gap('doors'), await gap('Last')];
  await page.getByRole('button', { name: 'Whole page', exact: true }).click();
  expect(inChanges).toEqual([await gap('doors'), await gap('Last')]);
});

test('the space before an added word is not tinted', async ({ page }) => {
  const article = await compare(page, 'Call the builder.', 'Call the builder before noon.');
  expect(await article.locator('ins').evaluate((element) => element.lastChild!.textContent)).toBe('before noon');
  await expect(article.locator('.edited-text')).toHaveText('Call the builder Added: before noon.');
});

test('a spacing change is said in one line beside other changes', async ({ page }) => {
  const article = await compare(page, 'One.\n\nOrder blue tiles.', 'One.\n\n\n\nOrder green tiles.');
  await expect(article.getByText('Spacing or line breaks also changed.', { exact: true })).toBeVisible();
  await expect(article.locator('ins')).toHaveCount(1);
});

test('the title says which version it is, with the year when it is not this year', async ({ page }) => {
  const mock = freshMock();
  const year = new Date().getFullYear();
  mock.history[0].time = `${year}-06-09T10:00:00Z`;
  mock.history[1].time = `${year - 2}-06-08T09:00:00Z`;
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const facts = page.locator('.version-facts > span');
  await expect(facts).toHaveText(['Renovation plan', /^Jun 9, \d+:00\s[AP]M$/, /^Made by you/]);
  await expect(page.getByRole('article')).toContainText(new RegExp(`Since Jun 8, ${year - 2}, \\d+:00\\s[AP]M`));
  await page.goBack();
  await openVersion(page, mock.history[1].description, new RegExp(`^Version from Jun 8, ${year - 2}, \\d+:00\\s[AP]M$`));
  await expect(facts).toHaveText(['Renovation plan', /^Made by Factory/]);
});

test('the line under the title breaks between its parts, not inside one', async ({ page }) => {
  const mock = freshMock();
  mock.history[0].makers = [{ name: 'Tom and Jo' }, { name: 'Leo' }, { name: 'you' }, { name: 'Mira', agent: 'Claude Code' }];
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const facts = page.locator('.version-facts');
  await expect(facts.locator('.makers > .sr-only')).toHaveText("Made by Tom and Jo, Leo and you. Mira approved Claude Code's changes.");
  // A face stays beside its name, and each name on one line.
  const parts = facts.locator('> span:not(:last-child), .maker-name');
  expect(await parts.evaluateAll((spans) => spans.map((span) => { const range = document.createRange(); range.selectNodeContents(span); return new Set([...range.getClientRects()].map((box) => Math.round(box.top))).size; }))).toEqual([1, 1, 1, 1, 1, 1, 1]);
  // A line starts at the edge of the text, without the dot that parts two facts.
  const left = (await page.getByRole('article').boundingBox())!.x;
  expect(Math.abs(await facts.locator('> span').first().evaluate((span) => { const range = document.createRange(); range.selectNodeContents(span); return range.getBoundingClientRect().left; }) - left)).toBeLessThanOrEqual(1);
});

test('a version keeps the page’s title while it loads and when it fails', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  let answer = () => {};
  const waiting = new Promise<void>((done) => { answer = done; });
  await page.route('**/history/' + newestID, async (route) => {
    await waiting;
    await route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Factory could not read this version.' } } });
  });
  await page.getByRole('link', { name: 'You edited Renovation plan', exact: true }).click();
  const facts = page.locator('.old-version .page-subtitle');
  await expect(page.locator('.old-version')).toContainText('Loading version');
  await expect(facts).toContainText('Renovation plan');
  await expect(facts).not.toContainText('plan.md');
  answer();
  await expect(page.locator('.old-version [data-message="error"]')).toBeVisible();
  await expect(facts).toContainText('Renovation plan');
  await expect(facts).not.toContainText('plan.md');
  await expect(facts).toContainText('Dec 9');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Current version');
});

test('a failed restore puts focus on its reason', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  await page.route('**/restore', (route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Factory could not restore this version.' } } }));
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('region', { name: 'Confirm restore', exact: true }).getByRole('button', { name: 'Restore', exact: true }).click();
  const problem = page.locator('.old-version .page-messages [data-message="error"]');
  await expect(problem).toBeFocused();
  await expect(problem).toHaveCSS('color', await colour(page, 'bad'));
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toBeVisible();
});

test('Restore ends the line of tools on a phone, and starts it when it is alone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, withNewest(freshMock()));
  await openHistory(page);
  const restore = page.getByRole('button', { name: 'Restore', exact: true });
  await openVersion(page, 'You edited Renovation plan');
  await expect(page.getByRole('group', { name: 'Version view' })).toBeVisible();
  const withSwitch = (await restore.boundingBox())!;
  await page.goBack();
  await openVersion(page, 'Factory started the plan');
  await expect(page.getByRole('group', { name: 'Version view' })).toHaveCount(0);
  const alone = (await restore.boundingBox())!;
  const text = (await page.getByRole('article').boundingBox())!;
  expect(Math.abs(alone.x - text.x)).toBeLessThanOrEqual(1);
  expect(withSwitch.x + withSwitch.width).toBeGreaterThan(360);
  expect(Math.abs(alone.y - withSwitch.y)).toBeLessThanOrEqual(3);
});
