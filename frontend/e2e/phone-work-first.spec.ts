import { chooseOption } from './controls.js';
import { openBoardFilters } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// On a phone the work comes first: a chosen request's review and answer box sit above the board,
// the owner and due date editors fold under one line, and the board's filters fold behind Filter so the lanes show early.
// Requests are mocked so the board is full enough to push things down. Sign-in uses the real fixture server.
const created = '2026-12-10T09:00:00Z';
const question = 'Keep the old grammar for old posts, or convert them all?';
type Row = { id: string; title: string; status: string; created_at: string; updated_at: string; mine: boolean; can_stop?: boolean; project: string; due_date?: string; owner?: string; owner_name?: string; owner_mine?: boolean };
const rows: Row[] = [
  { id: 'ask-thread', title: 'Switch the blog to the new Markdown grammar', status: 'needs_answer', created_at: created, updated_at: created, mine: true, project: 'fixture', due_date: '2026-12-16' },
  { id: 'run-thread', title: 'Update the pricing page', status: 'in_progress', can_stop: true, created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'queued-thread', title: 'Add alt text to the gallery', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'done-thread', title: 'Update the pricing table component', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' },
];
const people = [{ id: 'carol', name: 'Carol Chen' }];

async function runtime(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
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
      const job = { id: `${row.id}-job`, status: row.status === 'in_progress' ? 'running' : 'succeeded', can_stop: row.status === 'in_progress', created_at: created, updated_at: created, specification: { repository: 'fixture', task: row.title }, ...(row.status === 'needs_answer' ? { awaiting_answer: { question } } : {}) };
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
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.locator('[data-lane="work"]')).toBeVisible();
}

async function left(locator: Locator) {
  const box = await locator.boundingBox();
  if (!box) throw new Error('element has no box');
  return box.x;
}

async function expectNoSidewaysScroll(page: Page) {
  const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
}

const review = (page: Page) => page.getByRole('dialog', { name: 'Ticket review', exact: true });
const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');

// A finger swipe: touch pointer events from the middle of the target, moved by dx and dy.
async function swipe(target: Locator, dx: number, dy = 0) {
  await target.scrollIntoViewIfNeeded();
  const box = (await target.boundingBox())!;
  const x = box.x + box.width / 2;
  const y = box.y + box.height / 2;
  const touch = { pointerId: 7, pointerType: 'touch', isPrimary: true, button: 0 };
  await target.dispatchEvent('pointerdown', { ...touch, buttons: 1, clientX: x, clientY: y });
  await target.dispatchEvent('pointermove', { ...touch, button: -1, buttons: 1, clientX: x + dx, clientY: y + dy });
  await target.dispatchEvent('pointerup', { ...touch, buttons: 0, clientX: x + dx, clientY: y + dy });
}

// Mouse users get the tray on hover, so a mouse drag is not a swipe. The whole card is the title
// button, so a press and release inside the card is a click; these drags end off the card.
test('a mouse drag off a card neither opens the request nor reveals its actions', async ({ page }) => {
  await signIn(page);
  const request = card(page, 'ask-thread');
  await request.scrollIntoViewIfNeeded();
  const box = (await request.boundingBox())!;
  const y = box.y + box.height / 2;
  for (const [x, dx] of [[box.x + 4, -90], [box.x + box.width - 4, 90]]) {
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + dx, y, { steps: 5 });
    await page.mouse.up();
    await page.mouse.move(0, 0);
    // The pressed title keeps focus, so the desktop focus tray may show; the swipe reveal must not.
    await expect(request).toHaveAttribute('data-revealed', 'false');
    await expect(review(page)).toHaveCount(0);
  }
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('horizontal swipes reveal or open, outside taps dismiss, the handle closes or expands', async ({ page }) => {
    await signIn(page);
    // A single visible lane keeps the card swipe; on a full board a swipe changes lanes.
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    await page.getByLabel('Search tickets').fill('grammar');
    await page.getByRole('button', { name: /^Filter:/ }).click();
    const request = card(page, 'ask-thread');
    const due = request.locator('.card-tools').getByRole('button', { name: 'Set due date', exact: true });
    // Answer is on the card itself, so the tray does not repeat it.
    const answer = request.getByRole('button', { name: /^Answer/ });
    await expect(answer).toHaveCount(1);
    await expect(request).toHaveCSS('touch-action', 'pan-y');
    await expect(due).toBeHidden();
    await swipe(request, -90);
    await expect(due).toBeVisible();
    await expect(review(page)).toHaveCount(0);
    await page.getByRole('heading', { name: 'Needs you' }).click();
    await expect(due).toBeHidden();
    await answer.click();
    await expect(review(page).getByLabel('Your answer')).toBeFocused();
    await swipe(review(page).locator('.peek-handle'), 0, 100);
    await expect(review(page)).toHaveCount(0);
    await swipe(request, 90);
    await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
    await swipe(review(page).locator('.peek-handle'), 0, -24);
    await expect(page.getByRole('region', { name: 'Request review' })).toBeVisible();
    await expect(page.locator('.ticket-board')).toHaveCount(0);
  });

  test('the board shows its lanes early, with the filters folded and the empty review hidden', async ({ page }) => {
    await signIn(page);
    await expect(review(page)).toHaveCount(0);
    await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
    await expect(page.locator('.phone-bar [aria-current]')).toHaveAccessibleName('Board');
    const heading = page.getByRole('heading', { level: 1, name: 'Board' });
    await expect(heading).toHaveCount(1);
    await expect(heading).toBeInViewport();
    const filters = page.getByRole('button', { name: 'Filter', exact: true });
    const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
    for (const button of [refresh, filters]) {
      expect(await button.boundingBox()).toMatchObject({ width: 44, height: 44 });
      await expect(button.locator('svg')).toBeVisible();
    }
    expect(await page.evaluate(() => scrollY)).toBe(0);
    for (const row of rows.slice(0, 2)) {
      const title = card(page, row.id).getByText(row.title, { exact: true });
      await expect(title).toBeVisible();
      const box = (await title.boundingBox())!;
      expect(box.y).toBeGreaterThanOrEqual(0);
      expect(box.y + box.height).toBeLessThanOrEqual(page.viewportSize()!.height);
    }
    const refreshed = page.waitForResponse(response => new URL(response.url()).pathname === '/ui/api/v1/threads', { timeout: 2000 });
    await refresh.click();
    await refreshed;
    await expect(page.locator('.drafts-tray')).toHaveCount(0);
    await expect(page.locator('.notify')).toHaveCount(0);
    await expectNoSidewaysScroll(page);

    await filters.click();
    // The filter menu spans the content width, so no page text shows beside it.
    const panel = (await page.locator('#board-filters').boundingBox())!;
    const lanes = (await page.locator('.ticket-lanes').boundingBox())!;
    expect(panel.x).toBeCloseTo(lanes.x, 0);
    expect(panel.x + panel.width).toBeCloseTo(lanes.x + lanes.width, 0);
    const [owner, due, sort, search] = await Promise.all(['Owner', 'Due', 'Sort', 'Search tickets'].map(async name =>
      (await page.getByRole('region', { name: 'Filter and sort' }).getByLabel(name, { exact: true }).boundingBox())!));
    expect(due.y).toBeGreaterThanOrEqual(owner.y + owner.height);
    expect(sort.y).toBeGreaterThanOrEqual(due.y + due.height);
    expect(search.y).toBeGreaterThanOrEqual(sort.y + sort.height);
    for (const field of [owner, due, sort, search]) {
      expect(field.height).toBeGreaterThanOrEqual(44);
      expect(field.x + field.width).toBeCloseTo(owner.x + owner.width, 0);
    }
    await chooseOption(page.getByLabel('Sort', { exact: true }), 'due');
    await page.getByLabel('Search tickets').fill('pricing');
    const active = page.getByRole('button', { name: 'Filter: “pricing”', exact: true });
    await active.click();
    await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
    await expect(active).toContainText('pricing');
    await expect(card(page, 'queued-thread')).toBeHidden();
    await expect(card(page, 'run-thread')).toBeVisible();

    await page.getByRole('button', { name: 'New ticket' }).click();
    await expect(page.getByLabel('Request', { exact: true })).toBeFocused();
    await expect(page.getByLabel('Request', { exact: true })).toBeInViewport();
  });

  test('the page tools stand beside the title and the switch under it at 320px, even with filters open', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 844 });
    await signIn(page);
    // Refresh and Filter stay beside the title, and the Mine and Everyone switch has the line under it.
    const scope = page.getByRole('group', { name: 'Which tickets to show' });
    const filters = page.getByRole('button', { name: 'Filter', exact: true });
    const title = (await page.getByRole('heading', { level: 1, name: 'Board' }).boundingBox())!;
    const filter = (await filters.boundingBox())!;
    const group = (await scope.boundingBox())!;
    expect(group.y).toBeGreaterThanOrEqual(title.y + title.height);
    expect(Math.round(group.x)).toBe(Math.round(title.x));
    expect(await page.getByRole('button', { name: 'Refresh', exact: true }).boundingBox()).toMatchObject({ y: filter.y });
    expect(filter.x).toBeGreaterThan(title.x + title.width);
    expect(Math.abs(filter.y + filter.height / 2 - (title.y + title.height / 2))).toBeLessThanOrEqual(2);
    expect(filter.y + filter.height).toBeLessThanOrEqual(group.y + 1);
    await expectNoSidewaysScroll(page);
    await filters.click();
    await expect(page.getByLabel('Search tickets')).toBeVisible();
    await expectNoSidewaysScroll(page);
  });

  test('a chosen request shows its answer box over the board, with the assignee beside its status', async ({ page }) => {
    // The due date must stay in the future, or the review shows it as overdue.
    await page.clock.setFixedTime('2026-12-15T12:00:00Z');
    await signIn(page);
    await card(page, 'ask-thread').locator('.thread-select').click();
    const answer = review(page).getByRole('button', { name: 'Answer', exact: true });
    await expect(answer).toBeVisible();
    await expect(page.locator('.phone-bar')).toBeHidden();
    await expect(review(page).getByLabel('Your answer')).toBeInViewport({ ratio: 1 });
    await expect(answer).toBeInViewport({ ratio: 1 });
    await expect(page.locator('.notify')).toHaveCount(0);
    const peek = review(page);
    await expect(peek).toHaveCSS('top', '0px');
    await expect(peek.getByRole('region', { name: 'Request review' })).toHaveCount(0);
    expect(await peek.evaluate(el => [el.clientWidth, el.scrollWidth])).toEqual([390, 390]);
    await review(page).locator('[data-ticket-dates]').click();
    await expect(review(page).getByText('Due date: Wed Dec 16', { exact: true })).toBeVisible();
    const assignee = review(page).locator('.request-context').getByRole('button', { name: /^Assignee:/ });
    await expect(assignee).toHaveAccessibleName('Assignee: No one');
    const chip = await review(page).locator('.request-context .status').first().boundingBox();
    const pick = await assignee.boundingBox();
    expect(Math.abs((chip!.y + chip!.height / 2) - (pick!.y + pick!.height / 2))).toBeLessThan(12);
    await expectNoSidewaysScroll(page);

    await assignee.click();
    await page.getByRole('dialog', { name: 'Assignee' }).getByRole('menuitemradio', { name: 'Carol Chen', exact: true }).click();
    await expect(assignee).toHaveAccessibleName('Assignee: Carol Chen');
    await expect(review(page).getByLabel('Due date', { exact: true })).toHaveValue('2026-12-16');
  });
});

const laneOrder = (page: Page) => page.locator('.ticket-board > [data-lane], .ticket-lanes > [data-lane]').evaluateAll((lanes) => lanes.map((lane) => (lane as HTMLElement).dataset.lane));
const laneOf = (page: Page) => page.evaluate(() => (document.activeElement?.closest('.ticket-lane') as HTMLElement | null)?.dataset.lane);

test.describe('on a 360px phone', () => {
  test.use({ viewport: { width: 360, height: 740 } });

  test('Needs you comes first, on screen and in keyboard order', async ({ page }) => {
    await signIn(page);
    await expect(page.locator('[data-lane="attention"]')).toBeVisible();
    expect(await laneOrder(page)).toEqual(['attention', 'finished', 'work']);
    const positions: number[] = [];
    for (const lane of ['attention', 'finished', 'work']) positions.push(await left(page.locator(`[data-lane="${lane}"]`)));
    expect(positions).toEqual([...positions].sort((a, b) => a - b));
    await expect(card(page, 'ask-thread')).toBeInViewport();

    await card(page, 'ask-thread').locator('.thread-select').focus();
    expect(await laneOf(page)).toBe('attention');
    for (const name of ['Set due date', /^Assignee:/, /^Answer: /]) {
      await page.keyboard.press('Tab');
      await expect(card(page, 'ask-thread').getByRole('button', { name })).toBeFocused();
    }
    await page.keyboard.press('Tab');
    expect(await laneOf(page)).toBe('finished');
    await expectNoSidewaysScroll(page);
  });
});

test('Close, Escape and Back each restore the selected card and keep filters', async ({ page }) => {
  await signIn(page);
  const search = page.getByLabel('Search tickets');
  await openBoardFilters(page);
  await search.fill('pricing');
  await page.getByRole('button', { name: /^Filter:/ }).click();
  const pick = page.locator('[data-thread-id="run-thread"]');
  const peek = page.getByRole('dialog', { name: 'Ticket review' });
  for (const action of ['Close', 'Escape', 'Back']) {
    await pick.click();
    await expect(page).toHaveURL(/#request\/run-thread$/);
    await expect(pick).toHaveAttribute('aria-pressed', 'true');
    await expect(peek.getByRole('heading', { level: 2 })).toBeFocused();
    if (action === 'Close') await peek.getByRole('button', { name: 'Close', exact: true }).click();
    else if (action === 'Escape') await page.keyboard.press('Escape');
    else await page.goBack();
    await expect(page).toHaveURL(/#workbench$/);
    await expect(peek).toHaveCount(0);
    await expect(pick).toBeFocused();
    await expect(search).toHaveValue('pricing');
  }
});

test('the peek and full page reload the addressed request; missing requests have a way back', async ({ page }) => {
  await signIn(page);
  await page.locator('[data-thread-id="run-thread"]').click();
  await expect(page).toHaveURL(/#request\/run-thread$/);
  await reopen(page);
  const title = review(page).getByRole('heading', { level: 2 });
  await expect(title).toHaveText('Update the pricing page');
  await page.getByRole('link', { name: 'Open full page' }).click();
  await expect(page).toHaveURL(/#request\/run-thread\/page$/);
  await reopen(page);
  await expect(page.getByRole('region', { name: 'Request review' }).getByRole('heading', { level: 2 })).toHaveText('Update the pricing page');
  await expect(page.locator('.ticket-board')).toHaveCount(0);
  await page.getByRole('link', { name: '← Board' }).click();
  await expect(page.locator('.ticket-board')).toBeVisible();
  await page.route('**/ui/api/v1/threads/missing', route => route.fulfill({ status: 404, json: {} }));
  await page.evaluate(() => { location.hash = '#request/missing'; });
  await expect(review(page).locator('[data-message="note"]')).toContainText('This request is not available.');
  await review(page).getByRole('link', { name: 'Back to the Board' }).click();
  await expect(review(page)).toHaveCount(0);
});

for (const id of ['%E0%A4%A', 'a%2Fb']) {
  test(`invalid request address ${id} has a way back`, async ({ page }) => {
    await signIn(page);
    await page.evaluate(value => { location.hash = '#request/' + value; }, id);
    await expect(review(page).locator('[data-message="note"]')).toHaveText('This request is not available.');
    await review(page).getByRole('link', { name: 'Back to the Board' }).click();
    await expect(page).toHaveURL(/#workbench$/);
  });
}

test('a late response cannot replace the next card’s review', async ({ page }) => {
  await signIn(page);
  let hold!: (route: Route) => void;
  const pending = new Promise<Route>(resolve => { hold = resolve; });
  await page.route('**/ui/api/v1/threads/ask-thread', route => hold(route), { times: 1 });
  await page.locator('[data-thread-id="ask-thread"]').click();
  const first = await pending;
  await page.keyboard.press('Escape');
  await expect(review(page)).toHaveCount(0);
  await page.locator('[data-thread-id="run-thread"]').click();
  const title = review(page).getByRole('heading', { level: 2 });
  await expect(title).toHaveText('Update the pricing page');
  const finished = page.waitForEvent('requestfinished', request => request === first.request());
  await first.fallback();
  await finished;
  await expect(title).toHaveText('Update the pricing page');
  await expect(review(page).locator('.specification-text')).toHaveText('Update the pricing page');
  await page.goBack();
  await expect(page.locator('[data-thread-id="run-thread"]')).toBeFocused();
});

test.describe('on a desktop', () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test('a card\'s More menu opens the corresponding form without submitting', async ({ page }) => {
    await signIn(page);
    const request = card(page, 'run-thread');
    const tray = request.getByRole('group', { name: 'Ticket actions' });
    await expect(tray).toBeHidden();
    await request.hover();
    await expect(tray).toBeVisible();
    const more = tray.getByRole('button', { name: 'More', exact: true });
    await more.click();
    await page.getByRole('menuitem', { name: 'Stop', exact: true }).click();
    await expect(review(page).getByRole('group', { name: 'Confirm stop' })).toBeFocused();
    await review(page).getByRole('button', { name: 'Keep going' }).click();
    await page.mouse.move(0, 0);
    await page.keyboard.press('Escape');
    await expect(request.locator('.thread-select')).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(more).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('menuitem', { name: 'Send back' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(review(page).getByPlaceholder('Add a comment')).toBeFocused();
    await page.keyboard.press('Escape');
    await request.hover();
    await more.click();
    await page.getByRole('menuitem', { name: 'Set due date' }).click();
    await expect(review(page).getByLabel('Due date', { exact: true })).toBeFocused();
  });

  test('the ticket is centered over the selected card without moving the board', async ({ page }) => {
    await signIn(page);
    const selected = card(page, 'done-thread');
    const button = selected.locator('.thread-select');
    await button.focus();
    const before = await page.evaluate(() => window.scrollY);
    await button.press('Enter');
    await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
    await expect(selected).toBeInViewport({ ratio: 1 });
    await expect.poll(async () => (await review(page).boundingBox())?.width).toBe(820);
    const box = (await review(page).boundingBox())!;
    expect(box.width).toBe(820);
    expect(box.x * 2 + box.width).toBe(1280);
    await expect(review(page)).toHaveAttribute('aria-modal', 'true');
    await review(page).getByRole('button', { name: 'Close', exact: true }).click();
    await expect(review(page)).toHaveCount(0);
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(before);
  });

  test('filters fold behind Filter, the date chip opens the editor, and the assignee stays out', async ({ page }) => {
    await signIn(page);
    await expect(review(page)).toHaveCount(0);
    await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    const heading = page.getByRole('heading', { level: 1, name: 'Board' });
    await expect(heading).toBeInViewport({ ratio: 1 });
    // A board with requests leaves out the way a request goes; only the empty board shows it.
    await expect(page.locator('.empty-requests')).toHaveCount(0);
    await expect(page.getByRole('heading', { name: 'Your tickets' })).toHaveCount(0);
    await expect(page.getByText('4 requests', { exact: true })).toHaveCount(0);
    const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
    await expect(refresh).toBeVisible();
    await expect(refresh).toHaveAccessibleName('Refresh');
    await expect(page.getByLabel('Owner', { exact: true })).toBeVisible();
    await expect(page.locator('#new-request')).toBeVisible();
    expect(await laneOrder(page)).toEqual(['todo', 'attention', 'finished', 'work', 'done']);

    await card(page, 'ask-thread').locator('.thread-select').click();
    await expect(review(page).locator('.request-context').getByRole('button', { name: /^Assignee:/ })).toBeVisible();
    await review(page).locator('[data-ticket-dates]').click();
    await expect(review(page).getByLabel('Due date', { exact: true })).toBeVisible();
    await expect(review(page).locator('.thread-meta-line')).toBeVisible();
  });
});
