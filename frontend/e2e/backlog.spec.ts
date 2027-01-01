import type { Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { card, lane, mockTickets, signIn, todoRow } from './tickets-mock.js';

const toggle = (page: Page) => page.getByRole('button', { name: /^Backlog \d+$/ });
const list = (page: Page) => page.locator('[data-lane="backlog"]');
const title = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`);
async function open(page: Page, info: TestInfo, width = 1440) {
  await page.setViewportSize({ width, height: 844 });
  const state = await mockTickets(page, [
    todoRow('a', 'Plant beans', { position: 60, backlog: false }),
    todoRow('b', 'Water the garden', { position: 40, backlog: false }),
    todoRow('c', 'Build a shed', { position: 20, backlog: true }),
    todoRow('d', 'Gather seeds', { position: 10, backlog: true }),
  ]);
  await signIn(page, info);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 2');
  await toggle(page).click();
  return state;
}

test('Backlog shows the short update time on each ticket', async ({ page }, info) => {
  const updated = new Date(Date.now() - 3 * 60_000).toISOString();
  await mockTickets(page, [todoRow('a', 'Plant beans', { backlog: true, updated_at: updated })]);
  await signIn(page, info);
  await toggle(page).click();
  const time = list(page).locator('time');
  await expect(time).toBeVisible();
  await expect(time).toHaveText('3m');
  await expect(time).toHaveAttribute('datetime', updated);
  await expect(time).toHaveAttribute('title', /.+/);
});

test('a Backlog ticket keeps its update time after its assignee changes', async ({ page }, info) => {
  await open(page, info);
  await card(page, 'c').getByRole('button', { name: /Assignee/ }).click();
  const write = page.waitForRequest(request => request.url().endsWith('/threads/c/owner'));
  await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
  expect((await write).postDataJSON().shown).toEqual({ owner: '', agent: '', step: '', revision: 0 });
  await expect(card(page, 'c').getByRole('button', { name: /Alice Ray/ })).toBeVisible();
  // The chip that stays after the toast has no room in this list.
  await expect(card(page, 'c').locator('.undo-chip')).toHaveCount(1, { timeout: 15_000 });
  await expect(card(page, 'c').locator('.undo-chip')).toBeHidden();
  await expect(card(page, 'c').locator('.ticket-when')).toBeVisible();
});

test('an empty list takes a long title and gives it back', async ({ page }, info) => {
  const name = 'Greenhouse'.repeat(24);
  await mockTickets(page, [todoRow('a', name, { position: 10, backlog: false })]);
  await signIn(page, info);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  await toggle(page).click();
  await expect(list(page).getByText('No tickets')).toBeVisible();
  await title(page, 'a').dragTo(list(page));
  await expect(list(page).getByText(name)).toBeVisible();
  await expect(title(page, 'a').locator('span')).toHaveAttribute('title', name);
  expect(await list(page).evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await title(page, 'a').dragTo(lane(page, 'todo'));
  await expect(lane(page, 'todo').getByText(name)).toBeVisible();
});

test('an older server keeps the existing Todo board', async ({ page }, info) => {
  await mockTickets(page, [todoRow('a', 'Plant beans', { position: 10 })]);
  await signIn(page, info);
  await expect(lane(page, 'todo').getByText('Plant beans')).toBeVisible();
  await expect(toggle(page)).toHaveCount(0);
});

test('a ticket that belongs to someone else has no Backlog move', async ({ page }, info) => {
  const state = await mockTickets(page, [todoRow('a', 'Plant beans', { position: 10, owner: 'bob', owner_name: 'Bob Lee', backlog: false })]);
  await signIn(page, info);
  await title(page, 'a').press('Shift+ArrowLeft');
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  await expect(lane(page, 'todo').getByText('Plant beans')).toBeVisible();
  expect(state.fieldPuts).toHaveLength(0);
});

test('Backlog and Todo share keyboard moves, focus and Undo', async ({ page }, info) => {
  await open(page, info);
  await title(page, 'c').press('Shift+ArrowRight');
  await expect(lane(page, 'todo').getByText('Build a shed')).toBeVisible();
  await expect(title(page, 'c')).toBeFocused();
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(list(page).getByText('Build a shed')).toBeVisible();
  await title(page, 'a').press('Shift+ArrowLeft');
  await expect(list(page).getByText('Plant beans')).toBeVisible();
  await expect(title(page, 'a')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(list(page)).toBeHidden();
});

test('drop in a gap, back on the closed control and reorder Backlog', async ({ page }, info) => {
  const state = await open(page, info);
  await title(page, 'c').dragTo(card(page, 'b'), { targetPosition: { x: 40, y: 3 } });
  await expect(lane(page, 'todo').locator('.ticket-open')).toHaveText(['Plant beans', 'Build a shed', 'Water the garden']);
  await expect.poll(() => state.fieldPuts[0]?.body).toEqual({ above: 'a', below: 'b', backlog: false });
  await toggle(page).click();
  await title(page, 'c').dragTo(toggle(page));
  await expect(toggle(page)).toHaveAccessibleName('Backlog 2');
  await toggle(page).click();
  await title(page, 'd').dragTo(card(page, 'c'), { targetPosition: { x: 40, y: 2 } });
  await expect(list(page).locator('.ticket-open')).toHaveText(['Gather seeds', 'Build a shed']);
});

test('menu, failed save and filter preserve placement', async ({ page }, info) => {
  const state = await open(page, info);
  state.refuse = field => field === 'position' ? 'abort' : undefined;
  await title(page, 'c').click({ button: 'right' });
  await page.getByRole('menuitem', { name: 'Move to Todo' }).click();
  await expect(page.getByText(/The card was not moved/).first()).toBeVisible();
  await expect(list(page).getByText('Build a shed')).toBeVisible();
  state.refuse = undefined;
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('searchbox', { name: 'Search tickets' }).fill('seeds');
  await expect(list(page).locator('.ticket-open')).toHaveText(['Gather seeds']);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
});

test('hover opens Backlog and Working still asks who will start', async ({ page }, info) => {
  await open(page, info);
  await toggle(page).click();
  await title(page, 'a').hover();
  await page.mouse.down();
  await toggle(page).hover();
  await expect(list(page)).toBeVisible();
  await page.mouse.up();
  await expect(list(page).getByText('Plant beans')).toBeVisible();
  await title(page, 'c').dragTo(lane(page, 'work'));
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await expect(lane(page, 'work').getByText('Build a shed')).toBeVisible();
});

async function history(page: Page, info: TestInfo, project = false, count = 2, size = 50 * (count - 1) + 1) {
  await page.addInitScript(() => {
    class Stream extends EventTarget {
      constructor() {
        super();
        Object.assign(window, { news: this });
      }
      close() {}
    }
    Object.assign(window, { EventSource: Stream });
  });
  const send = (type: string) => page.evaluate(event => {
    const { news } = window as unknown as { news: EventTarget };
    news.dispatchEvent(new MessageEvent(event, { data: JSON.stringify({ ids: ['0', '50'] }) }));
  }, type);
  const rows = Array.from({ length: size }, (_, n) => todoRow(String(n), 'Plan ' + n, { position: 120 - n, backlog: false, mine: !project }));
  await mockTickets(page, project ? [todoRow('mine', 'Mine', { backlog: false })] : rows);
  const path = project ? '**/threads?scope=project' : '**/threads?limit=50';
  const reads: number[] = [];
  await page.route(path + '*', route => {
    const start = Number(new URL(route.request().url()).searchParams.get('cursor'));
    reads.push(start);
    const more = start + 50 < rows.length;
    return route.fulfill({ json: { threads: rows.slice(start, start + 50), has_more: more, next_cursor: more ? String(start + 50) : undefined } });
  });
  await signIn(page, info);
  // A live stream leaves the timed read to every 30 seconds, so it does not mix with the reads a test counts.
  const first = page.waitForResponse('**/threads?limit=50');
  await send('ready');
  await first;
  if (project) await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  for (let i = 1; i < count; i++) await page.getByRole('button', { name: 'Load older tickets' }).click();
  await expect(title(page, String(Math.min(rows.length, count * 50) - 1))).toBeVisible();
  reads.length = 0;
  return { rows, reads, send, second: path + '&cursor=50' };
}

for (const scope of ['Mine', 'Everyone']) test(`history keeps the focused ticket after an insertion in ${scope}`, async ({ page }, info) => {
  const { rows, send } = await history(page, info, scope === 'Everyone', 2, 110);
  const last = title(page, '99');
  await last.focus();
  await expect(last).toBeFocused();
  rows.unshift(todoRow('new', 'New plan', { position: 121, backlog: false, mine: scope === 'Mine' }));
  await send('threads');
  await expect(title(page, 'new')).toBeVisible();
  await expect(last).toBeFocused();
});

for (const scope of ['Mine', 'Everyone']) {
  test(`history keeps the second page when the last ticket moves to the top in ${scope}`, async ({ page }, info) => {
    const { rows, send, reads } = await history(page, info, scope === 'Everyone', 2, 110);
    const focused = title(page, '98');
    await focused.focus();
    const [moved] = rows.splice(99, 1);
    rows.unshift({ ...moved, position: 121, backlog: true });
    await send('threads');
    await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
    await expect(focused).toBeFocused();
    // A refresh that was running during the move may look one page further. The next one must not.
    reads.length = 0;
    await send('threads');
    await expect.poll(() => [...new Set(reads)].sort((a, b) => a - b), { timeout: 10_000 }).toEqual([0, 50]);
  });

  test(`history bounds reads when the last ticket disappears in ${scope}`, async ({ page }, info) => {
    const { rows, send, reads } = await history(page, info, scope === 'Everyone', 2, 500);
    rows.splice(99, 1);
    await send('threads');
    await expect(title(page, '99')).toHaveCount(0);
    await expect(title(page, '100')).toBeVisible();
    // Another refresh may repeat the pages in any order, but never reads more of them.
    await expect.poll(() => [...new Set(reads)].sort((a, b) => a - b)).toEqual([0, 50, 100]);
  });
}

test('history catches a move during a lost connection', async ({ page }, info) => {
  const { rows, send } = await history(page, info);
  await send('error');
  rows[50].backlog = true;
  await send('ready');
  await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
});

test('history keeps both pages on 503 and retries without another event', async ({ page }, info) => {
  const { rows, send, second } = await history(page, info);
  rows[0].backlog = rows[50].backlog = true;
  await page.route(second, route => route.fulfill({ status: 503, json: {} }), { times: 1 });
  const failed = page.waitForResponse(second, { timeout: 4000 });
  await send('ready');
  await failed;
  await expect(title(page, '50')).toBeVisible();
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  await expect(toggle(page)).toHaveAccessibleName('Backlog 2', { timeout: 8000 });
});

test('history drops a hidden ticket without an event', async ({ page }, info) => {
  const { rows, send } = await history(page, info, true);
  await send('error');
  rows.pop();
  await expect(title(page, '50')).toHaveCount(0, { timeout: 8000 });
});

test('history serializes two quick moves in Everyone during a slow read', async ({ page }, info) => {
  const { rows, reads, second, send } = await history(page, info, true);
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  rows[50].backlog = true;
  // Fixed now, so the slow answer holds the first move whenever the request arrives.
  const body = JSON.stringify({ threads: rows.slice(50) });
  await page.route(second, async route => {
    await held;
    await route.fulfill({ contentType: 'application/json', body });
  }, { times: 1 });
  const slow = page.waitForRequest(second, { timeout: 4000 });
  await send('threads');
  await slow;
  rows[50].backlog = false;
  await send('threads');
  release();
  await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0', { timeout: 7000 });
  expect(reads).toEqual([0, 0, 50]);
});

test('history bounds requests under steady news with three pages loaded', async ({ page }, info) => {
  const { reads, send } = await history(page, info, false, 3);
  const details: string[] = [];
  page.on('request', request => { if (/threads\/\d+$/.test(request.url())) details.push(request.url()); });
  await send('ready');
  await expect.poll(() => reads.length).toBeGreaterThan(0);
  for (let i = 0; i < 10; i++) await send('threads');
  await expect.poll(() => reads.length, { timeout: 7000 }).toBeGreaterThanOrEqual(6);
  expect(reads).toEqual([0, 50, 100, 0, 50, 100]);
  expect(details).toEqual([]);
});

for (const sort of ['Priority, highest first', 'Due date, soonest first']) test('automatic order: ' + sort, async ({ page }, info) => {
  const state = await mockTickets(page, [
    todoRow('a', 'Plant beans', { position: 60, backlog: false, priority: 'high', due_date: '2027-01-01' }),
    todoRow('b', 'Gather seeds', { position: 40, backlog: true }),
    todoRow('c', 'Build shed', { position: 20, backlog: true }),
  ]);
  await signIn(page, info);
  await toggle(page).click();
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.locator('#board-sort').click();
  await page.getByRole('option', { name: sort }).click();
  await title(page, 'b').hover();
  await page.mouse.down();
  await title(page, 'a').hover();
  await expect(lane(page, 'todo')).toHaveAttribute('data-drop', 'assign');
  await expect(page.locator('.transfer-gap')).toHaveCount(0);
  await page.mouse.up();
  await expect(lane(page, 'todo').locator('.ticket-open')).toHaveText(['Plant beans', 'Gather seeds']);
  await expect.poll(() => state.fieldPuts[0]?.body).toEqual({ backlog: false });
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect.poll(() => state.fieldPuts[1]?.body).toEqual({ backlog: true });
});

test('a scrolled person filter keeps the lifted row distinct with reduced motion', async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mockTickets(page, [todoRow('other', 'Not mine', { position: 100, backlog: true }),
    ...Array.from({ length: 40 }, (_, n) => todoRow(String(n), 'Plan ' + n, { position: 90 - n, backlog: n > 0, owner_mine: true, owner: 'alice' }))]);
  await signIn(page, info);
  await toggle(page).click();
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.locator('#board-owner-filter').click();
  await page.getByRole('option', { name: 'Me', exact: true }).click();
  await expect(toggle(page)).toHaveAccessibleName('Backlog 39');
  await title(page, '39').hover();
  expect(await list(page).evaluate(el => el.scrollTop)).toBeGreaterThan(0);
  await page.mouse.down();
  await title(page, '0').hover();
  await expect(page.locator('.transfer-gap')).toBeVisible();
  const held = page.locator('.card-ghost');
  await expect(held).toHaveCSS('border-left-width', '1px');
  await expect(held).not.toHaveCSS('border-radius', '0px');
  await expect(held).not.toHaveCSS('box-shadow', 'none');
  await expect(held).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await page.mouse.up();
  await expect(lane(page, 'todo').getByText('Plan 39')).toBeVisible();
});

async function spoken(page: Page, tone: string, text: string) {
  const session = await page.context().newCDPSession(page);
  try {
    await expect.poll(async () => {
      const { nodes } = await session.send('Accessibility.getFullAXTree');
      const live = nodes.find(node => !node.ignored && node.properties?.some(p => p.name === 'live' && p.value.value === tone));
      return nodes.filter(node => node.parentId === live?.nodeId && !node.ignored).map(node => node.name?.value).join(' ');
    }).toContain(text);
  } finally { await session.detach(); }
}

test('the command menu speaks inside its native dialog', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('Control+k');
  await page.getByRole('combobox', { name: 'Search Factory' }).fill('x'.repeat(201));
  await spoken(page, 'polite', 'Use up to 200 characters');
});

test.describe('touch', () => {
  test('phone Backlog draws only the outer focus ring', async ({ page }, info) => {
    await open(page, info, 390);
    await page.keyboard.press('Escape');
    await title(page, 'a').press('Shift+ArrowLeft');
    await expect(list(page).getByText('Plant beans')).toBeVisible();
    await expect(title(page, 'a')).toBeFocused();
    await expect(title(page, 'a')).toHaveCSS('box-shadow', 'none');
    await expect(card(page, 'a')).toHaveCSS('outline-offset', '-2px');
  });
  test.use({ hasTouch: true, isMobile: true });
  test('phone tools fit with large counts and double text', async ({ page }, info) => {
    await page.setViewportSize({ width: 320, height: 720 });
    await mockTickets(page, Array.from({ length: 24 }, (_, n) => todoRow(String(n), 'Plan ' + n, {
      position: 100 - n, backlog: n < 12, status: n < 12 ? 'todo' : 'needs_answer',
    })));
    await signIn(page, info);
    await expect(toggle(page)).toHaveAccessibleName('Backlog 12');
    await expect(page.locator('.waiting-toggle')).toBeVisible();
    await page.evaluate(() => document.documentElement.style.fontSize = '200%');
    const tools = page.locator('.board-tools');
    expect(await tools.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
  });

  test('phone sheet offers Undo and Z and recovers a refused touch move', async ({ page }, info) => {
    const state = await open(page, info, 390);
    const sheet = page.getByRole('dialog', { name: 'Backlog' });
    const undo = page.getByRole('button', { name: 'Undo', exact: true });
    const client = await page.context().newCDPSession(page);
    async function move(id: string, name: string) {
      const source = title(page, id);
      await source.hover();
      const box = (await source.boundingBox())!;
      await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: box.x + 20, y: box.y + box.height / 2 }] });
      const item = page.getByRole('menuitem', { name });
      await expect(item).toBeVisible();
      await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      await item.tap();
    }
    await move('c', 'Move to Todo');
    await undo.tap();
    await expect(toggle(page)).toHaveAccessibleName('Backlog 2');
    for (const key of [false, true]) {
      await move('a', 'Move to Backlog');
      await expect(sheet.getByText('Plant beans')).toBeVisible();
      await expect(sheet.locator('.toast-undo')).toBeVisible();
      await spoken(page, 'polite', 'Moved to Backlog');
      if (key) await page.keyboard.press('z');
      else await undo.tap();
      await expect(sheet.getByText('Plant beans')).toHaveCount(0);
      await spoken(page, 'polite', 'Undone: Moved to Backlog');
      await page.keyboard.press('Escape');
    }
    state.refuse = field => field === 'position' ? 'abort' : undefined;
    await move('a', 'Move to Backlog');
    await expect(sheet.getByText(/The card was not moved/)).toBeVisible();
    await spoken(page, 'assertive', 'The card was not moved');
    await expect(sheet.getByText('Plant beans')).toHaveCount(0);
  });

  for (const width of [390, 820, 1180]) test(`move from Backlog at ${width}`, async ({ page }, info) => {
    await open(page, info, width);
    const sheet = page.getByRole('dialog', { name: 'Backlog' });
    if (width < 941) await expect(sheet).toBeVisible();
    else await expect(sheet).toHaveCount(0);
    const client = await page.context().newCDPSession(page);
    const source = title(page, 'c');
    const face = card(page, 'c').getByRole('button', { name: /Assignee/ });
    expect((await face.boundingBox())!.x).toBeGreaterThan((await source.boundingBox())!.x + 100);
    await source.evaluate(node => Promise.all(node.getAnimations({ subtree: true }).map(item => item.finished)));
    await source.hover();
    const box = (await source.boundingBox())!;
    await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: box.x + 20, y: box.y + box.height / 2 }] });
    const first = page.getByRole('menuitem').first();
    await expect(first).toHaveAccessibleName('Move to Todo');
    if (width >= 941) {
      const dest = (await title(page, 'a').boundingBox())!;
      await client.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: dest.x + 20, y: dest.y + 3 }] });
    }
    await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    if (width < 941) await first.tap();
    await expect(lane(page, 'todo').getByText('Build a shed')).toBeVisible();
    await expect(sheet).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
});

test('create in Backlog and remember the open list', async ({ page }, info) => {
  const state = await open(page, info);
  await page.getByRole('button', { name: 'Add to Backlog', exact: true }).click();
  await page.getByLabel('Ticket title', { exact: true }).fill('Collect rainwater');
  await page.locator('#add-ticket').click();
  await expect(list(page).getByText('Collect rainwater')).toBeVisible();
  expect(state.created[0]).toMatchObject({ backlog: true, start: false });
  await page.reload();
  await expect(list(page).getByText('Collect rainwater')).toBeVisible();
});
