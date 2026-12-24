import { expect, test } from './fixture.js';
import type { Page, TestInfo } from '@playwright/test';
import { card, lanes, mockTickets, self, signIn, todoRow, type Row } from './tickets-mock.js';
import { visitPage } from './navigation.js';

// Every card, Inbox row and This week row shows the face of the person who must act next, worked out from the request's
// own row (turn.tsx), and one press on the board keeps only what waits for me. Routes are mocked (tickets-mock.ts).

const bob = { owner: 'bob', owner_name: 'Bob Lee' };
const me = { owner: self, owner_name: 'Alice Ray', owner_mine: true };
const run = { agent: 'Codex', assigned_agent: 'codex' };
const rows = (): Row[] => [
  todoRow('todo-free', 'Book the room'),
  todoRow('todo-bob', 'Prepare handouts', bob),
  todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }),
  todoRow('ask-bob', 'Pick a date', { status: 'needs_answer', ...run, ...bob }),
  todoRow('review-sent', 'Update the menu', { status: 'done', ...run }),
  todoRow('review-me', 'Check invite list', { status: 'done', ...run, ...me }),
  todoRow('review-bob', 'Revise the index', { status: 'done', ...run, ...bob }),
  todoRow('review-unknown', 'Tidy the archive', { status: 'done', mine: false, ...run }),
  todoRow('failed', 'Send the newsletter', { status: 'done', outcome: 'failed', failure_reason: 'It stopped early', ...run }),
  todoRow('working', 'Publish field notes', { status: 'in_progress', ...run, ...bob }),
  todoRow('closed', 'Order name badges', { status: 'done', completed_at: '2026-12-19T10:00:00Z', ...run, ...bob }),
];

async function openBoard(page: Page, info: TestInfo, list = rows(), everyone = true) {
  await mockTickets(page, list);
  // The mocked people list calls the signed-in person Alice Ray.
  for (const path of ['**/ui/session', '**/ui/login']) await page.route(path, async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: body.principal_id ? { ...body, principal_id: self, agents: [{ name: 'codex', label: 'Codex', ready: true }], execution_ready: true } : body });
  });
  await page.route('**/ui/api/v1/threads?scope=project*', (route) => route.fulfill({ json: { threads: list, has_more: false } }));
  await signIn(page, info);
  if (everyone) await page.getByRole('button', { name: 'Everyone', exact: true }).click();
}
const turn = (page: Page, id: string) => card(page, id).locator('.turn-face');
const toggle = (page: Page) => page.getByRole('button', { name: /^Waiting for you: / });

test('each card shows the face of whoever must act next, and none while nobody must', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  // A request I hold waits for me, with my own name's letters even when it names no owner.
  for (const id of ['ask', 'ask-bob', 'review-sent', 'review-me', 'failed']) {
    await expect(turn(page, id)).toHaveAccessibleName('Waiting for you');
    await expect(turn(page, id)).toHaveAttribute('data-mine', 'true');
    await expect(turn(page, id).locator('.ticket-face')).toHaveText('AR');
  }
  await expect(turn(page, 'review-bob')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(turn(page, 'review-bob').locator('.ticket-face')).toHaveText('BL');
  await expect(turn(page, 'review-bob')).not.toHaveAttribute('data-mine');
  // The row does not say who sent it, so the page shows a plain person and no name.
  await expect(turn(page, 'review-unknown')).toHaveAccessibleName('Waiting for whoever sent it');
  await expect(turn(page, 'review-unknown').locator('svg')).toHaveCount(1);
  for (const id of ['todo-free', 'working', 'closed']) await expect(turn(page, id)).toHaveCount(0);
  // The owner's face is already on the card, so it carries the ring and no second face follows it.
  await expect(turn(page, 'todo-bob')).toHaveCount(0);
  await expect(card(page, 'todo-bob').locator('.ticket-progress')).toHaveAttribute('data-turn', 'muted');
  await expect(card(page, 'todo-bob').locator('.assignee-trigger .ticket-face')).toHaveCSS('box-shadow', /inset/);
});

test('my face is filled with the status colour and stands clear of the agent letters', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    const mine = turn(page, 'review-me').locator('.ticket-face');
    const theirs = turn(page, 'review-bob').locator('.ticket-face');
    const fill = (face: typeof mine) => face.evaluate((element) => getComputedStyle(element).backgroundColor);
    expect(await fill(mine)).not.toBe(await fill(theirs));
    const agent = (await card(page, 'review-me').locator('.agent-face').boundingBox())!;
    const box = (await mine.boundingBox())!;
    // It overlaps no more than the empty edge of the agent's tile.
    expect(box.x).toBeGreaterThanOrEqual(agent.x + agent.width - 4);
    expect(box.x).toBeLessThanOrEqual(agent.x + agent.width + 4);
  }
});

test('my face never covers the word Assign when the page knows no agent', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, [todoRow('bare', 'Fold the leaflets', { status: 'done' })], false);
  const assign = (await card(page, 'bare').locator('.assignee-trigger').boundingBox())!;
  expect((await turn(page, 'bare').boundingBox())!.x).toBeGreaterThanOrEqual(assign.x + assign.width);
});

test('one press keeps only what waits for me, and another shows everything again', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  await expect(page.getByRole('button', { name: 'Everyone', exact: true })).toHaveText('Everyone');
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 5');
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');
  await toggle(page).click();
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  for (const id of ['ask', 'ask-bob', 'review-sent', 'review-me', 'failed']) await expect(card(page, id)).toBeVisible();
  for (const id of ['todo-free', 'todo-bob', 'review-bob', 'review-unknown', 'working']) await expect(card(page, id)).toHaveCount(0);
  // Empty lanes go away with their cards.
  await expect(lanes(page)).toHaveText(['Needs you', 'Ready to review']);
  await toggle(page).click();
  await expect(card(page, 'review-bob')).toBeVisible();
  await expect(card(page, 'working')).toBeVisible();
});

test('it stays pressed at zero with All clear, and is away when nothing waits', async ({ page }, testInfo) => {
  const list = [todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }), todoRow('free', 'Book the room')];
  await openBoard(page, testInfo, list, false);
  await toggle(page).click();
  await expect(card(page, 'free')).toHaveCount(0);
  // The answer is sent, so the agent works again.
  list[0].status = 'in_progress';
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect(page.locator('.all-clear')).toContainText('All clear');
  await toggle(page).click();
  await expect(toggle(page)).toHaveCount(0);
  await expect(card(page, 'free')).toBeVisible();
  await expect(card(page, 'ask')).toBeVisible();
});

test('on a phone it is a 44px target beside the title, the other tools make a line under it, and the page does not scroll sideways', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, testInfo);
  const box = (await toggle(page).boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.width).toBeGreaterThanOrEqual(44);
  const title = (await page.getByRole('heading', { level: 1, name: 'Requests' }).boundingBox())!;
  expect(box.x).toBeGreaterThan(title.x + title.width);
  await expect(page.locator('.board-tools.is-line')).toContainText('Everyone');
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 844 });
    expect((await page.locator('.board-tools').boundingBox())!.y).toBeGreaterThanOrEqual((await toggle(page).boundingBox())!.y + 44);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
});

test('only the working agent on the card pulses, not the agents in its open Assignee list', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, [todoRow('working', 'Publish field notes', { status: 'in_progress', ...run })], false);
  const trigger = card(page, 'working').locator('.assignee-trigger');
  await expect(trigger.locator('.agent-face')).toHaveCSS('outline-style', 'solid');
  await trigger.click();
  const listed = card(page, 'working').getByRole('menu').locator('.agent-face').first();
  await expect(listed).toBeVisible();
  await expect(listed).toHaveCSS('outline-style', 'none');
});

test('the Inbox shows the agent and who acts next in one place', async ({ page }, testInfo) => {
  const list = rows();
  await page.route('**/ui/api/v1/notifications*', (route) => route.fulfill({ json: { has_more: false, notifications:
    list.filter(({ status }) => status !== 'todo').map((row, index) => ({ id: index + 1, thread_id: row.id, title: row.title, status: row.status, created_at: row.created_at })) } }));
  await openBoard(page, testInfo, list, false);
  await visitPage(page, 'Inbox');
  const row = (title: string) => page.locator('.notice-row', { hasText: title });
  await expect(row('Update the menu').getByRole('img', { name: 'Waiting for you', exact: true })).toHaveText('AR');
  await expect(row('Revise the index').getByRole('img', { name: 'Waiting for Bob Lee', exact: true })).toHaveText('BL');
  await expect(row('Revise the index').locator('.agent-face')).toHaveCount(1);
  await expect(row('Publish field notes').locator('.turn-face')).toHaveCount(0);
  await expect(row('Publish field notes').locator('.agent-face')).toHaveCSS('outline-style', 'solid');
});

test('This week shows who acts next only when it names the owner', async ({ page }, testInfo) => {
  const item = (id: string, title: string, status: string, fields = {}) => ({ id, title, status, created_at: '2026-12-08T09:00:00Z', ...fields });
  await page.route('**/ui/api/v1/digest**', (route) => route.fulfill({ json: {
    truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14', current_week_start: '2026-12-07', timezone: 'UTC',
    counts: { finished: 0, needs_attention: 0, in_progress: 1, waiting: 0, review: 3 }, finished: [], needs_attention: [], waiting: [],
    in_progress: [item('w', 'Publish field notes', 'in_progress', bob)],
    review: [item('b', 'Revise the index', 'done', bob), item('a', 'Check invite list', 'done', me), item('n', 'Update the menu', 'done')],
  } }));
  await openBoard(page, testInfo, [], false);
  await visitPage(page, 'This week');
  const row = (title: string) => page.locator('.digest-list li', { hasText: title });
  await expect(row('Revise the index').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Check invite list').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Update the menu').locator('.turn-face')).toHaveCount(0);
  await expect(row('Publish field notes').locator('.turn-face')).toHaveCount(0);
});
