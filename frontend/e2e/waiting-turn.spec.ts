import { expect, reopen, test } from './fixture.js';
import { contrast } from './colours.js';
import type { Page, Route, TestInfo } from '@playwright/test';
import { card, lanes, mockTickets, self, signIn, todoRow, type Row } from './tickets-mock.js';
import { visitPage } from './navigation.js';
import { chooseOption, chooseProject } from './controls.js';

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
  await openBoard(page, testInfo, [...rows(), todoRow('todo-mine', 'Water the plants', me), todoRow('todo-theirs', 'Sweep the hall', { mine: false, ...bob })]);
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
  // The ring says it in colour only, so the name and the tooltip say it in words.
  const named = async (id: string, words: string) => {
    await expect(card(page, id).locator('.assignee-trigger, .ticket-owner')).toHaveAccessibleName(words);
    await expect(card(page, id).locator('.assignee-trigger, .ticket-owner')).toHaveAttribute('title', words);
  };
  await named('todo-bob', 'Assignee: Bob Lee, waiting for them');
  await named('todo-mine', 'Assignee: Alice Ray, waiting for you');
  await named('todo-theirs', 'Bob Lee, waiting for them');
});

test('my face keeps the normal neutral background and stands clear of the agent letters', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    const mine = turn(page, 'review-me').locator('.ticket-face');
    const theirs = turn(page, 'review-bob').locator('.ticket-face');
    const fill = (face: typeof mine) => face.evaluate((element) => getComputedStyle(element).backgroundColor);
    // The board draws its cards again for Everyone and for a phone, and a card that was just replaced has no colour or place.
    await expect(async () => {
      expect(await fill(mine)).toMatch(/^rgb/);
      expect(await fill(mine)).toBe(await fill(theirs));
      const agent = (await card(page, 'review-me').locator('.agent-face').boundingBox())!;
      const box = (await mine.boundingBox())!;
      // It overlaps no more than the empty edge of the agent's tile.
      expect(box.x).toBeGreaterThanOrEqual(agent.x + agent.width - 4);
      expect(box.x).toBeLessThanOrEqual(agent.x + agent.width + 4);
    }).toPass({ timeout: 5000 });
  }
});

for (const colorScheme of ['light', 'dark'] as const) test(`a question, a failed run and a ready result each have their own ring colour, in the ${colorScheme} theme`, async ({ page }, testInfo) => {
  await page.emulateMedia({ colorScheme });
  await openBoard(page, testInfo);
  // The first colour of the face's shadow is its ring; the token is read on the same face.
  const ring = (id: string, token: string) => turn(page, id).locator('.ticket-face').evaluate((face, name) => {
    const probe = document.createElement('i');
    probe.style.boxShadow = `inset 0 0 0 1px var(--${name})`;
    face.append(probe);
    const wanted = getComputedStyle(probe).boxShadow;
    probe.remove();
    const rgb = (value: string) => value.match(/\d+/g)!.slice(0, 3).map(Number);
    return { shown: getComputedStyle(face).boxShadow.slice(0, wanted.length), wanted,
      ringColour: rgb(wanted), disc: rgb(getComputedStyle(face).backgroundColor), surface: rgb(getComputedStyle(face.closest('.request-card')!).backgroundColor) };
  }, token);
  const seen = new Set<string>();
  for (const [id, token] of [['ask', 'warn'], ['failed', 'bad'], ['review-me', 'accent'], ['review-bob', 'accent']]) {
    const { shown, wanted, ringColour, disc, surface } = await ring(id, token);
    expect(shown, id).toBe(wanted);
    expect(contrast(ringColour, disc), id).toBeGreaterThanOrEqual(3);
    expect(contrast(ringColour, surface), id).toBeGreaterThanOrEqual(3);
    seen.add(shown);
  }
  expect(seen.size).toBe(3);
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
  // On, it is tinted and has a tick, so the state does not rest on colour alone.
  const fill = () => toggle(page).evaluate((element) => getComputedStyle(element).backgroundColor);
  await expect(toggle(page).locator(':scope > svg')).toHaveCount(0);
  const off = await fill();
  await toggle(page).click();
  await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
  await expect(toggle(page).locator(':scope > svg')).toBeVisible();
  await page.mouse.move(0, 0);
  await expect.poll(fill).not.toBe(off);
  for (const id of ['ask', 'ask-bob', 'review-sent', 'review-me', 'failed']) await expect(card(page, id)).toBeVisible();
  for (const id of ['todo-free', 'todo-bob', 'review-bob', 'review-unknown', 'failed-bob', 'working']) await expect(card(page, id)).toHaveCount(0);
  // Empty lanes go away with their cards.
  await expect(lanes(page)).toHaveText(['Needs you', 'Ready to review']);
  await toggle(page).click();
  await expect(card(page, 'review-bob')).toBeVisible();
  await expect(card(page, 'working')).toBeVisible();
});

test('while only what waits for me shows, a draft and the reason it was not sent stay on the page', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, rows(), false);
  await page.route('**/ui/api/v1/threads', (route) => route.request().method() === 'POST' ? route.abort() : route.fallback());
  await toggle(page).click();
  await expect(lanes(page)).toHaveText(['Needs you', 'Ready to review']);
  await page.locator('#new-request').click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill('Fold the leaflets');
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  // Drafts stand above the lanes, and an empty Working lane is there to drop one on.
  await expect(lanes(page)).toHaveText(['Needs you', 'Ready to review', 'Working']);
  await page.locator('.drafts-tray summary').click();
  await page.locator('.draft-ticket').getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('.draft-ticket [data-message="error"]')).toHaveText('Could not reach Factory.');
  await expect(card(page, 'working')).toHaveCount(0);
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
  // My queued request that no agent can take says so instead of All clear.
  Object.assign(list[0], { queued: true, waiting: 'Codex is not available right now. This starts when it is back.' });
  await refresh(page).click();
  await expect(page.locator('.all-clear')).toHaveText(['1 ticket is waiting for an agent']);
  Object.assign(list[0], { queued: false, waiting: undefined });
  await refresh(page).click();
  await expect(page.locator('.all-clear')).toContainText(['All clear']);
  await toggle(page).click();
  await expect(page.locator('.all-clear')).toHaveCount(0);
  await expect(card(page, 'free')).toBeVisible();
  await expect(card(page, 'ask')).toBeVisible();
  await reopen(page);
  await expect(card(page, 'free')).toBeVisible();
  await expect(toggle(page)).toHaveCount(0);
});

test('the lane and the hidden note say you only when all they count waits for you', async ({ page }, testInfo) => {
  const list = [
    todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }),
    todoRow('theirs', 'Pick a date', { status: 'needs_answer', mine: false, ...run, ...bob }),
    todoRow('unknown', 'Name the garden', { status: 'needs_answer', mine: false, ...run }),
  ];
  await openBoard(page, testInfo, list);
  const attention = page.locator('.ticket-lane[data-lane="attention"] h2');
  await expect(attention).toHaveText('Needs attention');
  await toggle(page).click();
  await expect(attention).toHaveText('Needs you');
  await toggle(page).click();
  await expect(attention).toHaveText('Needs attention');
  // A search that leaves only mine, then only theirs, then nothing.
  await page.locator('.filter-button').click();
  const search = page.getByLabel('Search tickets');
  await search.fill('Choose a cover');
  await expect(attention).toHaveText('Needs you');
  await search.fill('Name the garden');
  await expect(attention).toHaveText('Needs attention');
  await search.fill('nothing like this');
  await expect(attention).toHaveCount(0);
  await expect(page.locator('.hidden-needs-you')).toContainText('3 need attention · hidden by filter');
  // Once mine is answered, 0 beside my face and the lane agree: what is left waits for others.
  list[0].status = 'in_progress';
  await search.fill('');
  await refresh(page).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect(attention).toHaveText('Needs attention');
});

// An admin's list leaves out both mine and the owner on a teammate's request that nobody is assigned to.
test('a request that does not say who sent it does not make the lane say you', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, [todoRow('unsaid', 'Name the garden', { status: 'needs_answer', mine: undefined, ...run })], false);
  await expect(turn(page, 'unsaid')).toHaveAccessibleName('Waiting for whoever sent it');
  await expect(page.locator('.ticket-lane[data-lane="attention"] h2')).toHaveText('Needs attention');
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('nothing like this');
  await expect(page.locator('.hidden-needs-you')).toContainText('1 needs attention · hidden by filter');
});

test('Refresh takes away the error of an earlier failed load on Everyone', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, rows(), false);
  const broken = (route: Route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'The list could not be read.' } } });
  await page.route('**/ui/api/v1/threads?scope=project*', broken);
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  const problem = page.getByText('The list could not be read.');
  await expect(problem.first()).toBeVisible();
  await page.unroute('**/ui/api/v1/threads?scope=project*', broken);
  await refresh(page).click();
  await expect(card(page, 'review-bob')).toBeVisible();
  await expect(problem).toHaveCount(0);
});

test('its face is filled while something waits, and only an outline at zero', async ({ page }, testInfo) => {
  const list = [todoRow('ask', 'Choose a cover', { status: 'needs_answer', ...run }), todoRow('free', 'Book the room')];
  await openBoard(page, testInfo, list, false);
  const face = () => toggle(page).locator('.ticket-face').evaluate((element) => {
    const { backgroundColor, color } = getComputedStyle(element);
    const probe = document.createElement('i');
    probe.style.color = 'var(--muted)';
    element.append(probe);
    const muted = getComputedStyle(probe).color;
    probe.remove();
    return { filled: backgroundColor !== 'rgba(0, 0, 0, 0)', muted: color === muted && getComputedStyle(element.closest('button')!).color === muted };
  });
  await expect.poll(face).toEqual({ filled: true, muted: false });
  list[0].status = 'in_progress';
  await refresh(page).click();
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect.poll(face).toEqual({ filled: false, muted: true });
  // Pressed, it is filled at zero too, so it still reads as on.
  await toggle(page).click();
  await expect.poll(async () => (await face()).filled).toBe(true);
});

const focused = (page: Page) => page.evaluate(() => (document.activeElement as HTMLElement).dataset.threadId ?? document.activeElement!.className ?? document.activeElement!.tagName);
// A refresh pressed from code leaves the focus where it is.
const quietly = (page: Page) => refresh(page).evaluate((button: HTMLButtonElement) => button.click());

test('when the card with the focus leaves the list, the focus goes to the next card, and to my face after the last', async ({ page }, testInfo) => {
  const list = rows();
  await openBoard(page, testInfo, list, false);
  await toggle(page).click();
  // In reading order: the failed run, the two questions, then the two results.
  await expect(page.locator('[data-thread-id]')).toHaveCount(5);
  const ids = await page.locator('[data-thread-id]').evaluateAll((cards) => cards.map((element) => (element as HTMLElement).dataset.threadId!));
  const leave = async (id: string) => {
    const row = list.find((item) => item.id === id)!;
    row.status = 'in_progress';
    row.outcome = undefined;
    await quietly(page);
    await expect(card(page, id)).toHaveCount(0);
  };
  await card(page, ids[1]).locator('.ticket-open').focus();
  await leave(ids[1]);
  await expect.poll(() => focused(page)).toBe(ids[2]);
  // Another control on the card counts too, and the next card is in the next lane.
  await card(page, ids[2]).locator('.assignee-trigger').focus();
  await leave(ids[2]);
  await expect.poll(() => focused(page)).toBe(ids[3]);
  // Focus that is elsewhere stays there.
  await page.getByRole('button', { name: 'Mine', exact: true }).focus();
  await leave(ids[3]);
  await expect(page.getByRole('button', { name: 'Mine', exact: true })).toBeFocused();
  // After the last card comes the one before it, and with none left my own face.
  await card(page, ids[4]).locator('.ticket-open').focus();
  await leave(ids[4]);
  await expect.poll(() => focused(page)).toBe(ids[0]);
  await leave(ids[0]);
  await expect(toggle(page)).toHaveAccessibleName('Waiting for you: 0');
  await expect(toggle(page)).toBeFocused();
});

test('Check this work takes the card away and leaves the focus on the next one, or where I went meanwhile', async ({ page }, testInfo) => {
  const list = ['one', 'two', 'three'].map((id) => todoRow(id, `Result ${id}`, { status: 'done', check: 'not_checked', ...run }));
  await openBoard(page, testInfo, list, false);
  // held is there once the page's request has reached the server, so letting it go cannot come too early.
  let held: (() => void) | undefined;
  const release = () => { held!(); held = undefined; };
  await page.route(/\/threads\/(one|two)$/, (route) => route.fulfill({ json: { thread: list[0], jobs: [{ id: 'job', status: 'succeeded', created_at: list[0].created_at, updated_at: list[0].created_at, specification: { repository: 'fixture', task: 'Result' } }] } }));
  await page.route('**/ui/api/v1/threads/*/jobs', async (route) => {
    const id = route.request().url().split('/').at(-2)!;
    await new Promise<void>((resolve) => { held = resolve; });
    Object.assign(list.find((row) => row.id === id)!, { status: 'in_progress', check: undefined });
    await route.fulfill({ status: 202, json: { job: { id: 'next', status: 'queued', created_at: list[0].created_at, updated_at: list[0].created_at }, replayed: false } });
  });
  const check = async (id: string) => {
    await card(page, id).hover();
    await card(page, id).getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Check this work', exact: true }).click();
    await expect.poll(() => Boolean(held)).toBe(true);
  };
  await toggle(page).click();
  await check('one');
  release();
  await expect(card(page, 'one')).toHaveCount(0);
  await expect.poll(() => focused(page)).toBe('two');
  await check('two');
  await page.getByRole('button', { name: 'Mine', exact: true }).focus();
  release();
  await expect(card(page, 'two')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Mine', exact: true })).toBeFocused();
});

test('a card that another filter drops hands its focus on as well, and to Filter when my face is not there', async ({ page }, testInfo) => {
  const list = [todoRow('one', 'Order paper'), todoRow('two', 'Order ink')];
  await openBoard(page, testInfo, list, false);
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('Order');
  await page.locator('.filter-button').click();
  for (const [id, next] of [['one', 'two'], ['two', '']]) {
    await card(page, id).locator('.ticket-open').focus();
    list.find((row) => row.id === id)!.title = 'Done with it';
    await quietly(page);
    await expect(card(page, id)).toHaveCount(0);
    if (next) await expect.poll(() => focused(page)).toBe(next);
  }
  await expect(page.locator('.filter-button')).toBeFocused();
});

for (const width of [1280, 390]) test(`while it is on, its count stands in for the Needs you jump, and the focus survives, at ${width}px`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: 844 });
  await openBoard(page, testInfo);
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('Update the menu');
  await page.locator('.filter-button').click();
  const jump = page.getByRole('button', { name: '2 tickets need you', exact: true });
  await expect(jump).toBeVisible();
  // Pressed from code, as in a browser that gives a pressed button no focus: the jump has it and goes away.
  await jump.focus();
  await toggle(page).evaluate((button: HTMLButtonElement) => button.click());
  await expect(jump).toHaveCount(0);
  await expect(toggle(page)).toBeFocused();
  await expect(toggle(page)).toHaveText('AR5');
  await expect(page.locator('.hidden-needs-you')).toContainText('4 wait for you');
  await expect(page.locator('.board-tools.is-line')).toHaveCount(width === 390 ? 1 : 0);
  await page.keyboard.press('Enter');
  await expect(jump).toBeVisible();
  await expect(toggle(page)).toBeFocused();
});

test('on a phone without a switch the tools stay together when the jump disappears', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, testInfo, [...Array.from({ length: 8 }, (_, index) => todoRow(`todo-${index}`, `Task ${index}`)), ...rows()], false);
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), principal_id: self, role: 'operator', execution_ready: true } });
  });
  await reopen(page);
  await expect(page.locator('.answer-jump')).toBeVisible();
  await expect(page.locator('.board-tools.is-line')).toHaveCount(1);
  await toggle(page).focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('.answer-jump')).toHaveCount(0);
  await expect(page.locator('.board-tools.is-line')).toHaveCount(1);
  await expect(toggle(page)).toBeFocused();
  const row = async (name: string) => { const box = (await page.getByRole('button', { name, exact: true }).boundingBox())!; return box.y + box.height / 2; };
  const mine = (await toggle(page).boundingBox())!;
  expect(await row('Refresh')).toBeLessThan(mine.y);
  expect(Math.abs(await row('Refresh') - await row('Filter'))).toBeLessThanOrEqual(2);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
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
  for (const name of ['Everyone', 'Mine', 'Filter', 'Refresh']) {
    await page.keyboard.press('Shift+Tab');
    await expect(page.getByRole('button', { name, exact: true })).toBeFocused();
  }
  await page.keyboard.press('Shift+Tab');
  await expect(page.getByRole('link', { name: 'This week', exact: true })).toBeFocused();
  if (width === 390) {
    await page.keyboard.press('Shift+Tab');
    await expect(page.getByRole('button', { name: 'Search Factory', exact: true })).toBeFocused();
  }
});

test('another filter that hides what waits for me says so, and Show brings it back with the button still on', async ({ page }, testInfo) => {
  await openBoard(page, testInfo);
  await toggle(page).click();
  const filter = page.locator('.filter-button');
  const search = async (words: string) => {
    if (!await page.getByLabel('Search tickets').isVisible()) await filter.click();
    await page.getByLabel('Search tickets').fill(words);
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
  // The note counts the others when one of them still shows, also while it stands under Needs you.
  await search('Choose a cover');
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await expect(card(page, 'ask')).toBeVisible();
  await expect(note).toContainText('4 wait for you · hidden by filter');
  // With the button off a request still under Needs you is enough, so the note stays away.
  await toggle(page).click();
  await expect(card(page, 'ask')).toBeVisible();
  await expect(note).toHaveCount(0);
  await toggle(page).click();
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
  await chooseOption(page.getByRole('region', { name: 'Filter and sort' }).getByLabel('Due', { exact: true }), 'overdue');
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
  await expect(page.locator('[data-message="note"]', { hasText: 'Filters only the tickets loaded so far.' })).toBeVisible();
  await page.getByRole('button', { name: 'Load older tickets', exact: true }).click();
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

test('on a phone it is a 44px target in the scope row under the title, and the page does not scroll sideways', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, testInfo);
  const box = (await toggle(page).boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.width).toBeGreaterThanOrEqual(44);
  await toggle(page).click();
  expect((await toggle(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await toggle(page).click();
  const title = (await page.getByRole('heading', { level: 1, name: 'Board' }).boundingBox())!;
  expect(box.y).toBeGreaterThanOrEqual(title.y + title.height);
  await expect(page.locator('.board-tools.is-line')).toContainText('Everyone');
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 844 });
    const scope = (await page.locator('.board-scope').boundingBox())!;
    const disc = (await toggle(page).boundingBox())!;
    expect(disc.x).toBeGreaterThanOrEqual(scope.x + scope.width);
    expect(Math.abs(scope.y - disc.y)).toBeLessThanOrEqual(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
});

test('working agent marks stay flat on the card and in its Assignee list', async ({ page }, testInfo) => {
  await openBoard(page, testInfo, [todoRow('working', 'Publish field notes', { status: 'in_progress', ...run })], false);
  const trigger = card(page, 'working').locator('.assignee-trigger');
  await expect(trigger.locator('.agent-face')).toHaveCSS('outline-style', 'none');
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
  await expect(row('Publish field notes').locator('.agent-face')).toHaveCSS('outline-style', 'none');
  await page.emulateMedia({ reducedMotion: 'reduce' });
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
    counts: { finished: 0, needs_attention: 4, in_progress: 1, waiting: 0, review: 4 }, finished: [], waiting: [],
    needs_attention: [
      item('q', 'Pick a date', 'needs_answer', { needs_answer: true, mine: true, ...bob }),
      item('qb', 'Choose the paper', 'needs_answer', { needs_answer: true, ...bob }),
      item('s', 'Choose a cover', 'needs_answer', { needs_answer: true, mine: true }),
      item('f', 'Print the posters', 'done', { outcome: 'failed', ...bob }),
    ],
    in_progress: [item('w', 'Publish field notes', 'in_progress', bob)],
    review: [item('b', 'Revise the index', 'done', bob), item('a', 'Check invite list', 'done', { mine: true, ...me }), item('o', 'Tidy the archive', 'done', { mine: true, ...bob }), item('n', 'Update the menu', 'done')],
  } }));
  await openBoard(page, testInfo, [], false);
  await visitPage(page, 'This week');
  const row = (title: string) => page.locator('.digest-list li', { hasText: title });
  // The count says what the heading says, because some of these wait for a teammate, and a row says whose answer.
  await expect(page.locator('.digest-counts [data-lane="needs_attention"]')).toHaveText('4 need attention');
  await expect(row('Pick a date').locator('.digest-status')).toHaveText('Needs your answer');
  await expect(row('Choose the paper').locator('.digest-status')).toHaveText('Waiting for an answer');
  await expect(row('Choose a cover').locator('.digest-status')).toHaveText('Needs your answer');
  // I sent the question's request and Bob owns it: either of us may answer, so it waits for me, as on the board.
  await expect(row('Pick a date').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Choose the paper').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Choose a cover').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Tidy the archive').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  // Unlike the board, this page lists a teammate's failed run as open, so its owner's face stays.
  await expect(row('Print the posters').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Revise the index').locator('.turn-face')).toHaveAccessibleName('Waiting for Bob Lee');
  await expect(row('Check invite list').locator('.turn-face')).toHaveAccessibleName('Waiting for you');
  await expect(row('Update the menu').locator('.turn-face')).toHaveCount(0);
  await expect(row('Publish field notes').locator('.turn-face')).toHaveCount(0);
});
