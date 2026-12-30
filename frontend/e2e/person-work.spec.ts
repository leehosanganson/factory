import type { Page, Route, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { awkwardRows, expectNothingBroken } from './awkward-samples.js';
import { card, lane, mockEvents, mockTickets, self, signIn, todoRow, type Row } from './tickets-mock.js';

function delayedReply() {
  let resolve!: () => void;
  const promise = new Promise<void>(ready => { resolve = ready; });
  return { promise, resolve };
}

const me = { owner: self, owner_mine: true, owner_name: 'Alice Ray' };
const started = { state: 'working', started_at: '2026-12-19T09:00:00Z' };
const ticket = (fields: Partial<Row> = me) => todoRow('herbs', 'Water the herbs', { state: 'todo', position: 100, ...fields });
const title = (page: Page) => card(page, 'herbs').locator('.ticket-open');
const detail = (page: Page) => page.locator('.thread-result');
const start = (page: Page) => detail(page).getByRole('button', { name: 'Start', exact: true });
const complete = (page: Page) => detail(page).getByRole('button', { name: 'Complete', exact: true });
const inLane = (page: Page, id: string) => expect(lane(page, id)).toContainText('Water the herbs');
const said = (page: Page, words: string) => expect(page.locator('[aria-live]').filter({ hasText: words }).first()).toBeAttached();

async function open(page: Page, info: TestInfo, row = ticket(), rest: Row[] = [], intercept?: (route: Route) => Promise<void>) {
  const state = await mockTickets(page, [row, ...rest], self);
  const writes: boolean[] = [];
  await page.route('**/ui/api/v1/threads/herbs/working', async route => {
    const request = route.request();
    expect(request.method()).toBe('PUT');
    const { working } = request.postDataJSON();
    expect(request.postDataJSON()).toEqual({ working: expect.any(Boolean), shown: expect.objectContaining({ step: '', agent: '' }) });
    writes.push(working);
    if (intercept) return intercept(route);
    if (working) Object.assign(row, me, started);
    else { delete row.started_at; row.state = 'todo'; }
    row.updated_at = new Date().toISOString();
    await route.fulfill({ json: { id: row.id, owner: row.owner, owner_name: row.owner_name, owner_mine: row.owner_mine } });
  });
  await page.route('**/ui/api/v1/threads/herbs/entries**', route => route.fulfill({ json: { entries: [] } }));
  await signIn(page, info);
  await expect(title(page)).toBeVisible();
  return { state, writes };
}

test('start an unowned ticket, move back from its menu and complete from Working', async ({ page }, info) => {
  const { state, writes } = await open(page, info, ticket({}));
  await title(page).click();
  await start(page).dblclick();
  await expect(detail(page).locator('.ticket-state')).toHaveText('Working');
  await expect(detail(page).locator('.state-working')).toHaveCSS('animation-name', 'none');
  await expect(page.locator('#thread-assignee')).toContainText('Alice Ray');
  await expect(complete(page)).toBeEnabled();
  expect(state.completes).toEqual([]);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByText('Move to Todo', { exact: true }).click();
  await expect(start(page)).toBeEnabled();
  await expect(page.locator('#thread-assignee')).toContainText('Alice Ray');
  await start(page).click();
  await complete(page).click();
  await expect(detail(page).locator('.ticket-state')).toHaveText('Done');
  expect(writes).toEqual([true, false, true]);
  expect(state.completes).toEqual(['herbs']);
});

test('ticket More keeps the opening assignment across a takeover', async ({ page }, info) => {
  const row = { ...ticket({ ...me, ...started }), owner_revision: 7 };
  await mockTickets(page, [row], self);
  const events = await mockEvents(page);
  await page.route('**/ui/api/v1/threads/herbs/working', route => route.fulfill({ status: 409, json: { error: { code: 'step_changed' } } }));
  await page.route('**/ui/api/v1/threads/herbs/entries**', route => route.fulfill({ json: { entries: [] } }));
  await signIn(page, info);
  await title(page).click();
  const more = page.getByRole('button', { name: 'More actions' });
  await more.press('ArrowDown');
  await expect(page.getByText('Move to Todo', { exact: true })).toBeFocused();
  Object.assign(row, { owner: 'bob', owner_name: 'Bob Lee', owner_mine: false, owner_revision: 8, updated_at: new Date().toISOString() });
  await events.send([row.id]);
  await expect(page.locator('#thread-assignee')).toContainText('Bob Lee');
  const put = page.waitForRequest('**/threads/herbs/working');
  await page.keyboard.press('Enter');
  expect((await put).postDataJSON()).toEqual({ working: false, shown: { owner: self, agent: '', step: '', revision: 7 } });
  await expect(page.locator('.action-toast')).toContainText('This ticket has changed.');
  await expect(detail(page).locator('.ticket-state')).toHaveText('Working');
});

test('keyboard moves both ways with focus and announcements; an agent cannot move back', async ({ page }, info) => {
  const { writes } = await open(page, info, ticket(), [todoRow('run', 'Write a note', { position: 1, status: 'in_progress', agent: 'Codex' })]);
  await title(page).press('Shift+ArrowRight');
  await inLane(page, 'work');
  await said(page, 'Moved to Working');
  await expect(title(page)).toBeFocused();
  await page.keyboard.press('Shift+ArrowLeft');
  await inLane(page, 'todo');
  await said(page, 'Moved to Todo');
  await card(page, 'run').locator('.ticket-open').press('Shift+ArrowLeft');
  await expect(lane(page, 'work')).toContainText('Write a note');
  expect(writes).toEqual([true, false]);
});

test('unowned: picking yourself starts in one call and explains a filtered card disappearing', async ({ page }, info) => {
  const { writes, state } = await open(page, info, ticket({}));
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.locator('#board-owner-filter').click();
  await page.getByRole('option', { name: 'No owner' }).click();
  await page.keyboard.press('Escape');
  await title(page).press('Shift+ArrowRight');
  await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
  await expect(title(page)).toHaveCount(0);
  await expect(page.locator('.action-toast')).toContainText('Moved to Working');
  expect(writes).toEqual([true]);
  expect(state.ownerPuts).toEqual([]);
});

test('another person stays in Todo, then an agent starts', async ({ page }, info) => {
  const { writes, state } = await open(page, info, ticket({}));
  await title(page).press('Shift+ArrowRight');
  await page.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
  await expect(page.locator('#assignee-herbs')).toHaveAccessibleName(/Bob Lee/);
  await inLane(page, 'todo');
  await title(page).press('Shift+ArrowRight');
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await inLane(page, 'work');
  expect(state.agentPuts).toHaveLength(1);
  expect(writes).toEqual([]);
});

test('assigning an agent to started work replaces the person with the running agent', async ({ page }, info) => {
  await open(page, info, ticket({ ...me, ...started }));
  await page.locator('#assignee-herbs').click();
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await expect(card(page, 'herbs').locator('[data-live=true]')).toBeVisible();
  await expect(card(page, 'herbs').getByRole('button', { name: /^Stop:/ })).toBeVisible();
});

test('a teammate who can only read sees Working without controls', async ({ page }, info) => {
  const row = ticket({ ...started, mine: false, owner: 'bob', owner_name: 'Bob Lee' });
  await open(page, info, row);
  await inLane(page, 'work');
  await expect(card(page, 'herbs').getByRole('link', { name: 'Bob Lee' })).toBeVisible();
  await expect(card(page, 'herbs').locator('.card-tools')).toHaveCount(0);
  await title(page).click();
  await expect(detail(page).locator('.ticket-state')).toHaveText('Working');
  await expect(detail(page).getByRole('button', { name: /^(Start|Complete|Stop|More actions|Send back)$/ })).toHaveCount(0);
});

test('slow start is immediate, a second press does nothing and a later reassignment wins', async ({ page }, info) => {
  const row = ticket();
  const gate = delayedReply();
  const { writes } = await open(page, info, row, [], async route => {
    await gate.promise;
    await route.fulfill({ json: { id: row.id, ...me } });
  });
  await title(page).click();
  await start(page).dblclick();
  await expect(detail(page).locator('.ticket-state')).toHaveText('Working');
  await expect(complete(page)).toBeDisabled();
  Object.assign(row, { owner: 'bob', owner_name: 'Bob Lee', owner_mine: false, updated_at: new Date().toISOString() });
  await expect(page.locator('#thread-assignee')).toContainText('Bob Lee', { timeout: 9000 });
  gate.resolve();
  await expect(complete(page)).toBeEnabled();
  await expect(detail(page).locator('.ticket-state')).toHaveText('Todo');
  await expect(start(page)).toHaveCount(0);
  expect(writes).toEqual([true]);
});

for (const failure of ['offline', 'owned_by_other', 'not_plain', 'not_found']) test(`rollback: ${failure}`, async ({ page }, info) => {
  const gate = delayedReply();
  const { writes } = await open(page, info, ticket(), [], async route => {
    await gate.promise;
    if (failure === 'offline') return route.abort('failed');
    await route.fulfill({ status: failure === 'not_found' ? 404 : 409, json: { error: { code: failure, message: 'Refused.' } } });
  });
  await title(page).press('Shift+ArrowRight');
  await inLane(page, 'work');
  await title(page).press('Shift+ArrowLeft');
  gate.resolve();
  await inLane(page, 'todo');
  await expect(page.locator('.action-toast')).toContainText(failure === 'offline' ? 'connection' : failure === 'owned_by_other' ? 'Someone else' : 'changed');
  expect(writes).toEqual([true]);
});

const shots = process.env.SHOTS;
for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) test.describe(`${width}`, () => {
  const touch = width < 1200;
  test.use({ viewport: { width, height }, hasTouch: touch });
  for (const colorScheme of ['light', 'dark'] as const) test(`drag, crowded Working lane, menu and ticket in ${colorScheme}`, async ({ page }, info) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const crowded = awkwardRows().filter(row => ['started', 'work', 'queued'].includes(row.id));
    crowded.forEach((row, index) => { row.position = 80 - index; });
    crowded[1].title = 'Write to the suppliers';
    crowded[2].title = 'Order the summer signs';
    const { writes } = await open(page, info, ticket({ ...me, task: 'Water the herbs\nCheck the soil in the window boxes first.', due_date: '2026-12-01' }), crowded);
    const shot = async (name: string) => { if (shots) await page.screenshot({ path: `${shots}/${name}-${width}-${colorScheme}.png` }); };
    const from = (await card(page, 'herbs').locator('.ticket-label').boundingBox())!;
    const x = from.x + from.width / 2, y = from.y + from.height / 2;
    if (touch) {
      const client = await page.context().newCDPSession(page);
      await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] });
      const move = page.getByRole('menuitem', { name: 'Move to Working' });
      await expect(move).toBeVisible();
      await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      expect(await page.evaluate(() => getSelection()?.toString())).toBe('');
      // The menu stays open once the finger has lifted.
      await expect(card(page, 'herbs').locator('.ticket-open')).not.toBeFocused();
      await shot('menu');
      await move.click();
    } else {
      await page.mouse.move(x, y);
      await page.mouse.down();
      await page.mouse.move(x, y + 20);
      await expect(page.locator('.card-ghost')).toBeVisible();
      const to = (await lane(page, 'work').boundingBox())!;
      await page.mouse.move(Math.min(to.x + to.width / 2, width - 85), to.y + 60);
      await expect(lane(page, 'work')).toHaveAttribute('data-drop', 'assign');
      await shot('drag');
      await page.mouse.up();
    }
    await inLane(page, 'work');
    await said(page, 'Moved to Working');
    await expect(card(page, 'started').locator('.ticket-due.is-overdue')).toBeVisible();
    await expect(card(page, 'started').locator('.live-step, [data-live=true]')).toHaveCount(0);
    await expect(card(page, 'started').locator('.assignee-trigger')).toBeVisible();
    await expectNothingBroken(page, '.ticket-lane');
    await lane(page, 'work').evaluate(el => el.scrollIntoView({ inline: 'center', block: 'nearest' }));
    await shot('board');
    await title(page).focus();
    await page.keyboard.press('Tab');
    await card(page, 'herbs').getByRole('button', { name: 'More' }).press('Enter');
    await expect(page.getByRole('menuitem', { name: /Stop|Send back/ })).toHaveCount(0);
    await page.getByRole('menuitem', { name: 'Move to Todo' }).click();
    await inLane(page, 'todo');
    await title(page).click();
    await expect(start(page)).toBeEnabled();
    await shot('todo');
    await start(page).click();
    await expect(complete(page)).toBeEnabled();
    await expect(detail(page).locator('.ticket-state')).toHaveText('Working');
    await expectNothingBroken(page, '.thread-result');
    await shot('started');
    expect(writes).toEqual([true, false, true]);
  });
});
