import { expect, test } from '@playwright/test';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// On a phone the work comes first: a chosen request's review and answer box sit above the notification choices,
// the owner and due date editors fold under one line, and the board's filters fold away so the lanes show early.
// Requests are mocked so the board is full enough to push things down. Sign-in uses the real fixture server.
const created = '2026-12-10T09:00:00Z';
const question = 'Keep the old grammar for old posts, or convert them all?';
type Row = { id: string; title: string; status: string; created_at: string; updated_at: string; mine: boolean; project: string; due_date?: string; owner?: string; owner_name?: string; owner_mine?: boolean };
const rows: Row[] = [
  { id: 'ask-thread', title: 'Switch the blog to the new Markdown grammar', status: 'needs_answer', created_at: created, updated_at: created, mine: true, project: 'fixture', due_date: '2026-12-16' },
  { id: 'run-thread', title: 'Update the pricing page', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'queued-thread', title: 'Add alt text to the gallery', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'done-thread', title: 'Update the pricing table component', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' },
];
const people = [{ id: 'carol', name: 'Carol Chen' }];

async function runtime(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function mockRequests(page: Page) {
  const owners = new Map<string, Partial<Row>>();
  const view = (row: Row): Row => ({ ...row, ...owners.get(row.id) });
  await page.route('**/ui/api/v1/threads**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const detail = /^\/ui\/api\/v1\/threads\/([^/]+)$/.exec(path);
    const owner = /^\/ui\/api\/v1\/threads\/([^/]+)\/owner$/.exec(path);
    if (request.method() === 'GET' && path === '/ui/api/v1/threads') return route.fulfill({ json: { threads: rows.map(view), has_more: false } });
    if (request.method() === 'GET' && detail) {
      const row = rows.find((item) => item.id === detail[1]);
      if (!row) return route.fallback();
      const job = { id: `${row.id}-job`, status: row.status === 'in_progress' ? 'running' : 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: row.title }, ...(row.status === 'needs_answer' ? { awaiting_answer: { question } } : {}) };
      return route.fulfill({ json: { thread: view(row), jobs: [job], read_only: false } });
    }
    if (request.method() === 'PUT' && owner) {
      const person = people.find((item) => item.id === (request.postDataJSON() as { owner: string }).owner);
      const fields = person ? { owner: person.id, owner_name: person.name, owner_mine: false } : {};
      owners.set(owner[1], fields);
      return route.fulfill({ json: { id: owner[1], owner_mine: false, ...fields } });
    }
    return route.fallback();
  });
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
}

// The answer box shows to the person who asked, so sign in as a submitter.
async function signIn(page: Page) {
  const fixture = await runtime();
  await mockRequests(page);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.locator('[data-lane="work"]')).toBeVisible();
}

async function top(locator: Locator) {
  const box = await locator.boundingBox();
  if (!box) throw new Error('element has no box');
  return box.y + (await locator.page().evaluate(() => window.scrollY));
}

async function expectNoSidewaysScroll(page: Page) {
  const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
}

const review = (page: Page) => page.getByRole('region', { name: 'Request review', exact: true });
const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('the board shows its lanes early, with the filters folded and the empty review hidden', async ({ page }) => {
    await signIn(page);
    await expect(page.getByText('No request selected')).toBeHidden();
    await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
    const filters = page.getByText('Filter and sort', { exact: true });
    expect((await filters.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    expect(await top(page.locator('[data-lane="work"]'))).toBeLessThan(844 * 1.5);
    expect(await top(page.locator('[data-lane="drafts"]'))).toBeGreaterThan(await top(page.locator('[data-lane="finished"]')));
    expect(await top(page.locator('[data-lane="finished"]'))).toBeLessThan(await top(page.locator('.notify').first()));
    await expectNoSidewaysScroll(page);

    await filters.click();
    await page.getByLabel('Sort', { exact: true }).selectOption('due');
    await page.getByLabel('Search requests').fill('pricing');
    await expect(page.getByText('Filter and sort (2 active)', { exact: true })).toBeVisible();
    await expect(card(page, 'queued-thread')).toBeHidden();
    await expect(card(page, 'run-thread')).toBeVisible();

    await page.getByRole('button', { name: 'New draft', exact: true }).click();
    await expect(page.getByLabel('Task', { exact: true })).toBeFocused();
    await expect(page.getByLabel('Task', { exact: true })).toBeInViewport();
  });

  test('a chosen request shows its answer box before the notification choices, with owner and due date on one line', async ({ page }) => {
    await signIn(page);
    await card(page, 'ask-thread').locator('.thread-select').click();
    const answer = review(page).getByRole('button', { name: 'Send answer' });
    await expect(answer).toBeVisible();
    expect(await top(answer)).toBeLessThan(await top(page.locator('.notify').first()));
    expect(await top(review(page))).toBeLessThan(await top(page.locator('.board-toolbar')));
    await expect(review(page).getByText('Owner: No owner yet · Due date: Wed 16 Dec', { exact: true })).toBeVisible();
    await expect(review(page).getByLabel('Change owner')).toBeHidden();
    await expectNoSidewaysScroll(page);

    await review(page).getByText('Change owner or due date', { exact: true }).click();
    await review(page).getByLabel('Change owner').selectOption('carol');
    await review(page).getByRole('button', { name: 'Save owner' }).click();
    await expect(review(page).getByText('Owner: Carol Chen · Due date: Wed 16 Dec', { exact: true })).toBeVisible();
    await expect(review(page).getByLabel('Due date', { exact: true })).toHaveValue('2026-12-16');
  });
});

const laneOrder = (page: Page) => page.locator('.ticket-board > .ticket-lane').evaluateAll((lanes) => lanes.map((lane) => (lane as HTMLElement).dataset.lane));
const laneOf = (page: Page) => page.evaluate(() => (document.activeElement?.closest('.ticket-lane') as HTMLElement | null)?.dataset.lane);

test.describe('on a 360px phone', () => {
  test.use({ viewport: { width: 360, height: 740 } });

  test('Needs attention comes first, on screen and in keyboard order', async ({ page }) => {
    await signIn(page);
    await expect(page.locator('[data-lane="attention"]')).toBeVisible();
    expect(await laneOrder(page)).toEqual(['attention', 'work', 'finished', 'drafts']);
    const tops: number[] = [];
    for (const lane of ['attention', 'work', 'finished', 'drafts']) tops.push(await top(page.locator(`[data-lane="${lane}"]`)));
    expect(tops).toEqual([...tops].sort((a, b) => a - b));
    await expect(card(page, 'ask-thread')).toBeInViewport();

    await card(page, 'ask-thread').locator('.thread-select').focus();
    expect(await laneOf(page)).toBe('attention');
    await page.keyboard.press('Tab');
    expect(await laneOf(page)).toBe('work');
    await expectNoSidewaysScroll(page);
  });
});

test.describe('on a desktop', () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test('the filters, owner and due date editors show without folds, and drafts stay first', async ({ page }) => {
    await signIn(page);
    await expect(page.getByText('No request selected')).toBeVisible();
    await expect(page.getByText('Filter and sort', { exact: true })).toBeHidden();
    await expect(page.getByLabel('Owner', { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'New draft', exact: true })).toHaveCount(0);
    const drafts = await page.locator('[data-lane="drafts"]').boundingBox();
    const work = await page.locator('[data-lane="work"]').boundingBox();
    expect(Math.abs((drafts?.y ?? 0) - (work?.y ?? 100))).toBeLessThanOrEqual(2);
    expect(drafts?.x ?? 0).toBeLessThan(work?.x ?? 0);
    expect(await laneOrder(page)).toEqual(['drafts', 'work', 'attention', 'finished']);

    await card(page, 'ask-thread').locator('.thread-select').click();
    await expect(review(page).getByText('Change owner or due date', { exact: true })).toBeHidden();
    await expect(review(page).getByLabel('Change owner')).toBeVisible();
    await expect(review(page).getByLabel('Due date', { exact: true })).toBeVisible();
    await expect(review(page).locator('.thread-meta-line')).toHaveCount(0);
  });
});
