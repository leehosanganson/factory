import { pageChanges } from '../src/page-changes.js';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
import { checkScreen } from './notebook-screens.js';

// The History screens of a page, against mocked folder routes. The mock keeps versions in memory and checks the
// base hash the way the Worker does, so a stale restore is refused for real.
const currentText = '# Renovation plan\n\nThe kitchen needs new **cabinets**.';
const draftText = '# Renovation plan\n\nA first draft with *rough* numbers.';
const startText = '# Renovation plan\n\nStart here.';
const newestID = 'a'.repeat(40);
const oldestID = 'b'.repeat(40);
const staleRestore = 'This page changed since you opened its History. Reload the History to see the newest versions, then restore again.';
const restored = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';
const leaveText = 'Your unsaved text stays in this tab until you save or discard it.';

type Stored = { id: string; time: string; who: string; full_who?: string; description: string; content: string };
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

function versionInfo({ id, time, who, full_who, description }: Stored) {
  return { id, time, who, full_who, description };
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
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

async function openHistory(page: Page) {
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('link', { name: 'History', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'History', exact: true, level: 1 })).toBeVisible();
}

async function openVersion(page: Page, description: string, title = 'Old version') {
  await page.getByRole('link', { name: description, exact: true }).click();
  await expect(page.getByRole('heading', { name: title, exact: true, level: 1 })).toBeVisible();
}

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
  // The page editor's tracked-change colours: indigo on its tint for new text, muted grey for removed text.
  await expect(article.locator('del').first()).toHaveCSS('text-decoration-line', 'line-through');
  await expect(article.locator('del').first()).toHaveCSS('color', 'rgb(79, 80, 88)');
  await expect(article.locator('ins').first()).toHaveCSS('text-decoration-line', 'underline');
  await expect(article.locator('ins').first()).toHaveCSS('color', 'rgb(75, 82, 196)');
  await expect(article.locator('ins').first()).toHaveCSS('background-color', 'rgb(239, 240, 255)');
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

test('Changes keeps table cells, link destinations and formatting changes visible', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = 'Room | Cost\n--- | ---\nBath | 42\n\nBudget\n\n[Plan](a.md)';
  mock.history[0].content = 'Room | Cost\n--- | ---\nBath | 57\n\n**Budget**\n\n[Plan](b.md)';
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const article = page.getByRole('article');
  await expect(article.locator('del')).toHaveText([/Bath \| 42/, 'Removed: Budget', /a.md/]);
  await expect(article.locator('ins')).toHaveText([/Bath \| 57/, 'Added: **Budget**', /b.md/]);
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
  await expect(page.locator('.old-version')).toContainText('Factory could not read the previous version.');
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
    await page.getByRole('button', { name: 'Yes, restore this version' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: restored })).toBeVisible();
    expect(mock.restores).toEqual([{ version: newestID, baseHash: sha(currentText) }]);
    expect(mock.current).toBe(draftText);
  });
}

test('a large rewrite falls back to two complete blocks', () => {
  const before = 'Old notes.\n\n'.repeat(21000);
  const after = 'New plans.\n\n'.repeat(21000);
  expect(pageChanges(before, after)).toEqual([
    { kind: 'edit', pieces: [{ kind: 'removed', text: before }] },
    { kind: 'edit', pieces: [{ kind: 'added', text: after }] },
  ]);
  expect(pageChanges('A\n', 'A')).not.toEqual([]);
  expect(pageChanges('A', 'A')).toEqual([]);
});

test('a near-limit rewrite opens in Changes', async ({ page }) => {
  const mock = freshMock();
  mock.history[1].content = 'Old notes.\n\n'.repeat(21000);
  mock.history[0].content = 'New plans.\n\n'.repeat(21000);
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  await expect(page.locator('article del')).toHaveCount(1);
  await expect(page.locator('article ins')).toHaveCount(1);
});

function namedHistory() {
  const mock = freshMock();
  const full = 'Mira; Leo; Claude Code, kept by Mira; You';
  mock.history = [
    { who: 'Mira', description: 'Edited Renovation plan' },
    { who: 'you', description: 'Restored an earlier version of Renovation plan' },
    { who: 'Mira and Leo', description: 'Updated the budget' },
    { who: 'Claude Code, kept by Mira', description: 'Added a materials list' },
    { who: 'Mira, Leo and 2 others', full_who: full, description: 'Updated the schedule' },
    { who: 'Before names were recorded', description: 'Started the plan' },
  ].map((entry, index) => ({ ...entry, id: String(index + 1).repeat(40), time: `2026-12-0${9 - index}T09:00:00Z`, content: draftText }));
  return mock;
}

test('History names writers, keepers and restorers without guessing missing names', async ({ page }) => {
  const mock = namedHistory();
  await open(page, mock);
  await openHistory(page);
  const rows = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  for (const [i, text] of ['Made by Mira', 'Made by you', 'Made by Mira and Leo', 'Made by Claude Code, kept by Mira', 'Made by Mira, Leo and 2 others', 'Before names were recorded'].entries()) {
    await expect(rows.nth(i)).toContainText(text);
  }
  await expect(rows.last()).not.toContainText('Made by');
  const full = 'Mira; Leo; Claude Code, kept by Mira; You';
  await expect(rows.nth(4)).toHaveAttribute('title', full);
  await expect(rows.nth(0)).toHaveAttribute('title', mock.history[0].who);
  await expect(rows.nth(4).getByText('Made by ' + full, { exact: true })).toBeAttached();
  await openVersion(page, 'Updated the schedule');
  await expect(page.locator('.page-subtitle')).toContainText('Made by ' + full);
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
  await expect(page.locator('.old-version')).toContainText('The previous version is not listed.');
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
  await expect(saved.locator('time')).toHaveAttribute('datetime', mock.history[1].time);
  await expect(page.locator('main').getByText('Old version', { exact: true })).toHaveCount(1);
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
  await expect(page.getByText('Old version')).toHaveCount(0);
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
  const solid = () => page.locator('.old-version button').evaluateAll((buttons) => buttons.filter((button) => getComputedStyle(button).backgroundColor === 'rgb(75, 82, 196)').map((button) => button.textContent));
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
    expect((await page.getByRole('article').boundingBox())!.y).toBeLessThan(220);
  }
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await expect.poll(solid).toEqual(['Yes, restore this version']);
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
  await expect(folds.nth(0)).toHaveAccessibleName('Show unchanged text starting with First steps');
  await expect(folds.nth(1)).toHaveAccessibleName('Show unchanged text starting with Measure the hall and the stairs');
});

test('a version that cannot be read says so in the same frame', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await page.evaluate((id) => { location.hash = '#notebook/house-plan/plan.md/history/' + id; }, 'd'.repeat(40));
  await expect(page.locator('.old-version .page-messages [data-message="error"]')).toContainText('This version is not in this page’s History.');
  await expect(page.getByRole('link', { name: 'Back to History', exact: true })).toBeVisible();
  await expect(page.locator('.old-version').getByRole('button')).toHaveCount(0);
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
  await expect(page.locator('.old-version')).not.toContainText('not listed');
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
  await page.getByRole('button', { name: 'Yes, restore this version', exact: true }).click();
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

test('a stale Restore is refused, writes nothing, and offers Reload History', async ({ page }) => {
  const mock = freshMock();
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  // Someone else changes the page after this person opened its History.
  mock.current = '# Renovation plan\n\nChanged by someone else.';
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore this version', exact: true }).click();
  await expect(page.locator('[data-message="error"] > span')).toHaveText(staleRestore);
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Confirm restore', exact: true })).toHaveCount(0);
  expect(mock.restores).toEqual([{ version: oldestID, baseHash: sha(currentText) }]);
  expect(mock.current).toBe('# Renovation plan\n\nChanged by someone else.');
  await checkScreen(page, 'stale-restore', { tap: 'phone' });
  await page.getByRole('button', { name: 'Reload History', exact: true }).click();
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
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('link', { name: 'History', exact: true }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText(leaveText);
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(leave).toHaveCount(0);
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
  await expectPageValue(page.getByLabel('Page text'), 'Half a thought before history.');
});
