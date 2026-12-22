import type { Page, TestInfo } from '@playwright/test';
import { openAccount, refuseBoardEvents } from './controls.js';
import { expect, test } from './fixture.js';
import { visitPage } from './navigation.js';
import { card, lane, mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// What the board keeps, drops or reads again: unsent tickets while the person is elsewhere, changes waiting to be
// saved, and events that arrive during another read.
const rows = (): Row[] => [
  todoRow('a', 'Alpha', { position: 50 }),
  todoRow('b', 'Bravo', { position: 40 }),
  todoRow('c', 'Charlie', { position: 30 }),
  todoRow('w', 'Whiskey', { position: 20, status: 'in_progress', assigned_agent: 'codex', agent: 'Codex' }),
];
const order = (page: Page) => lane(page, 'todo').locator('.ticket-open').allTextContents();
const field = (page: Page) => page.getByRole('textbox', { name: 'Title' });
const failed = (page: Page) => page.getByRole('list', { name: 'Tickets not added' });
const list = '**/ui/api/v1/threads?limit=50';

async function open(page: Page, info: TestInfo, routes: (page: Page) => Promise<unknown> = refuseBoardEvents) {
  await page.setViewportSize({ width: 1440, height: 900 });
  const state = await mockTickets(page, rows());
  await routes(page);
  await signIn(page, info);
  await expect(card(page, 'a')).toBeVisible();
  return state;
}

// liveEvents gives the page an event stream that stays open, so the timed refresh is 30 seconds apart and cannot stand in
// for a read these tests expect. The function it returns sends one event.
async function liveEvents(page: Page) {
  await page.addInitScript(() => {
    class Stream extends EventTarget {
      static CLOSED = 2;
      readyState = 1;
      constructor() {
        super();
        Object.assign(window, { sendEvent: (ids: string[]) => this.dispatchEvent(new MessageEvent('threads', { data: JSON.stringify({ ids }) })) });
        window.setTimeout(() => this.dispatchEvent(new Event('ready')));
      }
      close() { this.readyState = 2; }
    }
    Object.assign(window, { EventSource: Stream });
  });
  return (ids: string[]) => page.evaluate((changed) => { (window as unknown as { sendEvent: (ids: string[]) => void }).sendEvent(changed); }, ids);
}

// holdCreates keeps every new ticket waiting until fail is called, then drops the connection.
async function holdCreates(page: Page) {
  let fail = () => {};
  let sent = 0;
  await page.route('**/ui/api/v1/threads', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sent++;
    await new Promise<void>((done) => { fail = done; });
    await route.abort();
  });
  return { sent: () => sent, fail: () => fail() };
}

async function signOutAndIn(page: Page, info: TestInfo) {
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  const token = page.getByLabel('Access token');
  await expect(token).toBeVisible();
  return async () => {
    const fixture = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
    await token.fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(card(page, 'a')).toBeVisible();
  };
}

test('typed text and a failed ticket are still there after a full-page request and after Inbox', async ({ page }, info) => {
  await open(page, info);
  const creates = await holdCreates(page);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await page.keyboard.type('Check the footer');
  await page.keyboard.press('Enter');
  await expect.poll(creates.sent).toBe(1);
  await page.keyboard.type('Half typed');
  // The send fails while the board is not on the page.
  await page.evaluate(() => { location.hash = '#request/a/page'; });
  await expect(page.locator('.ticket-lanes')).toHaveCount(0);
  creates.fail();
  await expect(page.locator('[aria-live="assertive"]').filter({ hasText: 'Not added: Check the footer.' })).toBeAttached();
  await page.goBack();
  await expect(failed(page)).toContainText('Check the footer');
  await expect(field(page)).toHaveValue('Half typed');
  await visitPage(page, 'Inbox');
  await expect(page.locator('.ticket-lanes')).toHaveCount(0);
  await visitPage(page, 'Requests');
  await expect(failed(page)).toContainText('Could not reach Factory.');
  await expect(field(page)).toHaveValue('Half typed');
  // Coming back does not pull focus into the field.
  await expect(field(page)).not.toBeFocused();
});

test('signing out clears typed text and failed tickets, also one that fails afterwards', async ({ page }, info) => {
  await open(page, info);
  const creates = await holdCreates(page);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await page.keyboard.type('Private plan');
  await page.keyboard.press('Enter');
  await expect.poll(creates.sent).toBe(1);
  creates.fail();
  await expect(failed(page)).toContainText('Private plan');
  await page.keyboard.type('Second plan');
  await page.keyboard.press('Enter');
  await expect.poll(creates.sent).toBe(2);
  await page.keyboard.type('Third plan');
  const signBackIn = await signOutAndIn(page, info);
  creates.fail();
  await signBackIn();
  await expect(failed(page)).toHaveCount(0);
  await expect(field(page)).toHaveCount(0);
  await expect(page.locator('[data-announcer]').filter({ hasText: 'Second plan' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await expect(field(page)).toHaveValue('');
});

test('a refused move reads the board again, so the next move uses the new neighbours', async ({ page }, info) => {
  const state = await open(page, info, liveEvents);
  await page.waitForLoadState('networkidle');
  state.refuse = (write) => {
    if (write !== 'position') return undefined;
    // Someone else moved Bravo away and added Delta meanwhile.
    state.rows = [todoRow('d', 'Delta', { position: 45 }), ...state.rows.filter((row) => row.id !== 'b')];
    state.refuse = undefined;
    return { status: 409, code: 'conflict' };
  };
  const button = page.locator('[data-thread-id="c"]');
  await button.focus();
  await page.keyboard.press('Shift+ArrowUp');
  await expect(page.locator('.action-toast')).toContainText('The card was not moved. Try again.');
  await expect.poll(() => order(page), { timeout: 3000 }).toEqual(['Alpha', 'Delta', 'Charlie']);
  await button.focus();
  await page.keyboard.press('Shift+ArrowUp');
  await expect.poll(() => state.fieldPuts.at(-1)?.body).toEqual({ above: 'a', below: 'd' });
  await expect.poll(() => order(page)).toEqual(['Alpha', 'Charlie', 'Delta']);
});

test('a change the server never answers ends after 15 seconds and lets the next one through', async ({ page }, info) => {
  await page.clock.install();
  const state = await open(page, info);
  let held = 0;
  await page.route('**/ui/api/v1/threads/a/priority', () => { held++; });
  await page.locator('[data-thread-id="a"]').focus();
  await page.keyboard.press('p');
  await page.getByRole('menuitemradio', { name: 'Urgent' }).click();
  await expect.poll(() => held).toBe(1);
  await page.locator('[data-thread-id="b"]').focus();
  await page.keyboard.press('p');
  await page.getByRole('menuitemradio', { name: 'High' }).click();
  await expect(card(page, 'b').getByRole('img', { name: 'High priority' })).toBeVisible();
  expect(state.fieldPuts).toEqual([]);
  await page.clock.runFor(16_000);
  await expect.poll(() => state.fieldPuts).toEqual([{ id: 'b', field: 'priority', body: { priority: 'high' } }]);
  await expect(card(page, 'a').locator('.ticket-priority')).toHaveCount(0);
  await expect(card(page, 'b').getByRole('img', { name: 'High priority' })).toBeVisible();
});

test('signing out drops changes that were still waiting to be sent', async ({ page }, info) => {
  const state = await open(page, info);
  let answer = () => {};
  await page.route('**/ui/api/v1/threads/a/priority', async (route) => {
    await new Promise<void>((done) => { answer = done; });
    await route.abort().catch(() => undefined);
  });
  for (const id of ['a', 'b']) {
    await page.locator(`[data-thread-id="${id}"]`).focus();
    await page.keyboard.press('p');
    await page.getByRole('menuitemradio', { name: 'Urgent' }).click();
  }
  await expect(card(page, 'b').getByRole('img', { name: 'Urgent priority' })).toBeVisible();
  const signBackIn = await signOutAndIn(page, info);
  answer();
  await signBackIn();
  await expect(card(page, 'b').locator('.ticket-priority')).toHaveCount(0);
  await expect(page.locator('.action-toast')).toHaveCount(0);
  // A new change goes out at once and alone.
  await page.locator('[data-thread-id="c"]').focus();
  await page.keyboard.press('p');
  await page.getByRole('menuitemradio', { name: 'Low' }).click();
  await expect.poll(() => state.fieldPuts).toEqual([{ id: 'c', field: 'priority', body: { priority: 'low' } }]);
});

test('an event during the first read of the whole project is not lost', async ({ page }, info) => {
  let send!: Awaited<ReturnType<typeof liveEvents>>;
  const state = await open(page, info, async () => { send = await liveEvents(page); });
  await page.waitForLoadState('networkidle');
  let reads = 0;
  let answer = () => {};
  await page.route('**/ui/api/v1/threads?scope=project**', async (route) => {
    const threads = [...state.rows];
    if (++reads === 1) await new Promise<void>((done) => { answer = done; });
    await route.fulfill({ json: { threads, has_more: false } });
  });
  await page.getByRole('button', { name: 'Everyone on this project' }).click();
  await expect.poll(() => reads).toBe(1);
  state.rows = [todoRow('d', 'Delta', { position: 60 }), ...state.rows];
  const mine = page.waitForResponse(list);
  await send(['d']);
  await mine;
  expect(reads).toBe(1);
  answer();
  // The answer in flight was read before Delta existed; the owed read brings it well before the 30-second refresh.
  await expect(card(page, 'd')).toBeVisible({ timeout: 3000 });
});
