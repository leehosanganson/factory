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
  await expect(page.locator('.old-version .page-subtitle').getByText(title, { exact: true })).toBeVisible();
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
  const full = 'Mira; Leo; you; Claude Code, kept by Mira';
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
  const full = 'Mira, Leo, you and Claude Code (kept by Mira)';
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
  await expect(page.getByRole('heading', { level: 1 }).locator('time')).toHaveAttribute('datetime', mock.history[1].time);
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
  await expect(folds.nth(0)).toHaveAccessibleName('Show 1 unchanged paragraph starting with First steps');
  await expect(folds.nth(1)).toHaveAccessibleName('Show 1 unchanged paragraph starting with Measure the hall and the stairs');
});

test('a version that cannot be read says so in the same frame', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await page.evaluate((id) => { location.hash = '#notebook/house-plan/plan.md/history/' + id; }, 'd'.repeat(40));
  await expect(page.locator('.old-version .page-messages [data-message="error"]')).toContainText('This version is not in this page’s History.');
  await expect(page.getByRole('link', { name: 'Back to History', exact: true })).toBeVisible();
  await expect(page.locator('.old-version').getByRole('button')).toHaveCount(0);
  await expect(page.locator('.page-subtitle')).toHaveText('Renovation plan');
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
  await expect(page.locator('.page-subtitle').getByText('Current version', { exact: true })).toBeVisible();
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
  await expect(page.locator('[data-message="error"]')).toHaveCSS('color', 'rgb(27, 27, 31)');
  await expect(page.getByRole('button', { name: 'Reload History', exact: true })).toBeFocused();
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
  expect(pageChanges('Buy milk.\n\nBuy milk.', 'Buy milk.\n\nBuy milk.\n\nBuy milk.').filter(({ kind }) => kind !== 'context' && kind !== 'hidden')).toEqual([edit(['added', 'Buy milk.'])]);
  expect(pageChanges('', '# Plan\n\nStart.')).toEqual([edit(['added', '# Plan']), edit(['added', 'Start.'])]);
  expect(pageChanges('# Plan\n\nStart.', '')).toEqual([edit(['removed', '# Plan']), edit(['removed', 'Start.'])]);
  // Spaces matter in code, and a line that looks like a heading or a table there is code.
  const code = (body: string) => '```\n' + body + '\n```';
  expect(pageChanges(code('# a\n\nx  y'), code('# a\n\nx y'))).toEqual([edit(['removed', code('# a\n\nx  y')]), edit(['added', code('# a\n\nx y')])]);
  expect(pageChanges(code('a | b\n--- | ---'), code('a | c\n--- | ---')).map(({ kind }) => kind)).toEqual(['edit', 'edit']);
});

test('the comparison says when spacing or line endings changed', () => {
  for (const [was, now] of [['A\n\nB', 'A\n\n\nB'], ['A\r\n\r\nB', 'A\n\nB'], ['A\n', 'A'], ['One two\nthree', 'One two three'], ['# A', '# A  '], ['|R|C|\n|-|-|\n|a|b|', '| R | C |\n| --- | --- |\n| a | b |']]) {
    expect(pageChanges(was, now)[0], JSON.stringify([was, now])).toEqual(spacing(true));
    expect(pageChanges(was, now).some(({ kind }) => kind === 'edit' || kind === 'table')).toBe(false);
  }
  expect(pageChanges('', '\n')).toEqual([spacing(true)]);
  // Beside another edit as well, but not for the blank lines a new paragraph brings.
  const words = edit(['same', 'Order '], ['removed', 'blue'], ['added', 'green']);
  expect(pageChanges('A\n\nOrder blue', 'A\n\n\nOrder green')).toEqual([spacing(), context('A'), words]);
  expect(pageChanges('A\r\n\r\nOrder blue', 'A\n\nOrder green')).toEqual([spacing(), context('A'), words]);
  expect(pageChanges('A\n\n\nB\n\nOrder blue', 'A\n\nB\n\nOrder green')[0]).toEqual(spacing());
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
  return pageChanges(was, now).map((change) => change.kind === 'table'
    ? change.rows.map(({ cells }) => cells.map((pieces) => pieces.map(({ kind, text }) => kind === 'same' ? text : kind === 'added' ? `+${text}+` : `-${text}-`).join('')).join(' | '))
    : change);
}

test('the comparison marks only the changed cells and rows of a table', () => {
  const was = table('Room | Cost', 'Bath | 42', 'Hall | 12', 'Loft | 9');
  expect(drawn(was, table('Room | Cost', 'Bath | 57', 'Hall | 12', 'Loft | 9'))).toEqual([['Room | Cost', 'Bath | -42-+57+', 'Hall | 12', 'Loft | 9']]);
  expect(drawn(was, table('Room | Cost', 'Bath | 42', 'Shed | 3', 'Hall | 12'))).toEqual([['Room | Cost', 'Bath | 42', '+Shed+ | +3+', 'Hall | 12', '-Loft- | -9-']]);
  expect(drawn(was, table('Room | Price', 'Bath | 42', 'Hall | 12', 'Loft | '))).toEqual([['Room | -Cost-+Price+', 'Bath | 42', 'Hall | 12', 'Loft | -9-']]);
  // Other columns make another table: the old one, then the new one.
  expect(drawn(table('Room | Cost', 'Bath | 42'), table('Room | Cost | Done', 'Bath | 42 | yes'))).toEqual([
    ['-Room- | -Cost-', '-Bath- | -42-'], ['+Room+ | +Cost+ | +Done+', '+Bath+ | +42+ | +yes+'],
  ]);
  expect(drawn(table('A | B', '1 | 2'), table('A | B', '1 | 2', ' | '))).toEqual([['A | B', '1 | 2', '+Empty row+ | ']]);
  // Text past the last column is not on the page, but a change to it still shows.
  expect(drawn(table('A | B', '1 | 2 | 3'), table('A | B', '1 | 2 | 4'))).toEqual([['A | B', '1 | 2 | -3-+4+']]);
  // A paragraph that goes from above a table does not stop the two tables from being compared, and a new table is a table.
  expect(drawn('Gone.\n\n' + table('A | B', '1 | 2'), table('A | B', '1 | 3'))).toEqual([edit(['removed', 'Gone.']), ['A | B', '1 | -2-+3+']]);
  expect(drawn('Text.', 'Text.\n' + table('A | B', '1 | 2'))).toEqual([context('Text.'), ['+A+ | +B+', '+1+ | +2+']]);
});

test('the comparison stays bounded and complete on very large pages', () => {
  for (const start of ['# Title', '- ']) {
    const page = (word: string) => start + '\n\n' + `${word}\n\n`.repeat(1000);
    expect(pageChanges(page('old'), page('new'))).toEqual([edit(['removed', page('old')]), edit(['added', page('new')])]);
  }
  const rows = (word: string) => table('Item | Name', ...Array.from({ length: 900 }, (_, i) => `${i} | ${word}`));
  expect(pageChanges(rows('old'), rows('new')).map((change) => change.kind === 'table' && change.rows.length)).toEqual([901, 901]);
  const long = (word: string) => 'word '.repeat(1000) + word;
  expect(pageChanges(long('old'), long('new'))).toEqual([edit(['removed', long('old')]), edit(['added', long('new')])]);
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

for (const start of ['# Title', '- First']) {
  test(`a very large page that starts with ${start} keeps its lines`, async ({ page }) => {
    const text = (word: string) => start + '\n\n' + `${word}\n\n`.repeat(1000);
    const article = await compare(page, text('old'), text('new'));
    await expect(article.locator('ins')).toHaveCount(1);
    await expect(article.locator('h1, h2, h3, li')).toHaveCount(0);
    const shown = await article.locator('ins').evaluate((element) => (element as HTMLElement).innerText);
    expect(shown).toContain(start + '\n\nnew\n\nnew');
  });
}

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

test('an added column shows the old table, then the new one', async ({ page }) => {
  const article = await compare(page, table('Room | Cost', 'Bath | 42'), table('Room | Cost | Done', 'Bath | 42 | yes'));
  await expect(article.getByRole('region')).toHaveCount(2);
  await expect(article.getByRole('region', { name: 'Removed table' }).locator('del')).toHaveText(['Removed: Room', 'Removed: Cost', 'Removed: Bath', 'Removed: 42']);
  await expect(article.getByRole('region', { name: 'Added table' }).getByRole('columnheader')).toHaveText(['Added: Room', 'Added: Cost', 'Added: Done']);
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

test('the title of a version is when it was saved, with the year when it is not this year', async ({ page }) => {
  const mock = freshMock();
  const year = new Date().getFullYear();
  mock.history[0].time = `${year}-06-09T10:00:00Z`;
  mock.history[1].time = `${year - 2}-06-08T09:00:00Z`;
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  const title = page.getByRole('heading', { level: 1 });
  await expect(title).toHaveText(/^Jun 9, \d+:00\s[AP]M$/);
  await expect(page.locator('.page-subtitle > span')).toHaveText(['Current version', 'Renovation plan', 'Made by you']);
  await page.goBack();
  await openVersion(page, mock.history[1].description);
  await expect(title).toHaveText(new RegExp(`^Jun 8, ${year - 2}, \\d+:00\\s[AP]M$`));
});

test('two makers and the person who kept an agent’s work are never mixed up', async ({ page }) => {
  const mock = freshMock();
  Object.assign(mock.history[0], { who: 'Claude Code, kept by Tom and Jo and Leo', full_who: 'Claude Code, kept by Tom and Jo; Leo' });
  await open(page, mock);
  await openHistory(page);
  await openVersion(page, mock.history[0].description, 'Current version');
  await expect(page.locator('.page-subtitle > span').last()).toHaveText('Made by Claude Code (kept by Tom and Jo) and Leo');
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
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Dec 9');
});

test('a failed restore puts focus on its reason', async ({ page }) => {
  await open(page, freshMock());
  await openHistory(page);
  await openVersion(page, 'Factory started the plan');
  await page.route('**/restore', (route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Factory could not restore this version.' } } }));
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore this version', exact: true }).click();
  const problem = page.locator('.old-version .page-messages [data-message="error"]');
  await expect(problem).toBeFocused();
  await expect(problem).toHaveCSS('color', 'rgb(179, 56, 64)');
  await expect(page.getByRole('button', { name: 'Restore', exact: true })).toBeVisible();
});

test('Restore keeps one place on a phone, with or without the view switch', async ({ page }) => {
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
  expect(Math.abs(alone.x - withSwitch.x)).toBeLessThanOrEqual(1);
  expect(Math.abs(alone.y - withSwitch.y)).toBeLessThanOrEqual(3);
});
