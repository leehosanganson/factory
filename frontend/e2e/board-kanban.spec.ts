import type { Locator, Page, TestInfo } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { colour } from './colours.js';
import { openAccount } from './controls.js';
import { expect, test } from './fixture.js';
import { card, lane, lanes, mockEvents, mockTickets, self, signIn, todoRow, type Row } from './tickets-mock.js';

// The movable board against mocked routes: the server's own rules (who may write, respacing) have their Go tests.
const laptop = { width: 1440, height: 900 };
const phone = { width: 390, height: 844 };
const boardRows = (): Row[] => [
  todoRow('a', 'Alpha', { position: 50 }),
  todoRow('b', 'Bravo', { position: 40, priority: 'high', labels: ['Design', 'Q1', 'Launch'], due_date: '2027-03-01' }),
  todoRow('c', 'Charlie', { position: 30, labels: ['Ops'] }),
  todoRow('w', 'Whiskey', { position: 20, status: 'in_progress', assigned_agent: 'codex', agent: 'Codex' }),
  todoRow('r', 'Romeo', { position: 10, status: 'done', priority: 'low' }),
];
const order = (page: Page, id = 'todo') => lane(page, id).locator('.request-card:not(.card-ghost) .ticket-open').allTextContents();
const said = (page: Page, words: string) => expect(page.locator('[aria-live]').filter({ hasText: words }).first()).toBeAttached();

async function open(page: Page, info: TestInfo, rows = boardRows(), size = laptop, routes?: () => Promise<void>) {
  await page.setViewportSize(size);
  const state = await mockTickets(page, rows);
  await routes?.();
  await signIn(page, info);
  await expect(card(page, rows[0].id)).toBeVisible();
  return state;
}
async function middle(target: Locator) {
  const box = (await target.boundingBox())!;
  return { x: box.x + box.width / 2, y: box.y + box.height / 2, top: box.y + 4, bottom: box.y + box.height - 4 };
}
async function lift(page: Page, id: string) {
  // The DOM order changes before the slide ends. A stale centre can land in the gap between cards.
  await card(page, id).evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
  const from = await middle(card(page, id));
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  await page.mouse.move(from.x + 4, from.y + 10, { steps: 3 });
}

for (const cancel of [true, false]) test(`offscreen drag returns to the card (Escape: ${cancel})`, async ({ page }, info) => {
  await open(page, info, [...boardRows(), ...Array.from({ length: 30 }, (_, i) => todoRow('more' + i, 'Extra ' + i, { position: 29 - i }))]);
  const title = card(page, 'a').locator('.ticket-open');
  await lift(page, 'a');
  await page.evaluate(() => window.scrollTo(0, 700));
  await expect(title).not.toBeInViewport();
  const review = await middle(lane(page, 'finished'));
  await page.mouse.move(review.x, 300);
  if (cancel) await page.keyboard.press('Escape');
  await page.mouse.up();
  await expect(title).toBeFocused();
  await expect(title).toBeInViewport({ ratio: 1 });
});

for (const sort of ['Priority, highest first', 'Due date, soonest first']) test(`sorted lane changes still work: ${sort}`, async ({ page }, info) => {
  await page.setViewportSize(laptop);
  const state = await mockTickets(page, boardRows(), self);
  const writes: boolean[] = [];
  await page.route('**/ui/api/v1/threads/*/working', async route => {
    const id = route.request().url().split('/').at(-2)!;
    const { working } = route.request().postDataJSON();
    writes.push(working);
    const owner = { id, owner: self, owner_mine: true, owner_name: 'Alice Ray' };
    Object.assign(state.rows.find(row => row.id === id)!, owner, working ? { state: 'working', started_at: new Date().toISOString() } : { state: 'todo', started_at: undefined });
    await route.fulfill({ json: owner });
  });
  await signIn(page, info);
  await page.locator('.filter-button').click();
  await page.locator('#board-sort').click();
  await page.getByRole('option', { name: sort }).click();
  await page.keyboard.press('Escape');
  await card(page, 'a').locator('.ticket-open').press('Shift+ArrowUp');
  await expect(page.locator('.action-toast')).toContainText('Sort by Manual to reorder cards.');
  for (const [id, method] of [['a', 'keyboard'], ['b', 'drag'], ['c', 'menu']]) {
    const ticket = card(page, id);
    for (const working of [true, false]) {
      if (method === 'keyboard') {
        await ticket.locator('.ticket-open').press(working ? 'Shift+ArrowRight' : 'Shift+ArrowLeft');
      } else if (method === 'drag') {
        await lift(page, id);
        const target = await middle(card(page, working ? 'w' : 'a'));
        await page.mouse.move(target.x, target.y);
        await page.mouse.up();
      } else {
        // The cards slide to their new places after a move, so the pointer waits until this one stands still.
        await page.waitForFunction(() => !document.getAnimations().some(one => one.playState === 'running' && one.effect?.getComputedTiming().iterations !== Infinity));
        await ticket.hover();
        await ticket.getByRole('button', { name: 'More' }).click();
        await expect(page.getByRole('menuitem', { name: /Move (up|down|to top|to bottom)/ })).toHaveCount(0);
        await page.getByRole('menuitem', { name: working ? 'Move to Working' : 'Move to Todo' }).click();
      }
      if (working) {
        await expect(page.locator(`#assignee-${id}`)).toHaveAttribute('aria-expanded', 'true');
        await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
      }
      await expect(lane(page, working ? 'work' : 'todo').locator(`[data-thread-id="${id}"]`)).toBeVisible();
      await expect(page.locator('.action-toast')).toContainText(working ? 'Moved to Working' : 'Moved to Todo');
    }
  }
  expect(writes).toEqual([true, false, true, false, true, false]);
  expect(state.fieldPuts).toEqual([]);
});

for (const method of ['More', 'keyboard', 'drag', 'face']) test('assignment across a refresh: ' + method, async ({ page }, info) => {
  await page.setViewportSize(laptop);
  const rows = boardRows();
  const face = method === 'face';
  const row = rows[face ? 3 : 0];
  if (face) Object.assign(row, { active_step: 'build', ticket_turn: 'build', owner: 'bob', owner_revision: 1 });
  const state = await mockTickets(page, rows, self);
  const events = await mockEvents(page);
  state.refuse = () => ({ status: 409, code: 'step_changed' });
  await signIn(page, info);
  const ticket = card(page, row.id);
  await expect(ticket).toBeVisible();
  if (face) await ticket.getByRole('button', { name: /Assignee: Codex/ }).click();
  if (method === 'More') {
    await ticket.hover();
    await ticket.getByRole('button', { name: 'More' }).click();
  }
  if (method === 'keyboard') await ticket.locator('.ticket-open').press('Shift+ArrowRight');
  if (method === 'drag') await lift(page, row.id);
  Object.assign(row, { assigned_agent: 'claude', owner_revision: 2, title: 'Updated', updated_at: new Date().toISOString() });
  if (face) Object.assign(row, { active_step: 'check', ticket_turn: 'check', owner: self, owner_mine: true });
  const read = page.waitForResponse('**/ui/api/v1/threads?limit=50');
  await events.send([row.id]);
  await read;
  if (method === 'drag') {
    const target = await middle(card(page, 'w'));
    await page.mouse.move(target.x, target.y);
    await page.mouse.up();
  }
  await expect(ticket).toContainText('Updated');
  if (method === 'More') await page.getByRole('menuitem', { name: 'Move to Working' }).click();
  const put = page.waitForRequest('**/ui/api/v1/threads/*/agent');
  await page.getByRole('menuitemradio', { name: face ? 'No one' : 'Codex', exact: true }).click();
  await expect(page.locator('.action-toast')).toContainText('The step changed.');
  expect((await put).postDataJSON().shown).toEqual(face
    ? { agent: 'codex', owner: 'bob', step: 'build', revision: 1 }
    : { agent: '', owner: '', step: '', revision: 0 });
  await expect(ticket.getByRole('button', { name: /Assignee: Claude Code/ })).toBeVisible();
});

test('More reorders in the current lane after a refresh', async ({ page }, info) => {
  await page.setViewportSize(laptop);
  const rows = boardRows();
  const state = await mockTickets(page, rows);
  const events = await mockEvents(page);
  await signIn(page, info);
  await card(page, 'a').hover();
  await card(page, 'a').getByRole('button', { name: 'More' }).click();
  await expect(page.getByRole('menuitem', { name: 'Move to Working' })).toBeVisible();
  Object.assign(rows[0], { status: 'in_progress', updated_at: new Date().toISOString() });
  await events.send(['a']);
  await expect.poll(() => order(page, 'work')).toEqual(['Alpha', 'Whiskey']);
  await page.getByRole('menuitem', { name: 'Move down' }).click();
  await expect.poll(() => state.fieldPuts).toEqual([{ id: 'a', field: 'position', body: { above: 'w', below: null } }]);
  await expect.poll(() => order(page, 'work')).toEqual(['Whiskey', 'Alpha']);
});

test('More offers no reorder after a refresh filters the card out', async ({ page }, info) => {
  await page.setViewportSize(laptop);
  const rows = boardRows();
  rows[1].title = 'Alpha two';
  await mockTickets(page, rows);
  const events = await mockEvents(page);
  await signIn(page, info);
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('Alpha');
  await card(page, 'a').hover();
  await card(page, 'a').getByRole('button', { name: 'More' }).click();
  const down = page.getByRole('menuitem', { name: 'Move down' });
  await expect(down).toBeVisible();
  Object.assign(rows[0], { title: 'Echo', task: 'Echo', updated_at: new Date().toISOString() });
  await events.send(['a']);
  await expect(card(page, 'a')).toHaveCount(0);
  await expect(down).toHaveCount(0);
  await expect(page.getByRole('menuitem', { name: 'Move to bottom' })).toHaveCount(0);
});

test('drags a card into a gap its own size, and Z puts it back', async ({ page }, info) => {
  const state = await open(page, info);
  expect(await order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
  // The first Todo card slides in independently of the lane.
  await lane(page, 'todo').evaluate(element => Promise.all(element.getAnimations({ subtree: true }).map(animation => animation.finished)));
  const top = await middle(card(page, 'a'));
  const first = (await card(page, 'a').boundingBox())!;
  await lift(page, 'c');
  await page.mouse.move(top.x, top.top, { steps: 5 });
  // The gap opens at the top of the lane at the card's own size, and the card it pushes down is not marked.
  const slot = page.locator('.request-card.is-moving');
  await expect.poll(async () => Math.abs((await slot.boundingBox())!.y - first.y)).toBeLessThan(1);
  const gap = (await slot.boundingBox())!;
  await expect.poll(async () => (await card(page, 'a').boundingBox())!.y).toBeGreaterThanOrEqual(gap.y + gap.height);
  await page.mouse.move(top.x, top.top + 60, { steps: 5 });
  await page.mouse.move(top.x, top.top, { steps: 5 });
  const edges = await page.evaluate(() => [...document.querySelectorAll('.ticket-board .request-card:not(.card-ghost)')].map((element) => getComputedStyle(element).borderColor));
  expect(new Set(edges).size).toBe(2);
  // The card in the hand is the card itself, at its own size.
  const ghost = (await page.locator('.card-ghost').boundingBox())!;
  expect([ghost.width, ghost.height]).toEqual([gap.width, gap.height]);
  await page.mouse.up();
  await expect.poll(() => order(page)).toEqual(['Charlie', 'Alpha', 'Bravo']);
  await expect(page.locator('.request-peek')).toHaveCount(0);
  await expect.poll(() => state.fieldPuts).toEqual([{ id: 'c', field: 'position', body: { above: null, below: 'a' } }]);
  await said(page, 'Moved to 1 of 3 in Todo');
  await page.keyboard.press('z');
  await expect.poll(() => order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
  // A plain click after a drag still opens the card.
  await card(page, 'a').click();
  await expect(page.locator('.request-peek')).toBeVisible();
});

test('shows a move at once and takes it back with a message when the server refuses', async ({ page }, info) => {
  const state = await open(page, info);
  let answer = () => {};
  await page.route('**/ui/api/v1/threads/*/position', async (route) => {
    await new Promise<void>((done) => { answer = done; });
    await route.fallback();
  });
  state.refuse = (write) => write === 'position' ? { status: 409, code: 'conflict' } : undefined;
  await lift(page, 'a');
  const low = await middle(card(page, 'c'));
  await page.mouse.move(low.x, low.bottom, { steps: 5 });
  await page.mouse.up();
  await expect.poll(() => order(page)).toEqual(['Bravo', 'Charlie', 'Alpha']);
  answer();
  await expect(page.locator('.action-toast')).toContainText('The card was not moved. Try again.');
  await expect.poll(() => order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
});

test('the keyboard follows the pipeline on a tablet and puts questions first on a phone', async ({ page }, info) => {
  const rows = [...boardRows(), todoRow('q', 'Question', { status: 'needs_answer' })];
  await open(page, info, rows, { width: 820, height: 1180 });
  await expect(lanes(page)).toHaveText(['Todo', 'Working', 'Needs you', 'Ready to review']);
  for (const [from, to] of [['c', 'w'], ['w', 'q'], ['q', 'r']]) {
    await card(page, from).locator('.ticket-open').focus();
    const next = card(page, to).locator('.ticket-open');
    for (let i = 0; i < 8 && !await next.evaluate(el => el === document.activeElement); i++) await page.keyboard.press('Tab');
    await expect(next).toBeFocused();
  }
  await page.setViewportSize(phone);
  await expect(lanes(page)).toHaveText(['Needs you', 'Todo', 'Working', 'Ready to review']);
});

test('dragging a ticket to the edge and back reveals Working on a tablet', async ({ page }, info) => {
  await open(page, info, boardRows(), { width: 820, height: 1180 });
  const track = page.locator('.ticket-lanes');
  const box = (await track.boundingBox())!;
  await lift(page, 'a');
  await page.mouse.move(box.x + box.width - 8, box.y + 60, { steps: 5 });
  await expect.poll(() => track.evaluate(el => el.scrollLeft)).toBeGreaterThan(360);
  await page.mouse.move(box.x + 8, box.y + 60, { steps: 5 });
  await expect.poll(() => track.evaluate(el => el.scrollLeft)).toBe(0);
  const work = await middle(card(page, 'w'));
  await page.mouse.move(work.x, work.y);
  await expect(lane(page, 'work')).toHaveAttribute('data-drop', 'assign');
  await page.mouse.up();
  await expect(page.locator('#assignee-a')).toHaveAttribute('aria-expanded', 'true');
});

test('dropping on Working opens the assignee list and other lanes are refused', async ({ page }, info) => {
  const state = await open(page, info);
  await lift(page, 'a');
  const work = await middle(card(page, 'w'));
  await page.mouse.move(work.x, work.y, { steps: 5 });
  await expect(lane(page, 'work')).toHaveAttribute('data-drop', 'assign');
  await page.mouse.up();
  await expect(page.locator('#assignee-a')).toHaveAttribute('aria-expanded', 'true');
  expect(state.agentPuts).toEqual([]);
  await page.keyboard.press('Escape');
  await lift(page, 'a');
  const review = await middle(card(page, 'r'));
  await page.mouse.move(review.x, review.y, { steps: 5 });
  await page.mouse.up();
  await expect(page.locator('.action-toast')).toContainText('A card moves to Ready to review when its work is finished.');
  expect(await order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
  // Escape gives up a drag.
  await lift(page, 'a');
  const low = await middle(card(page, 'c'));
  await page.mouse.move(low.x, low.bottom, { steps: 5 });
  await page.keyboard.press('Escape');
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await page.mouse.up();
  expect(state.fieldPuts).toEqual([]);
  await expect(page.locator('.request-peek')).toHaveCount(0);
});

test('moves cards from the keyboard and keeps focus on the card', async ({ page }, info) => {
  const state = await open(page, info);
  const button = page.locator('[data-thread-id="a"]');
  await button.focus();
  await page.keyboard.press('Shift+ArrowUp');
  await said(page, 'Already at the top');
  await page.keyboard.press('Shift+ArrowDown');
  await page.keyboard.press('Shift+ArrowDown');
  await expect.poll(() => order(page)).toEqual(['Bravo', 'Charlie', 'Alpha']);
  await said(page, 'Moved to 3 of 3 in Todo');
  await expect(button).toBeFocused();
  await expect.poll(() => state.fieldPuts.map((put) => put.body)).toEqual([{ above: 'b', below: 'c' }, { above: 'c', below: null }]);
  await page.keyboard.press('Shift+ArrowRight');
  await expect(page.locator('#assignee-a')).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Escape');
  await page.locator('[data-thread-id="r"]').focus();
  await page.keyboard.press('Shift+ArrowLeft');
  await expect(page.locator('.action-toast')).toContainText('A card moves to Needs you when the work needs you.');
});

// A card shows the first one or two labels that fit, which depends on the letter widths of the computer. It counts the
// rest, and its tip names them all when it leaves out one of the first two.
async function expectLabels(page: Page, id: string, labels: string[]) {
  const chips = card(page, id).locator('.label-chip:visible');
  const more = card(page, id).locator('.label-more:visible .visually-hidden');
  await expect.poll(async () => [...await chips.allTextContents(), ...(await more.allTextContents()).flatMap((rest) => rest.split(', '))]).toEqual(labels);
  expect((await card(page, id).locator('.ticket-labels').boundingBox())!.width, 'the labels are in view').toBeGreaterThan(40);
  if (await chips.count() < 2) await expect(card(page, id).locator('.ticket-open')).toHaveAttribute('title', new RegExp('Labels: ' + labels.join(', ')));
}

test('sets priority and labels from the card menu, the shortcuts and the sheet', async ({ page }, info) => {
  // Wide enough for a label on every card, in every browser's letter widths.
  const state = await open(page, info, boardRows(), { width: 1600, height: 900 });
  await expect(card(page, 'b').getByRole('img', { name: 'High priority' })).toBeVisible();
  await expectLabels(page, 'b', ['Design', 'Q1', 'Launch']);
  await card(page, 'a').hover();
  await card(page, 'a').getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Priority' }).click();
  await page.getByRole('menuitemradio', { name: 'Urgent' }).click();
  await expect(card(page, 'a').getByRole('img', { name: 'Urgent priority' })).toBeVisible();
  await expect(page.locator('[data-thread-id="a"]')).toBeFocused();
  await page.keyboard.press('l');
  const field = page.getByRole('combobox', { name: 'Find or create a label' });
  await expect(field).toBeFocused();
  await field.fill('ops');
  await page.keyboard.press('Enter');
  await field.fill('Brand new');
  await expect(page.getByRole('option', { name: 'Create “Brand new”' })).toBeVisible();
  await page.keyboard.press('Enter');
  await expectLabels(page, 'a', ['Ops', 'Brand new']);
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-thread-id="a"]')).toBeFocused();
  await expect.poll(() => state.fieldPuts.map((put) => put.body)).toEqual([{ priority: 'urgent' }, { labels: ['Ops'] }, { labels: ['Ops', 'Brand new'] }]);
  await card(page, 'a').click();
  const sheet = page.locator('.request-peek');
  await sheet.getByRole('button', { name: 'Urgent priority' }).click();
  await page.getByRole('menuitemradio', { name: 'No priority' }).click();
  await expect(sheet.getByRole('button', { name: 'Set priority' })).toBeFocused();
  await sheet.getByRole('button', { name: 'Edit labels' }).click();
  await page.getByRole('option', { name: 'Ops' }).click();
  await expect(sheet.locator('.mark-label')).toHaveText(['Brand new']);
  // A refused change goes back and says so.
  state.refuse = (write) => write === 'labels' ? { status: 403, code: 'forbidden' } : undefined;
  await page.getByRole('option', { name: 'Brand new' }).click();
  await expect(page.locator('.action-toast')).toContainText('The labels were not saved. Try again.');
  await expect(sheet.locator('.mark-label')).toHaveText(['Brand new']);
});

test('sets a priority inside the modal sheet with the keyboard', async ({ page }, info) => {
  await open(page, info, boardRows(), { width: 1000, height: 800 });
  await card(page, 'b').click();
  const sheet = page.locator('.request-peek');
  await sheet.getByRole('button', { name: 'High priority' }).press('Enter');
  await expect(page.getByRole('menuitemradio', { name: 'High' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(sheet.getByRole('button', { name: 'Medium priority' })).toBeFocused();
  await page.keyboard.press('Enter');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menuitemradio')).toHaveCount(0);
  await expect(sheet).toBeVisible();
});

test('filters by priority and label, and sorts; dragging within a sorted lane says why ordering is off', async ({ page }, info) => {
  const state = await open(page, info);
  const choose = async (field: string, name: string) => {
    await page.getByRole('combobox', { name: field, exact: true }).or(page.locator('.board-owner', { hasText: field }).getByRole('button')).first().click();
    await page.getByRole('option', { name, exact: true }).click();
  };
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await choose('Priority', 'High');
  await expect(page.locator('.request-card')).toHaveCount(1);
  await choose('Priority', 'Any priority');
  await choose('Label', 'Ops');
  await expect(page.locator('.request-card .ticket-open')).toHaveText(['Charlie']);
  await page.getByRole('button', { name: 'Clear filters' }).click();
  if (!await page.locator('#board-filters').isVisible()) await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await choose('Sort', 'Priority, highest first');
  await expect.poll(() => order(page)).toEqual(['Bravo', 'Alpha', 'Charlie']);
  await page.keyboard.press('Escape');
  await lift(page, 'a');
  await expect(page.locator('.card-ghost')).toContainText('Alpha');
  await page.mouse.up();
  await expect(page.locator('.action-toast')).toContainText('Sort by Manual to reorder cards.');
  await expect(page.locator('.request-peek')).toHaveCount(0);
  expect(state.fieldPuts).toEqual([]);
});

test('leaves out the label filter while no card has a label', async ({ page }, info) => {
  const state = await open(page, info, boardRows().map((row) => ({ ...row, labels: undefined })));
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await expect(page.locator('label[for="board-priority-filter"]')).toBeVisible();
  await expect(page.locator('label[for="board-label-filter"]')).toHaveCount(0);
  state.rows = boardRows();
  await expect(page.locator('label[for="board-label-filter"]')).toBeVisible({ timeout: 9000 });
});

test('keeps a refused ticket after the field closes, and Retry sends the same key', async ({ page }, info) => {
  const state = await open(page, info, boardRows().filter((row) => row.status !== 'todo'), { width: 1000, height: 800 });
  // Below four lanes an empty Todo is hidden, so one ticket brings its add button.
  state.rows = [todoRow('t', 'Tango', { position: 90 }), ...state.rows];
  await expect(page.getByRole('button', { name: 'Add to Todo' })).toBeVisible({ timeout: 9000 });
  const keys: (string | undefined)[] = [];
  let fail = () => {};
  await page.route('**/ui/api/v1/threads', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    keys.push(route.request().headers()['idempotency-key']);
    if (keys.length > 1) return route.fallback();
    await new Promise<void>((done) => { fail = done; });
    await route.abort();
  });
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await page.keyboard.type('Uniform');
  await page.keyboard.press('Enter');
  await expect.poll(() => keys.length).toBe(1);
  // The field closes and the lane empties while the ticket is on its way; the failure still shows.
  await page.keyboard.press('Escape');
  await expect(page.locator('.quick-add')).toHaveCount(0);
  state.rows = state.rows.filter((row) => row.id !== 't');
  fail();
  const failed = page.getByRole('list', { name: 'Tickets not added' });
  await expect(failed).toContainText('Uniform');
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await expect(failed).toContainText('Uniform');
  await page.keyboard.press('Escape');
  await failed.getByRole('button', { name: 'Retry' }).click();
  await expect.poll(() => order(page)).toEqual(['Uniform']);
  await expect(failed).toHaveCount(0);
  expect(keys).toHaveLength(2);
  expect(keys[0]).toBeTruthy();
  expect(keys[1]).toBe(keys[0]);
});

test('adds tickets one after another from the head of Todo', async ({ page }, info) => {
  const state = await open(page, info, boardRows().filter((row) => row.status !== 'todo'));
  await expect(lanes(page).first()).toHaveText('Todo');
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  const field = page.getByRole('textbox', { name: 'Title' });
  await expect(field).toBeFocused();
  await page.keyboard.type('First');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Second');
  await page.keyboard.press('Enter');
  await expect.poll(() => order(page)).toEqual(['Second', 'First']);
  await expect(field).toBeFocused();
  expect(state.created).toMatchObject([{ task: 'First', start: false }, { task: 'Second', start: false }]);
  await page.route('**/ui/api/v1/threads', (route) => route.request().method() === 'POST' ? route.abort() : route.fallback(), { times: 1 });
  await page.keyboard.type('Third');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Half typed');
  const failed = page.locator('.failed-tickets');
  await expect(failed).toContainText('Third');
  await failed.getByRole('button', { name: 'Retry' }).click();
  await expect.poll(() => order(page)).toContain('Third');
  await expect(field).toHaveValue('Half typed');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Add to Todo' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(field).toHaveValue('Half typed');
});

test('follows ticket events without moving a dragged card or losing typed text', async ({ page }, info) => {
  let events!: Awaited<ReturnType<typeof mockEvents>>;
  const state = await open(page, info, boardRows(), laptop, async () => { events = await mockEvents(page); });
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await page.keyboard.type('Half typed');
  state.rows = [todoRow('d', 'Delta', { position: 60 }), ...state.rows];
  await events.send(['d']);
  await expect(card(page, 'd')).toBeVisible({ timeout: 3000 });
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeFocused();
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Half typed');
  await lift(page, 'c');
  state.rows = [todoRow('e', 'Echo', { position: 70 }), ...state.rows];
  const read = page.waitForResponse('**/ui/api/v1/threads?limit=50');
  await events.send(['e']);
  await read;
  expect(await order(page)).toEqual(['Delta', 'Alpha', 'Bravo', 'Charlie']);
  await expect(page.locator('.card-ghost')).toBeVisible();
  const top = await middle(card(page, 'd'));
  await page.mouse.move(top.x, top.top, { steps: 5 });
  await page.mouse.up();
  await expect.poll(() => order(page)).toEqual(['Echo', 'Charlie', 'Delta', 'Alpha', 'Bravo']);
});

// Without a live stream the list is read every 5 seconds; while it is live, only every 30.
test('a refused event stream leaves the timed refresh in charge', async ({ page }, info) => {
  let asked = 0;
  const state = await open(page, info, boardRows(), laptop, () => page.route('**/ui/api/v1/threads/events', (route) => { asked++; return route.fulfill({ status: 503, json: {} }); }));
  await expect.poll(() => asked).toBeGreaterThan(0);
  state.rows = [todoRow('d', 'Delta', { position: 60 }), ...state.rows];
  await expect(card(page, 'd')).toBeVisible({ timeout: 9000 });
});

test('a dropped event stream falls back to the timed refresh', async ({ page }, info) => {
  let events!: Awaited<ReturnType<typeof mockEvents>>;
  const state = await open(page, info, boardRows(), laptop, async () => { events = await mockEvents(page); });
  // The answer to send ends the connection, and the next one never says it is ready.
  const before = events.connections();
  await events.send(['a']);
  await expect.poll(() => events.connections()).toBeGreaterThan(before);
  state.rows = [todoRow('d', 'Delta', { position: 60 }), ...state.rows];
  await expect(card(page, 'd')).toBeVisible({ timeout: 9000 });
});

test('signing out closes the event stream', async ({ page }, info) => {
  await page.addInitScript(() => {
    const sources: EventSource[] = [];
    const Native = window.EventSource;
    window.EventSource = class extends Native { constructor(url: string | URL) { super(url); sources.push(this); } };
    Object.assign(window, { streams: () => sources.map((source) => source.readyState) });
  });
  await open(page, info, boardRows(), laptop, async () => { await mockEvents(page); });
  const streams = () => page.evaluate(() => (window as unknown as { streams: () => number[] }).streams());
  await expect.poll(async () => (await streams()).filter((state) => state !== 2).length).toBe(1);
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  // The page did not reload, so these are the same streams.
  const after = await streams();
  expect(after.length).toBeGreaterThan(0);
  expect(after.every((state) => state === 2)).toBe(true);
});

// What a card's tools cover, on the card itself or another one.
type Box = { left: number; right: number; top: number; bottom: number };
const covered = (page: Page, id: string) => card(page, id).evaluate((article) => {
  const box = (range: Element) => { const { left, right, top, bottom } = range.getBoundingClientRect(); return { left, right, top, bottom }; };
  const words = (element: Element) => {
    const texts = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
    const lines: DOMRect[] = [];
    while (texts.nextNode()) {
      // Words in a box of one pixel are for screen readers only.
      if (texts.currentNode.parentElement!.getBoundingClientRect().width <= 1) continue;
      const range = document.createRange();
      range.selectNodeContents(texts.currentNode);
      lines.push(...range.getClientRects());
    }
    return lines;
  };
  const hit = (a: Box, b: Box) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
  const own = box(article);
  const wrong: string[] = [];
  for (const tool of article.querySelectorAll('.card-tools > *')) {
    const at = box(tool);
    if (at.left < own.left || at.right > own.right || at.top < own.top || at.bottom > own.bottom) wrong.push(`${tool.getAttribute('aria-label')} leaves its card`);
    for (const part of article.querySelectorAll('.ticket-open > span, .ticket-label > *, .ticket-reason')) {
      if (words(part).some((line) => line.width && hit(at, line))) wrong.push(`${tool.getAttribute('aria-label')} covers ${part.className || 'the title'}`);
    }
  }
  return wrong;
});

test('card tools never cover what a card says or reach over another card', async ({ page }, info) => {
  const rows = [todoRow('long', 'Move the login form to the new form library and check it on every page that uses it', { position: 60, due_date: '2027-01-14' }), ...crowded()];
  await open(page, info, rows);
  for (const row of rows) {
    await card(page, row.id).scrollIntoViewIfNeeded();
    await card(page, row.id).hover();
    await expect(card(page, row.id).locator('.card-tools')).toBeVisible();
    expect(await covered(page, row.id), row.id).toEqual([]);
  }
  await page.setViewportSize(phone);
  await page.mouse.move(0, 0);
  for (const row of rows) {
    await page.locator(`[data-thread-id="${row.id}"]`).focus();
    await page.keyboard.press('Shift');
    const tools = card(page, row.id).locator('.card-tools');
    await expect(tools).toBeVisible();
    // Until the key press counts as keyboard use, the tools stay unseen at the card's end.
    await expect(tools).toHaveCSS('position', 'static');
    expect(await covered(page, row.id), `${row.id} on a phone`).toEqual([]);
    for (const tool of await tools.locator('button, a').all()) {
      const box = (await tool.boundingBox())!;
      // The browser can report a 44px box a hair under 44.
      expect(Math.min(box.width, box.height)).toBeGreaterThan(43.99);
    }
  }
});

test('the open menu\'s card is the marked one', async ({ page }, info) => {
  await open(page, info);
  const edge = (id: string) => card(page, id).evaluate((element) => getComputedStyle(element).borderColor);
  await page.locator('[data-thread-id="b"]').focus();
  await page.keyboard.press('l');
  await expect(page.getByRole('combobox', { name: 'Find or create a label' })).toBeFocused();
  await card(page, 'a').hover();
  await expect(card(page, 'a').locator('.card-tools')).toBeHidden();
  // The border fades to its colour, so a reading too early is between two colours.
  await expect(async () => expect(await edge('a')).toBe(await edge('c'))).toPass({ timeout: 3000 });
  expect(await edge('b')).not.toBe(await edge('a'));
});

test('a waiting card says why in whole words', async ({ page }, info) => {
  await open(page, info, crowded(), { width: 1000, height: 800 });
  const reason = card(page, 'ask').locator('.ticket-reason');
  await expect(reason).toHaveText('The agent asked you a question');
  expect(await reason.evaluate((element) => element.scrollHeight <= element.clientHeight + 1 && element.scrollWidth <= element.clientWidth + 1)).toBe(true);
});

test('finished rows keep their due date and time apart and in line beside the open sheet', async ({ page }, info) => {
  await open(page, info, crowded(), { width: 1920, height: 900 });
  await card(page, 'a').click();
  await expect(page.locator('.request-peek')).toBeVisible();
  // The time and the due date stand in the same place on every row, with or without a due date.
  const starts = async (part: string, ids: string[]) => new Set(await Promise.all(ids.map(async (id) => Math.round((await card(page, id).locator(part).boundingBox())!.x))));
  expect((await starts('.ticket-when', ['done', 'done2', 'done3'])).size).toBe(1);
  expect((await starts('.ticket-due', ['done', 'done3'])).size).toBe(1);
  const gaps = await card(page, 'done').locator('.ticket-label').evaluate((row) => {
    const boxes = [...row.children].map((item) => item.getBoundingClientRect()).filter((box) => box.width);
    return boxes.slice(1).map((box, index) => Math.round(box.left - boxes[index].right));
  });
  expect(gaps.length).toBeGreaterThan(2);
  for (const gap of gaps) expect(gap).toBe(16);
});

test('a narrow card shows a label with its count or neither, and keeps both for a screen reader', async ({ page }, info) => {
  await open(page, info, crowded(), { width: 1000, height: 800 });
  const due = card(page, 'due');
  const width = (part: string) => due.locator(part).evaluate((element) => element.getBoundingClientRect().width);
  expect(await width('.ticket-labels')).toBeLessThanOrEqual(1);
  expect(await width('.ticket-project')).toBeLessThan(await due.locator('.ticket-project').evaluate(el => el.scrollWidth));
  await expect(due.locator('.ticket-open')).toHaveAttribute('title', /Project: marketing-site/);
  await expect(due.getByRole('group', { name: 'Labels' })).toContainText('Documentation');
  await expect(due).toContainText('marketing-site');
  await expect(due).toContainText('Dec 1');
});

test('labels in the sheet are easy to press on a phone', async ({ page }, info) => {
  await open(page, info, boardRows(), phone);
  await card(page, 'b').click();
  const marks = page.locator('.request-peek .ticket-marks');
  // Priority uses warning ink. Labels use neutral ink and all four share a shape.
  await expect(marks.locator('.mark-chip')).toHaveCount(4);
  // The pointer still rests where the card was, and colours fade: move it away and compare once they settle.
  await page.mouse.move(0, 0);
  await expect(async () => {
    const looks = new Set<string>();
    for (const button of await marks.getByRole('button').all()) {
      const box = (await button.boundingBox())!;
      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
      if (await button.evaluate((element) => element.matches('.mark-chip'))) looks.add(`${Math.round(box.height)} ${await button.evaluate((element) => { const style = getComputedStyle(element); return [style.borderColor, style.backgroundColor, style.fontSize, style.padding].join(); })}`);
    }
    expect(looks.size).toBe(1);
    await expect(marks.locator('.mark-priority')).toHaveCSS('color', await colour(page, 'warn'));
    for (const label of await marks.locator('.mark-label').all()) await expect(label).toHaveCSS('color', await colour(page, 'ink-soft'));
  }).toPass({ timeout: 5_000 });
  await marks.getByRole('button', { name: 'Launch' }).click();
  await expect(page.getByRole('combobox', { name: 'Find or create a label' })).toBeVisible();
});

test('an older server keeps today\'s board', async ({ page }, info) => {
  const rows = boardRows().map((row) => ({ ...row, position: undefined, priority: undefined, labels: undefined }));
  const state = await open(page, info, rows);
  // More keeps the due date; it has no priority, labels or moves.
  await card(page, 'a').hover();
  await card(page, 'a').getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem')).toHaveText(['Set due date']);
  await page.keyboard.press('Escape');
  await lift(page, 'c');
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await page.mouse.up();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await expect(page.locator('#board-sort')).toContainText('Newest first');
  await expect(page.locator('#board-priority-filter')).toHaveCount(0);
  expect(state.fieldPuts).toEqual([]);
  // Without the event stream the timed refresh still brings changes.
  state.rows = [todoRow('d', 'Delta'), ...state.rows];
  await expect(card(page, 'd')).toBeVisible({ timeout: 9000 });
});

test.describe('phone', () => {
  test.use({ hasTouch: true, isMobile: true });
  test('a long press opens the card menu with every move', async ({ page }, info) => {
    const state = await open(page, info, boardRows(), phone);
    const at = await middle(card(page, 'c'));
    const client = await page.context().newCDPSession(page);
    const touch = (type: 'touchStart' | 'touchEnd' | 'touchMove', y = at.y) => client.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: at.x, y }] });
    // A scroll that starts on a card is not a long press.
    await touch('touchStart');
    await touch('touchMove', at.y - 30);
    await page.waitForTimeout(600);
    await touch('touchEnd');
    await expect(page.locator('.card-sheet')).toHaveCount(0);
    const again = await middle(card(page, 'c'));
    at.y = again.y;
    await touch('touchStart');
    const sheet = page.locator('.card-sheet');
    await expect(sheet).toBeVisible();
    await touch('touchEnd');
    await expect(page.locator('.request-peek')).toHaveCount(0);
    for (const item of await sheet.getByRole('menuitem').all()) expect((await item.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expect(sheet.getByRole('menuitem')).toHaveText(['Set due date', 'Priority', 'Labels', 'Move to Working', 'Move to top', 'Move up']);
    await sheet.getByRole('menuitem', { name: 'Move to top' }).tap();
    await expect.poll(() => order(page)).toEqual(['Charlie', 'Alpha', 'Bravo']);
    await expect.poll(() => state.fieldPuts).toHaveLength(1);
  });
});

// A cut title ends after a whole word.
test('at 1000px a long title is cut after a whole word', async ({ page }, info) => {
  const title = 'Which plan should the pages name for returning customers this spring?';
  const finished = boardRows().map((row) => row.id === 'r' ? { ...row, assigned_agent: 'codex', agent: 'Codex' } : row);
  await open(page, info, [...finished, todoRow('ask', title, { position: 3, status: 'needs_answer', assigned_agent: 'codex' })], { width: 1000, height: 800 });
  const words = await page.locator('[data-thread-id="ask"]').evaluate((button) => {
    const box = button.querySelector(':scope > span')!.getBoundingClientRect();
    const range = document.createRange();
    const walker = document.createTreeWalker(button.querySelector(':scope > span')!, NodeFilter.SHOW_TEXT);
    const lines = new Map<string, Set<number>>();
    while (walker.nextNode()) {
      const text = walker.currentNode.textContent!;
      if (!text.trim()) continue;
      range.selectNodeContents(walker.currentNode);
      lines.set(text, new Set([...range.getClientRects()].map((rect) => Math.round(rect.top))));
    }
    return { height: box.height, rows: [...lines].map(([text, tops]) => [text, tops.size] as const) };
  });
  // Each word is one box on one line, so the ellipsis can only stand between words.
  expect(words.rows.map(([text]) => text)).toEqual(title.split(' '));
  expect(words.rows.every(([, tops]) => tops === 1)).toBe(true);
  expect(words.height).toBeLessThan(48);
  await expect(page.locator('[data-thread-id="ask"]')).toHaveAccessibleName(new RegExp(title.replace('?', '\\?')));
  await card(page, 'ask').locator('.ticket-open').press('Enter');
  await expect(page.locator('.request-peek')).toBeVisible();
});

test('the sheet says the title once and only its own card looks selected', async ({ page }, info) => {
  await open(page, info, [...boardRows(), todoRow('two', 'Book the venue', { position: 2, task: 'Book the venue\nTwo rooms for Friday.' })]);
  await card(page, 'b').click();
  const sheet = page.locator('.request-peek');
  await expect(sheet.getByText('Bravo', { exact: true })).toHaveCount(1);
  const edge = (id: string) => card(page, id).evaluate((element) => { const style = getComputedStyle(element); return `${style.borderColor} ${style.boxShadow} ${style.outlineStyle}`; });
  expect(await edge('b')).not.toBe(await edge('a'));
  // A modal keeps the board inert. Compare the hover border after dismissal.
  const selected = await edge('b');
  await expect(page.locator('[data-thread-id="a"]').locator('xpath=ancestor::*[@inert]').first()).toBeAttached();
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-thread-id="b"]')).toBeFocused();
  await card(page, 'c').hover();
  expect((await edge('c')).split(' rgb')[0]).not.toBe(selected.split(' rgb')[0]);
  await card(page, 'two').click();
  await expect(sheet.getByText('Two rooms for Friday.')).toBeVisible();
  await expect(sheet.getByText(/Book the venue/)).toHaveCount(1);
});

// Every card's details keep to one line; what is left out is in the card's tooltip.
const crowded = (): Row[] => [
  ...boardRows(),
  todoRow('due', 'Write release notes', { position: 45, due_date: '2026-12-01', priority: 'urgent', labels: ['Documentation', 'Release train'], project: 'marketing-site' }),
  todoRow('q', 'Queued work', { position: 5, status: 'in_progress', queued: true, assigned_agent: 'codex', project: 'marketing-site', due_date: '2027-01-14' }),
  todoRow('done', 'Finished and checked', { position: 4, status: 'done', check: 'passed', check_count: 3, completed_at: '2026-12-20T09:00:00Z', project: 'marketing-site', labels: ['Documentation', 'Ops'], due_date: '2027-01-14' }),
  todoRow('done2', 'Another finished one', { position: 3, status: 'done', completed_at: '2026-12-20T09:00:00Z', labels: ['Ops'] }),
  todoRow('done3', 'Third finished one', { position: 2, status: 'done', completed_at: '2026-12-20T09:00:00Z', due_date: '2026-12-09', priority: 'urgent' }),
  todoRow('ask', 'Which plan should the page name?', { position: 3, status: 'needs_answer', assigned_agent: 'codex', project: 'marketing-site', due_date: '2027-01-14' }),
];
for (const [name, size, sheet] of [['1440', laptop, false], ['1440 with the sheet', laptop, true], ['1000', { width: 1000, height: 800 }, false], ['1200 with the sheet', { width: 1200, height: 800 }, true], ['390', phone, false]] as const) {
  test(`details stay on one line at ${name}`, async ({ page }, info) => {
    await open(page, info, crowded(), size);
    if (sheet) {
      await card(page, 'a').click();
      await expect(page.locator('.request-peek')).toBeVisible();
    }
    const problems = await page.locator('.request-card').evaluateAll((cards) => cards.flatMap((article) => {
      const row = article.querySelector<HTMLElement>('.ticket-label')!;
      const box = row.getBoundingClientRect();
      const wrong: string[] = [];
      if (box.height > (innerWidth < 941 ? 46 : 34)) wrong.push(`tall ${box.height}`);
      if (article.querySelector<HTMLElement>('.ticket-open')!.offsetWidth < 100) wrong.push('title squeezed');
      for (const item of [...row.children, ...row.querySelectorAll('.ticket-check')]) {
        const inner = item.getBoundingClientRect();
        if (inner.width > 1 && (inner.right > box.right + 1 || Math.abs(inner.top + inner.height / 2 - box.top - box.height / 2) > 2)) wrong.push(`${item.className} out of line`);
      }
      const project = article.querySelector<HTMLElement>('.ticket-project');
      const title = article.querySelector<HTMLElement>('.ticket-open')!.title;
      if (project && (project.offsetWidth <= 1 || project.scrollWidth > project.clientWidth) && !title.includes(`Project: ${project.textContent}`)) wrong.push('project missing from tooltip');
      return wrong.map((words) => `${article.querySelector('.ticket-open')!.textContent}: ${words} [${row.dataset.drop}]`);
    }));
    expect(problems).toEqual([]);
  });
}

for (const scheme of ['light', 'dark'] as const) {
  test(`has no accessibility violations in ${scheme}`, async ({ page }, info) => {
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    await open(page, info, crowded());
    const clean = async () => expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations.map((violation) => `${violation.id}: ${violation.nodes[0].html}`)).toEqual([]);
    await page.getByRole('button', { name: 'Add to Todo' }).click();
    await clean();
    await page.keyboard.press('Escape');
    await page.locator('[data-thread-id="a"]').focus();
    await page.keyboard.press('p');
    await clean();
    await page.keyboard.press('Escape');
    await page.keyboard.press('l');
    await clean();
    await page.keyboard.press('Escape');
    await card(page, 'b').click();
    await expect(page.locator('.request-peek')).toBeVisible();
    await clean();
  });
}

test('kanban screenshots', async ({ page }, info) => {
  test.skip(!process.env.E2E_TOUR, 'Screenshots only, on request.');
  test.setTimeout(180_000);
  await open(page, info, crowded());
  const { mkdirSync } = await import('node:fs');
  const folder = process.env.E2E_TOUR!;
  mkdirSync(folder, { recursive: true });
  for (const scheme of ['light', 'dark'] as const) for (const width of [1440, 1000, 390]) {
    const shot = (name: string) => page.screenshot({ path: `${folder}/${name}-${width}-${scheme}.png` });
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.mouse.move(0, 0);
    await shot('board');
    if (width !== 390) {
      await lift(page, 'c');
      const top = await middle(card(page, 'due'));
      await page.mouse.move(top.x + 20, top.top, { steps: 5 });
      await shot('drag');
      await page.keyboard.press('Escape');
      await page.mouse.up();
    }
    for (const view of ['p', 'l']) {
      await page.locator('[data-thread-id="b"]').focus();
      await page.mouse.move(0, 0);
      await page.keyboard.press(view);
      await shot(view === 'p' ? 'priority' : 'labels');
      await page.keyboard.press('Escape');
    }
    await page.route('**/ui/api/v1/threads', (route) => route.request().method() === 'POST' ? route.abort() : route.fallback(), { times: 1 });
    await page.getByRole('button', { name: 'Add to Todo' }).click();
    await page.keyboard.type('Check the footer links');
    await page.keyboard.press('Enter');
    await expect(page.locator('.failed-tickets')).toBeVisible();
    await page.keyboard.type('Write the ');
    await shot('quick-add');
    await page.keyboard.press('ControlOrMeta+A');
    await page.keyboard.press('Delete');
    await page.keyboard.press('Escape');
    await page.locator('.failed-tickets').getByRole('button', { name: 'Discard' }).click();
    await page.locator('[data-thread-id="b"]').focus();
    await page.keyboard.press('Enter');
    await expect(page.locator('.request-peek')).toBeVisible();
    await shot('sheet');
    await page.keyboard.press('Escape');
    await expect(page.locator('.request-peek')).toHaveCount(0);
  }
});
