import { expect, reopen, test } from './fixture.js';
import type { Page, TestInfo } from '@playwright/test';
import { card, lanes, mockTickets, self, signIn, todoRow, type Row } from './tickets-mock.js';
import { visitPage } from './navigation.js';
import { chooseOption } from './controls.js';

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
  todoRow('failed-bob', 'Print the posters', { status: 'done', outcome: 'failed', mine: false, ...run, ...bob }),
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
  // A teammate's failed run lies under Done, where nobody has to act.
  await expect(page.locator('[data-lane="done"]').locator(card(page, 'failed-bob'))).toBeVisible();
  await expect(turn(page, 'failed-bob')).toHaveCount(0);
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
  // On, it is filled and has a tick, so the state does not rest on colour alone.
  const fill = () => toggle(page).evaluate((element) => getComputedStyle(element).backgroundColor);
  await expect(toggle(page).locator(':scope > svg')).toHaveCount(0);
  const off = await fill();
  await toggle(page).click();
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(toggle(page).locator(':scope > svg')).toBeVisible();
  await page.mouse.move(0, 0);
  await expect.poll(fill).not.toBe(off);
  const everyoneFill = () => page.getByRole('button', { name: 'Everyone', exact: true }).evaluate((element) => getComputedStyle(element).backgroundColor);
  await expect.poll(async () => await fill() === await everyoneFill()).toBe(true);
  for (const id of ['ask', 'ask-bob', 'review-sent', 'review-me', 'failed']) await expect(card(page, id)).toBeVisible();
  for (const id of ['todo-free', 'todo-bob', 'review-bob', 'review-unknown', 'failed-bob', 'working']) await expect(card(page, id)).toHaveCount(0);
  // Empty lanes go away with their cards.
  await expect(lanes(page)).toHaveText(['Needs you', 'Ready to review']);
  await toggle(page).click();
  await expect(card(page, 'review-bob')).toBeVisible();
  await expect(card(page, 'working')).toBeVisible();
});

const refresh = (page: Page) => page.getByRole('button', { name: 'Refresh', exact: true });

test('it stays pressed at zero with All clear, and is away on a board where nothing waited', async ({ page }, testInfo) => {
  const list = [todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }), todoRow('free', 'Book the room')];
  await openBoard(page, testInfo, list, false);
  await toggle(page).click();
  await expect(card(page, 'free')).toHaveCount(0);
  // The answer is sent, so the agent works again.
  list[0].status = 'in_progress';
  await refresh(page).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect(page.locator('.all-clear')).toContainText('All clear');
  await toggle(page).click();
  await expect(page.locator('.all-clear')).toHaveCount(0);
  await expect(card(page, 'free')).toBeVisible();
  await expect(card(page, 'ask')).toBeVisible();
  await reopen(page);
  await expect(card(page, 'free')).toBeVisible();
  await expect(toggle(page)).toHaveCount(0);
});

for (const width of [1280, 390]) test(`keyboard focus stays on it when the last request is done and when the tools move, at ${width}px`, async ({ page }, testInfo) => {
  const list = [todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }), todoRow('free', 'Book the room')];
  await page.setViewportSize({ width, height: 844 });
  await openBoard(page, testInfo, list, false);
  // A refresh while the button has the focus: the page's own Refresh is pressed from code, which leaves the focus alone.
  const reload = () => refresh(page).evaluate((button: HTMLButtonElement) => button.click());
  await toggle(page).focus();
  list[0].status = 'in_progress';
  await reload();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect(toggle(page)).toBeFocused();
  // Pressed at zero, then pressed again.
  await page.keyboard.press('Enter');
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await page.keyboard.press('Enter');
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');
  await expect(toggle(page)).toBeFocused();
  // The tools go to a line of their own on a phone and come back beside the title on a computer.
  for (const other of [width === 390 ? 1280 : 390, width]) {
    await page.setViewportSize({ width: other, height: 844 });
    await expect(page.locator('.board-tools.is-line')).toHaveCount(other === 390 ? 1 : 0);
    await expect(toggle(page)).toBeFocused();
  }
  // The keyboard goes on in the order the eye reads.
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Mine', exact: true })).toBeFocused();
});

test('another filter that hides what waits for me says so, and Show brings it back with the button still on', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  await toggle(page).click();
  const filter = page.locator('.filter-button');
  const search = async (words: string) => {
    if (!await page.getByLabel('Search requests').isVisible()) await filter.click();
    await page.getByLabel('Search requests').fill(words);
    await filter.click();
  };
  const note = page.locator('.hidden-needs-you');
  // The search finds a request, but not one that waits for me.
  await search('Book the room');
  await expect(page.locator('[data-thread-id]')).toHaveCount(0);
  await expect(note).toContainText('5 wait for you · hidden by filter');
  await expect(page.locator('.all-clear', { hasText: 'All clear' })).toHaveCount(0);
  await note.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(note).toHaveCount(0);
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-thread-id]')).toHaveCount(5);
  // Show went away, so the focus is on the filter it cleared.
  await expect(page.getByRole('button', { name: 'Filter', exact: true })).toBeFocused();
  // With one of them left, the note counts the others.
  await search('Update the menu');
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await expect(note).toContainText('4 wait for you · hidden by filter');
  await page.getByRole('button', { name: 'Clear filters', exact: true }).click();
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: 'Filter', exact: true })).toBeFocused();
  // Owner and due date work together with it.
  await filter.click();
  await chooseOption(page.getByLabel('Owner', { exact: true }), 'id:bob');
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await expect(card(page, 'ask-bob')).toBeVisible();
  await chooseOption(page.getByLabel('Due', { exact: true }), 'overdue');
  await expect(page.locator('[data-thread-id]')).toHaveCount(0);
  await expect(note).toContainText('5 wait for you · hidden by filter');
});

test('it stays on across Mine and Everyone, and counts what older pages bring', async ({ page }, testInfo) => {
  const mineOnly = rows().filter((row) => row.mine !== false);
  const older = [todoRow('older-ask', 'Choose the paper', { status: 'needs_answer', ...run }), todoRow('older-free', 'Water the plants')];
  await openBoard(page, testInfo, mineOnly, false);
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: mineOnly, has_more: true, next_cursor: 'next' } }));
  await page.route('**/ui/api/v1/threads?limit=50&cursor=next', (route) => route.fulfill({ json: { threads: older, has_more: false } }));
  await page.route('**/ui/api/v1/threads?scope=project*', (route) => route.fulfill({ json: { threads: rows().filter(({ id }) => id !== 'failed'), has_more: false } }));
  await refresh(page).click();
  await toggle(page).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 5');
  await expect(page.locator('[data-message="note"]', { hasText: 'Filters only the requests loaded so far.' })).toBeVisible();
  await page.getByRole('button', { name: 'Load older requests', exact: true }).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 6');
  await expect(card(page, 'older-ask')).toBeVisible();
  await expect(card(page, 'older-free')).toHaveCount(0);
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 4');
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-thread-id]')).toHaveCount(4);
  await expect(card(page, 'review-bob')).toHaveCount(0);
  await page.getByRole('button', { name: 'Mine', exact: true }).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 6');
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-thread-id]')).toHaveCount(6);
});

test('on a phone it is a 44px target beside the title, the other tools make a line under it, and the page does not scroll sideways', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, testInfo);
  const box = (await toggle(page).boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.width).toBeGreaterThanOrEqual(44);
  await toggle(page).click();
  expect((await toggle(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await toggle(page).click();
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
  const list = [...rows(), todoRow('bare', 'Fold the leaflets', { status: 'done' })];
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
  // The ring of a working agent starts on the tile's edge, so its row lines up with the rows above and below.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await expect(row('Publish field notes').locator('.agent-face')).toHaveCSS('outline-offset', '-1px');
  const left = async (title: string, face: string) => (await row(title).locator(face).boundingBox())!.x;
  expect(await left('Publish field notes', '.agent-face')).toBe(await left('Update the menu', '.agent-face'));
  // A person whose agent the page does not know keeps the person's place.
  await expect(row('Fold the leaflets').locator('.agent-face')).toHaveCount(0);
  expect(await left('Fold the leaflets', '.turn-face')).toBe(await left('Update the menu', '.turn-face'));
});

test('This week shows who acts next as the board does, and nobody when it knows no person', async ({ page }, testInfo) => {
  const item = (id: string, title: string, status: string, fields = {}) => ({ id, title, status, created_at: '2026-12-08T09:00:00Z', ...fields });
  await page.route('**/ui/api/v1/digest**', (route) => route.fulfill({ json: {
    truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14', current_week_start: '2026-12-07', timezone: 'UTC',
    counts: { finished: 0, needs_attention: 3, in_progress: 1, waiting: 0, review: 4 }, finished: [], waiting: [],
    needs_attention: [
      item('q', 'Pick a date', 'needs_answer', { needs_answer: true, mine: true, ...bob }),
      item('qb', 'Choose the paper', 'needs_answer', { needs_answer: true, ...bob }),
      item('s', 'Choose a cover', 'needs_answer', { needs_answer: true, mine: true }),
    ],
    in_progress: [item('w', 'Publish field notes', 'in_progress', bob)],
    review: [item('b', 'Revise the index', 'done', bob), item('a', 'Check invite list', 'done', { mine: true, ...me }), item('o', 'Tidy the archive', 'done', { mine: true, ...bob }), item('n', 'Update the menu', 'done')],
  } }));
  await openBoard(page, testInfo, [], false);
  await visitPage(page, 'This week');
  const row = (title: string) => page.locator('.digest-list li', { hasText: title });
  // The count says what the heading says, because some of these wait for a teammate, and a row says whose answer.
  await expect(page.locator('.digest-counts [data-lane="needs_attention"]')).toHaveText('3 need attention');
  await expect(row('Pick a date').locator('.digest-status')).toHaveText('Needs your answer');
  await expect(row('Choose the paper').locator('.digest-status')).toHaveText('Waiting for an answer');
  await expect(row('Choose a cover').locator('.digest-status')).toHaveText('Needs your answer');
  // I sent the question's request and Bob owns it: either of us may answer, so it waits for me, as on the board.
  await expect(row('Pick a date').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Choose the paper').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Choose a cover').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Tidy the archive').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Revise the index').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Check invite list').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Update the menu').locator('.turn-face')).toHaveCount(0);
  await expect(row('Publish field notes').locator('.turn-face')).toHaveCount(0);
});
