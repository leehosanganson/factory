import type { Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { card, lane, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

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

test('a second viewer sees older tickets move and disappear when access ends', async ({ page, browser }, info) => {
  const rows = Array.from({ length: 51 }, (_, n) => todoRow(String(n), 'Plan ' + n, { position: 100 - n, backlog: false }));
  const other = await browser.newPage({ ignoreHTTPSErrors: true });
  try {
    const edits = await mockTickets(other, rows.slice(50), 'bob');
    await signIn(other, info);
    await mockTickets(page, rows, 'alice');
    await page.route('**/threads?limit=50', route => route.fulfill({ json: { threads: rows.slice(0, 50), has_more: true, next_cursor: 'more' } }));
    await page.route('**/threads?limit=50&cursor=more', route => route.fulfill({ json: { threads: rows.slice(50) } }));
    await signIn(page, info);
    const events = await mockEvents(page);
    await page.reload();
    await page.getByRole('button', { name: 'Load older tickets' }).click();
    await expect(title(page, '50')).toBeVisible();
    await title(other, '50').press('Shift+ArrowLeft');
    await expect.poll(() => edits.fieldPuts.length).toBe(1);
    await events.send(['50']);
    await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
    await page.route('**/threads/50', route => route.fulfill({ status: 503, json: {} }), { times: 1 });
    const failure = page.waitForResponse('**/threads/50');
    await events.send(['50']);
    await failure;
    await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
    await page.route('**/threads/50', route => route.fulfill({ status: 404, json: {} }));
    await events.send(['50']);
    await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  } finally {
    await other.close();
  }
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

test.describe('touch', () => {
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
      if (key) await page.keyboard.press('z');
      else await undo.tap();
      await expect(sheet.getByText('Plant beans')).toHaveCount(0);
      await page.keyboard.press('Escape');
    }
    state.refuse = field => field === 'position' ? 'abort' : undefined;
    await move('a', 'Move to Backlog');
    await expect(sheet.getByText(/The card was not moved/)).toBeVisible();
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
