import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import type { Page, Route } from '@playwright/test';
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
async function openNotebookPage(page: Page, signIn = true) {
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
  await expectPageValue(editor, body);
  return editor;
}

// The status's full words; a phone shows a shorter form of them.
const status = (page: Page) => page.locator('.live-status .live-status-words');
const gate = (page: Page) => page.getByRole('region', { name: 'Changes waiting' });

// goOffline types while the live server cannot be reached, until the changes are held.
async function typeOffline(page: Page, mock: LiveMock, text: string) {
  mock.offline = true;
  await page.keyboard.type(text);
  await expect(status(page)).toHaveText(/^Offline · \d+ changes? waiting$/);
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

test('changes made offline wait for Send, Review or Discard and are never sent by themselves', async ({ page }) => {
  const mock = new LiveMock(pageText);
  await routeNotebook(page, mock);
  const editor = await openNotebookPage(page);
  await placePageCursor(editor);
  await typeOffline(page, mock, ' and grout');
  const sent = mock.posts.length;
  mock.offline = false;
  await expect(gate(page)).toBeVisible();
  await expect(gate(page)).toContainText(/\d+ changes waiting/);
  for (const name of ['Send', 'Review', 'Discard']) await expect(gate(page).getByRole('button', { name, exact: true })).toBeVisible();
  // A change from someone else still arrives while the person decides.
  mock.remote([title.length, [0, 'Grey '], body.length]);
  await expectPageValue(editor, 'Grey ' + body + ' and grout');
  await page.waitForTimeout(1500);
  expect(mock.posts.length).toBe(sent);
  await gate(page).getByRole('button', { name: 'Review', exact: true }).click();
  await expect(gate(page).getByRole('list', { name: 'Waiting changes' })).toContainText('and grout');
  await gate(page).getByRole('button', { name: 'Discard', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Discard', exact: true }).click();
  await expectPageValue(editor, 'Grey ' + body);
  await expect(gate(page)).toHaveCount(0);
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
