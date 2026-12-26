import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The dashboard speaks to screen readers through one announcer: a polite and an assertive region that live
// outside every layer. These tests hold its policy: the person's own success is polite, a failure is
// assertive with its reason, the same words said twice are read twice, polling that brings no change says
// nothing, a request that newly needs the person is named once, a modal sheet does not silence it, and
// opening the board says nothing. Requests are mocked; sign-in uses the fixture server.
const created = '2026-12-10T09:00:00Z';
type Row = { id: string; title: string; status: string; created_at: string; updated_at: string; mine: boolean; project: string; outcome?: string };
const startRows = (): Row[] => [
  { id: 'grammar-thread', title: 'Switch the blog grammar', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'pricing-thread', title: 'Update the pricing page', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'done-thread', title: 'Update the pricing table component', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' },
];
const busy = 'Factory is busy right now. Try again in a minute.';

type Said = { tone: string; text: string };
type Mock = { rows: Row[]; failComplete: boolean; completed: string[] };

async function runtime(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
}

// listen records every message the announcer regions are given, before the page's own code runs. The regions
// are emptied after a few seconds, so the record is what a screen reader would have heard.
async function listen(page: Page) {
  await page.addInitScript(() => {
    const record: { tone: string; text: string }[] = [];
    const last = new Map<Element, string>();
    (window as unknown as { said: typeof record }).said = record;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) {
        const text = region.textContent ?? '';
        if (text && text !== last.get(region)) record.push({ tone: region.getAttribute('data-announcer') ?? '', text });
        last.set(region, text);
      }
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
}

const said = (page: Page) => page.evaluate(() => (window as unknown as { said: Said[] }).said.slice());
const forget = (page: Page) => page.evaluate(() => { (window as unknown as { said: Said[] }).said.length = 0; });

async function mockRequests(page: Page, mock: Mock) {
  // Goals and saved requests load cleanly, so only what each test changes is heard.
  await page.route('**/ui/api/v1/goals**', (route) => (route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback()));
  await page.route('**/ui/api/v1/templates**', (route) => (route.request().method() === 'GET' ? route.fulfill({ json: { templates: [] } }) : route.fallback()));
  await page.route('**/ui/api/v1/threads**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const detail = /^\/ui\/api\/v1\/threads\/([^/]+)$/.exec(path);
    const complete = /^\/ui\/api\/v1\/threads\/([^/]+)\/complete$/.exec(path);
    if (request.method() === 'GET' && path === '/ui/api/v1/threads') return route.fulfill({ json: { threads: mock.rows, has_more: false } });
    if (request.method() === 'GET' && detail) {
      const row = mock.rows.find((item) => item.id === detail[1]);
      if (!row) return route.fallback();
      const job = { id: `${row.id}-job`, status: row.status === 'in_progress' ? 'running' : 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: row.title } };
      return route.fulfill({ json: { thread: row, jobs: [job], read_only: false } });
    }
    if (path.endsWith('/entries')) return route.fulfill({ json: { entries: [], has_more: false } });
    if (complete) {
      if (mock.failComplete) return route.fulfill({ status: 503, json: { error: { code: 'server_busy', message: busy } } });
      mock.completed.push(complete[1]);
      return route.fulfill({ json: {} });
    }
    return route.fallback();
  });
}

async function signIn(page: Page, mock: Mock) {
  const fixture = await runtime();
  await listen(page);
  await mockRequests(page, mock);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.locator('[data-thread-id="grammar-thread"]').first()).toBeVisible();
}

// poll runs the board's next five-second refresh and waits for its list read.
async function poll(page: Page) {
  const read = page.waitForResponse((response) => new URL(response.url()).pathname === '/ui/api/v1/threads');
  await page.clock.runFor(5000);
  await read;
  // The announcer gathers messages for a quarter second before speaking.
  await page.clock.runFor(500);
}

const freshMock = (): Mock => ({ rows: startRows(), failComplete: false, completed: [] });

async function closeRequest(page: Page) {
  const sheet = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  await sheet.getByRole('button', { name: 'More actions' }).click();
  await sheet.getByRole('button', { name: 'Close ticket' }).click();
  await page.getByRole('dialog', { name: 'Close this ticket?' }).getByRole('button', { name: 'Close ticket' }).click();
}

test('the two regions are there from the first paint and nothing is announced on initial load', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await signIn(page, mock);
  await expect(page.locator('[data-announcer="polite"]')).toHaveAttribute('role', 'status');
  await expect(page.locator('[data-announcer="assertive"]')).toHaveAttribute('role', 'alert');
  await page.clock.runFor(2000);
  expect(await said(page)).toEqual([]);
});

test('polling with no change announces nothing', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await signIn(page, mock);
  await poll(page);
  await poll(page);
  expect(await said(page)).toEqual([]);
});

test('a request that newly needs you is announced once, politely, by name', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await signIn(page, mock);
  mock.rows = mock.rows.map((row) => row.id === 'grammar-thread' ? { ...row, status: 'needs_answer', updated_at: '2026-12-10T09:05:00Z' } : row);
  await poll(page);
  await expect.poll(() => said(page)).toEqual([{ tone: 'polite', text: 'Switch the blog grammar needs you.' }]);
  // The same state on the next refresh is not news.
  await poll(page);
  await poll(page);
  expect(await said(page)).toEqual([{ tone: 'polite', text: 'Switch the blog grammar needs you.' }]);
});

test('a request that newly failed or became ready to review is named once', async ({ page }) => {
  const mock = freshMock();
  await page.clock.install();
  await signIn(page, mock);
  mock.rows = mock.rows.map((row) => row.id === 'grammar-thread' ? { ...row, status: 'done', outcome: 'failed' } : row.id === 'pricing-thread' ? { ...row, status: 'done' } : row);
  await poll(page);
  await expect.poll(() => said(page)).toEqual([{ tone: 'polite', text: 'Switch the blog grammar failed. Update the pricing page is ready to review.' }]);
  await poll(page);
  expect(await said(page)).toHaveLength(1);
});

test('your own success is polite, and it reaches the announcer while a modal sheet is open', async ({ page }) => {
  const mock = freshMock();
  await signIn(page, mock);
  await page.locator('[data-thread-id="done-thread"]').first().click();
  const sheet = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  await expect(sheet).toBeVisible();
  await forget(page);
  await closeRequest(page);
  await expect.poll(() => said(page)).toContainEqual({ tone: 'polite', text: 'Request marked complete.' });
  await expect(sheet).toBeVisible();
  expect(mock.completed).toEqual(['done-thread']);
  // The regions sit outside the layer system's inert page, so the sheet never silences them.
  expect(await page.evaluate(() => !!document.querySelector('[data-announcer="polite"]')?.closest('[inert]'))).toBe(false);
  expect((await said(page)).filter((message) => message.tone === 'assertive')).toEqual([]);
});

test('a failure is assertive with its reason, and the same failure twice is read twice', async ({ page }) => {
  const mock = freshMock();
  mock.failComplete = true;
  await signIn(page, mock);
  await page.locator('[data-thread-id="done-thread"]').first().click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toBeVisible();
  await forget(page);
  await closeRequest(page);
  await expect.poll(() => said(page)).toEqual([{ tone: 'assertive', text: busy }]);
  await expect(page.locator('[data-message="error"]', { hasText: busy })).toBeVisible();
  await closeRequest(page);
  await expect.poll(() => said(page)).toEqual([{ tone: 'assertive', text: busy }, { tone: 'assertive', text: busy }]);
});
