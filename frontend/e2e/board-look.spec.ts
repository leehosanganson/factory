import { expect, test, type Page } from './fixture.js';
import { colour } from './colours.js';
import { visitPage } from './navigation.js';
import { chooseProject } from './controls.js';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

// The board, an opened ticket and the Inbox say what they can with place, marks and faces, and what a card waits for with its own words.
// The range examples use day before month; the app formats dates in the browser locale.
test.use({ locale: 'en-GB' });
const day = (days: number) => new Date(Date.now() + days * 86400_000).toLocaleDateString('en-CA');
const ago = (hours: number) => new Date(Date.now() - hours * 3600_000).toISOString();
const reason = 'The tests kept failing after three attempts';
const rows = () => [
  todoRow('free', 'Plan the summer menu', { position: 9, due_date: day(3), priority: 'urgent', labels: ['Docs'], updated_at: ago(50) }),
  { ...todoRow('ask', 'Pick a colour', { position: 8, status: 'needs_answer', agent: 'Codex', assigned_agent: 'codex', updated_at: ago(5) }), question: 'Blue or green?' },
  todoRow('late', 'Order the chairs', { position: 7, status: 'in_progress', agent: 'Codex', assigned_agent: 'codex', due_date: day(-3) }),
  todoRow('broken', 'Update the client', { position: 6, status: 'done', outcome: 'failed', failure_reason: reason, agent: 'Codex', assigned_agent: 'codex' }),
] as ReturnType<typeof todoRow>[];
const box = async (page: Page, selector: string) => (await page.locator(selector).first().boundingBox())!;

async function openBoard(page: Page, list = rows(), phone = false) {
  await page.setViewportSize(phone ? { width: 390, height: 844 } : { width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const state = await mockTickets(page, list);
  await signIn(page, test.info());
  return state;
}

test('phone cards keep the start, deadline and turn legible', async ({ page }) => {
  const title = 'Launch a new product with a regional manufacturing partner and organise a public preview for the design team';
  await openBoard(page, [
    todoRow('span', title, { start_date: '2031-03-02', due_date: '2031-03-12', owner: 'bob', owner_name: 'Bob Lee' }),
    todoRow('start', 'Book venue', { start_date: '2031-01-10' }),
    rows()[2],
  ], true);
  const span = card(page, 'span');
  await expect(span.locator('.ticket-open > span')).toHaveAttribute('title', new RegExp(title));
  await expect(span.locator('.ticket-start time')).toHaveText('From 2 Mar');
  expect((await span.locator('.ticket-start').boundingBox())!.width).toBeGreaterThan(12);
  expect((await span.locator('.ticket-due').boundingBox())!.width).toBeGreaterThan(30);
  await expect(card(page, 'start').locator('.ticket-start')).toHaveText('From 10 Jan');
  // The month stands once, so a label still has room; the start alone keeps its month.
  await expect(span.locator('.ticket-start .visually-hidden')).toHaveText(['From ', ' Mar']);
  await expect(card(page, 'start').locator('.ticket-start .visually-hidden')).toHaveCount(0);
  const live = card(page, 'late');
  await expect(live.locator('.ticket-due')).toHaveCSS('background-color', await colour(page, 'bad-tint'));
  await expect(live.locator('.agent-face')).toHaveCSS('background-image', 'none');
  for (const face of [span.locator('.ticket-face'), live.locator('.agent-face')]) await expect(face).toHaveCSS('font-size', '12px');
});

test('lanes keep their width and scroll sideways, and the page does not', async ({ page }) => {
  await openBoard(page, [...rows(), todoRow('hand', 'Check the chairs', { status: 'done', agent: 'Codex' }), todoRow('old', 'Buy paint', { completed_at: ago(3) })]);
  for (const width of [820, 1180, 1440, 1920]) {
    await page.setViewportSize({ width, height: 900 });
    const lanes = page.locator('.ticket-lanes');
    await expect.poll(() => lanes.evaluate((track) => Math.min(...Array.from(track.children, (lane) => Math.round(lane.getBoundingClientRect().width))))).toBeGreaterThanOrEqual(264);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
    const done = page.locator('[data-lane="done"]');
    await lanes.evaluate((track) => { track.scrollLeft = track.scrollWidth; });
    const end = (await done.boundingBox())!;
    expect(end.x + end.width, String(width)).toBeLessThanOrEqual(width);
    for (const item of await lanes.locator('.ticket').all()) expect(await item.locator('.ticket-face').count()).toBeLessThanOrEqual(1);
  }
});

test('a card with everything on it keeps one row, and its tooltip names what was left out', async ({ page }) => {
  await openBoard(page, [todoRow('full', 'Plan the summer menu', { status: 'done', project: 'web-app', agent: 'Codex', assigned_agent: 'codex', priority: 'urgent', labels: ['Design', 'Writing'], start_date: day(20), due_date: day(40), check: 'check_failed' }), todoRow('other', 'Order clay', { project: 'pottery' })]);
  await page.setViewportSize({ width: 820, height: 900 });
  const full = card(page, 'full');
  const row = full.locator('.ticket-label');
  await expect(full.getByRole('img', { name: 'A check failed' })).toBeVisible();
  await expect(full.locator('.ticket-face')).toHaveCount(1);
  await expect(row).toHaveAttribute('data-drop', /labels/);
  await expect(full.locator('.ticket-open')).toHaveAttribute('title', /Labels: Design, Writing/);
  // The project's name is whole or gone, never cut.
  expect(await full.locator('.ticket-project').evaluate((name) => name.clientWidth <= 1 || name.scrollWidth <= name.clientWidth)).toBe(true);
  const outside = await row.evaluate((element) => {
    const bounds = element.getBoundingClientRect();
    return Array.from(element.children).filter((item) => { const at = item.getBoundingClientRect(); return at.width && (at.left < bounds.left - 1 || at.right > bounds.right + 1 || at.height > 40); }).map((item) => item.className);
  });
  expect(outside).toEqual([]);
});

test('an urgent, overdue card still shows its project mark at the start of the row', async ({ page }) => {
  await openBoard(page, [todoRow('late', 'Order the chairs', { project: 'web-app', priority: 'urgent', labels: ['Design'], start_date: '2020-03-02', due_date: '2020-03-22', owner: 'bob', owner_name: 'Bob Lee' }), todoRow('other', 'Order clay', { project: 'pottery' })]);
  await page.setViewportSize({ width: 820, height: 900 });
  const [mark, title] = await Promise.all([card(page, 'late').locator('.card-place').boundingBox(), card(page, 'late').locator('.ticket-open > span').boundingBox()]);
  expect(mark!.width).toBeGreaterThan(12);
  expect(Math.abs(mark!.x - title!.x)).toBeLessThan(2);
});

test('a failed ticket has the full width, so it keeps its time and weekday', async ({ page }) => {
  const [, , , broken] = rows();
  await openBoard(page, [{ ...broken!, updated_at: ago(50), due_date: '2031-03-12' }]);
  await expect(page.locator('[data-lane="failed"]')).toBeVisible();
  const failed = card(page, 'broken');
  expect((await failed.locator('.ticket-when').boundingBox())!.width).toBeGreaterThan(10);
  await expect(failed.locator('.ticket-label')).not.toHaveAttribute('data-drop', /weekday/);
});

test('on a small computer every lane keeps its icon and its heading on one line', async ({ page }) => {
  await openBoard(page, Array.from({ length: 12 }, (_, i) => todoRow(`review-${i}`, `Check page ${i}`, { status: 'done', agent: 'Codex', assigned_agent: 'codex' })));
  await page.setViewportSize({ width: 1000, height: 700 });
  const heading = page.locator('.lane-heading').filter({ hasText: 'Ready to review' });
  await expect(heading.locator('.lane-count')).toHaveText('12');
  const [icon, words, count, lane] = await Promise.all([heading.locator('svg'), heading.locator('h2'), heading.locator('.lane-count'), page.locator('.ticket-lane').filter({ has: heading })].map(async part => (await part.boundingBox())!));
  expect(icon.width).toBe(16);
  expect(words.height).toBeLessThan(24);
  expect(count.x).toBeGreaterThanOrEqual(words.x + words.width);
  expect(count.x + count.width).toBeLessThanOrEqual(lane.x + lane.width);
});

test('narrow lanes keep project names and show the date with or without an owner', async ({ page }) => {
  const due_date = '2031-03-03';
  await openBoard(page, [
    todoRow('one', 'Add a gluten-free menu', { project: 'Kitchen', owner: 'bob', owner_name: 'Bob Lee', due_date }),
    todoRow('two', 'Print the menu', { project: 'Cafe', due_date }),
    rows()[1], rows()[2],
  ]);
  await page.setViewportSize({ width: 1024, height: 768 });
  for (const id of ['one', 'two']) {
    const item = card(page, id);
    await expect(item.locator('.ticket-project')).not.toHaveCSS('width', '1px');
    await expect(item.locator('.ticket-due')).toHaveText('Due Mon 3 Mar');
    await expect(item.locator('.due-weekday')).toHaveCSS('width', '1px');
    expect((await item.locator('.ticket-due').boundingBox())!.width).toBeGreaterThan(30);
  }
});

test('a card shows a range of days only when both ends are clear', async ({ page }) => {
  await openBoard(page, [
    todoRow('months', 'Order the tiles', { position: 9, start_date: '2031-02-27', due_date: '2031-03-03' }),
    todoRow('years', 'Rent the hall', { position: 8, start_date: '2030-12-26', due_date: '2031-12-28' }),
    todoRow('one', 'Send the invoice', { position: 7, start_date: '2031-03-05', due_date: '2031-03-05' }),
    todoRow('late', 'Order the chairs', { position: 6, start_date: '2020-03-17', due_date: '2020-03-22' }),
    { ...todoRow('done', 'Paint the door', { status: 'done', start_date: '2020-03-17', due_date: '2020-03-22' }), completed_at: ago(2) },
  ]);
  // Both months stand on the card, also when only the year differs.
  await expect(card(page, 'months').locator('.ticket-start time')).toHaveText('From 27 Feb');
  await expect(card(page, 'years').locator('.ticket-start time')).toHaveText('From 26 Dec');
  for (const id of ['months', 'years']) await expect(card(page, id).locator('.ticket-start .visually-hidden')).toHaveText(['From ']);
  await expect(card(page, 'months').locator('.ticket-due')).toHaveText('Due Mon 3 Mar');
  // The dash has the same small space on both sides.
  const [time, dash, due] = await card(page, 'months').locator('.ticket-label').evaluate(row => {
    const text = document.createRange();
    text.selectNodeContents(row.querySelector('.ticket-due')!.lastChild!);
    return [row.querySelector('.ticket-start time')!.getBoundingClientRect(), row.querySelector('.ticket-start > span[aria-hidden]')!.getBoundingClientRect(), text.getBoundingClientRect()].map(({ left, right }) => ({ left, right }));
  });
  expect(Math.abs((dash.left - time.right) - (due.left - dash.right))).toBeLessThanOrEqual(1);
  // One day, a day that has passed and a finished request show the due day alone; the tip still names the start.
  for (const id of ['one', 'late', 'done']) await expect(card(page, id).locator('.ticket-start')).toHaveCount(0);
  await expect(card(page, 'late').locator('.ticket-due')).toHaveText('Overdue · Sun 22 Mar');
  for (const id of ['late', 'done']) await expect(card(page, id).locator('.ticket-open')).toHaveAttribute('title', /From Tue 17 Mar/);
});

test('what a narrow card leaves out is in its tip, and the title is not read twice', async ({ page }) => {
  await openBoard(page, [
    todoRow('span', 'Launch the new shop', { position: 9, start_date: '2031-02-27', due_date: '2031-03-03', labels: ['Launch', 'Design'], priority: 'urgent', owner: 'bob', owner_name: 'Bob Lee' }),
    todoRow('late', 'Order the chairs', { position: 7, status: 'in_progress', agent: 'Codex', assigned_agent: 'codex', start_date: '2020-03-17', due_date: '2020-03-22' }),
    rows()[1], { ...rows()[2], id: 'review', status: 'done', check: 'unchecked' },
  ]);
  await page.setViewportSize({ width: 1024, height: 768 });
  await expect(card(page, 'span').locator('.ticket-start')).not.toHaveCSS('width', '1px');
  const open = card(page, 'span').locator('.ticket-open');
  await expect(open).toHaveAttribute('title', /Labels: Launch, Design/);
  await expect(open).not.toHaveAttribute('title', /Launch the new shop/);
  await expect(open.locator('> span')).toHaveAttribute('title', /^Launch the new shop · /);
  const late = card(page, 'late');
  await expect(late.locator('.due-day')).not.toHaveCSS('width', '1px');
  await expect(late.locator('.ticket-open')).toHaveAttribute('title', /From Tue 17 Mar/);
});

test('Everyone has no dot when the team has no unfinished request', async ({ page }) => {
  const read = page.waitForResponse('**/ui/api/v1/threads?scope=project');
  await page.route('**/ui/api/v1/threads?scope=project', route => route.fulfill({ json: { threads: [] } }));
  await openBoard(page, []);
  await read;
  await expect(page.locator('.empty-requests')).toBeVisible();
  expect(await page.getByRole('button', { name: 'Everyone', exact: true }).evaluate(button => getComputedStyle(button, '::after').content)).toBe('none');
});

test('an empty Mine points to Everyone when the team preview finds work', async ({ page }) => {
  await page.route('**/ui/api/v1/threads?scope=project', route => route.fulfill({ json: { threads: [todoRow('other', 'Book venue', { mine: false })] } }));
  await openBoard(page, []);
  await expect(page.getByRole('heading', { name: 'Latest tickets' })).toBeVisible();
  const everyone = page.getByRole('button', { name: 'Everyone', exact: true });
  const dot = await everyone.evaluate(button => getComputedStyle(button, '::after').backgroundColor);
  expect(dot).toBe(await colour(page, 'accent'));
  await page.locator('#new-request').click();
  await page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Ticket title', { exact: true }).press('Escape');
  await expect(page.locator('.empty-requests')).toBeVisible();
  await expect(page.locator('.drafts-tray')).toHaveCount(0);
});

async function saveDraft(page: Page, words: string) {
  await page.locator('#new-request').click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill(words);
  await page.getByRole('button', { name: 'Save draft', exact: true }).click();
}

for (const phone of [false, true]) {
  test(`a card shows the question above the details and opens the ticket on a ${phone ? 'phone' : 'computer'}`, async ({ page }) => {
    await openBoard(page, rows(), phone);
    const request = card(page, 'ask');
    const asked = (await request.locator('.ticket-reason').boundingBox())!;
    const details = (await request.locator('.ticket-label').boundingBox())!;
    expect(asked.y + asked.height).toBeLessThanOrEqual(details.y);
    expect((await request.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await card(page, 'ask').locator('.ticket-open').click();
    await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toBeVisible();
  });
}

test('a card draws its due day, and an empty assignee, instead of spelling them out', async ({ page }) => {
  await openBoard(page);
  const seen = (id: string, part: string) => card(page, id).locator(part).evaluate((element) => [...element.querySelectorAll('*'), element].flatMap((node) => [...node.childNodes].filter((child) => child.nodeType === 3 && child.parentElement!.getBoundingClientRect().width > 1).map((child) => child.textContent)).join('').trim());
  await expect(page.locator('.ticket-lanes .ticket-when')).toHaveCount(0);
  await expect(card(page, 'free').locator('.ticket-due > svg')).toHaveCSS('width', '1px');
  await expect(card(page, 'late').locator('.ticket-due > svg')).not.toHaveCSS('width', '1px');
  expect(await seen('free', '.ticket-due')).not.toContain('Due');
  await expect(card(page, 'free').locator('.ticket-due')).toContainText('Due');
  expect(await seen('late', '.ticket-due')).toContain('Overdue');
  const empty = card(page, 'free').getByRole('button', { name: 'Assignee: No one', exact: true });
  await expect(empty).toHaveText('');
  await expect(empty.locator('svg')).toHaveCSS('border-style', 'dashed');
  // The run that failed is the only lane heading in red.
  const color = (lane: string) => page.locator(`[data-lane="${lane}"] .lane-heading > svg`).evaluate((icon) => getComputedStyle(icon).color);
  const bad = await page.evaluate(() => { const probe = document.body.appendChild(document.createElement('i')); probe.style.color = 'var(--bad)'; const value = getComputedStyle(probe).color; probe.remove(); return value; });
  expect(await color('failed')).toBe(bad);
  expect(await color('work')).not.toBe(bad);
});

test('on a computer the five open lanes share one height, and on a phone an empty lane is left out', async ({ page }) => {
  await openBoard(page, rows().slice(0, 2));
  await expect(page.locator('.ticket-lanes > .ticket-lane')).toHaveCount(5);
  const heights = await page.locator('.ticket-lanes > .ticket-lane').evaluateAll((lanes) => lanes.map((lane) => Math.round(lane.getBoundingClientRect().height)));
  expect(heights).toHaveLength(5);
  expect(new Set(heights).size).toBe(1);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Needs you', 'Todo']);
});

test('drafts are their own group above the lanes, and the board shows no numbers before it has loaded', async ({ page }) => {
  await openBoard(page);
  await saveDraft(page, 'Fold the leaflets');
  const tray = page.locator('.drafts-tray');
  await expect(tray.locator('summary')).toHaveText('Drafts1');
  await expect(page.locator('.ticket-lanes .drafts-tray')).toHaveCount(0);
  expect((await box(page, '.drafts-tray')).y).toBeLessThan((await box(page, '.ticket-lanes')).y);
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads?limit=50', async (route) => { await held; await route.fallback(); });
  await page.reload();
  await expect(tray).toBeVisible();
  await expect(page.locator('.loading-rows').first()).toBeAttached();
  await expect(page.locator('.ticket-lanes')).toHaveCount(0);
  release();
  await expect(card(page, 'free')).toBeVisible();
});

test('Clear search puts the focus on Filter, and only a longer list mentions what is loaded', async ({ page }) => {
  await openBoard(page);
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByLabel('Search tickets').fill('nothing like this');
  await expect(page.locator('[data-message="note"]', { hasText: 'No matching tickets' })).toHaveText('No matching tickets Clear search');
  // A search that finds nothing leaves no empty lanes behind, only Todo with its add button.
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Todo']);
  await page.getByRole('button', { name: 'Clear search', exact: true }).click();
  await expect(page.locator('.filter-button')).toBeFocused();
  await expect(card(page, 'free')).toBeVisible();
});

for (const colorScheme of ['light', 'dark'] as const) test(`Mine and Everyone are a quiet pair in ${colorScheme}: the choice is underlined and New ticket lines up with Inbox`, async ({ page }) => {
  await page.emulateMedia({ colorScheme });
  await openBoard(page);
  const look = (selector: string) => page.locator(selector).first().evaluate((element) => { const style = getComputedStyle(element); return [style.backgroundColor, style.color]; });
  const [filled] = await look('#new-request');
  const clear = 'rgba(0, 0, 0, 0)';
  const accent = await colour(page, 'accent');
  const chosen = '.board-scope [aria-pressed="true"]';
  expect(await look(chosen)).toEqual([clear, accent]);
  expect(await page.locator(chosen).evaluate(el => getComputedStyle(el, '::before').height)).toBe('2px');
  expect(await look('#new-request')).toEqual([clear, accent]);
  expect((await look('.board-scope'))[0]).toBe(clear);
  const inbox = '.sidebar nav a';
  expect((await box(page, '#new-request')).height).toBe((await box(page, inbox)).height);
  expect((await box(page, '#new-request svg')).x).toBe((await box(page, inbox + ' svg')).x);
  expect((await look('.board-scope [aria-pressed="false"]'))[0]).toBe('rgba(0, 0, 0, 0)');
  const waiting = page.locator('.waiting-toggle');
  await waiting.click();
  await expect(waiting).toHaveAttribute('aria-pressed', 'true');
  await page.mouse.move(0, 0);
  const [ground, words] = await look('.waiting-toggle');
  expect(ground).not.toBe(filled);
  expect(ground).not.toBe(words);
});

test('a ticket stacks its facts, with its priority named and coloured', async ({ page }) => {
  await openBoard(page);
  await card(page, 'free').locator('.thread-select').click();
  const facts = page.locator('.request-peek .ticket-facts');
  const priority = facts.getByRole('button', { name: 'Urgent priority', exact: true });
  await expect(priority).toHaveText('Urgent');
  await expect(priority).toHaveCSS('color', await colour(page, 'bad'));
  await expect(priority).toHaveAttribute('title', 'Urgent priority');
  const middles = await Promise.all([facts.locator('.status-chip'), facts.getByRole('button', { name: 'Assignee: No one' }), priority].map(async (item) => { const at = (await item.boundingBox())!; return Math.round(at.y + at.height / 2); }));
  expect(middles[0]).toBeLessThan(middles[1]);
  expect(middles[1]).toBeLessThan(middles[2]);
});

for (const phone of [false, true]) {
  test(`an Inbox row says what the ticket asks for on a ${phone ? 'phone' : 'computer'}`, async ({ page }) => {
    await page.route('**/ui/api/v1/notifications**', (route) => route.request().method() === 'GET'
      ? route.fulfill({ json: { has_more: false, notifications: [
        { id: 3, thread_id: 'ask', status: 'needs_answer', title: 'Pick a colour', created_at: ago(1) },
        { id: 2, thread_id: 'broken', status: 'done', title: 'Update the client', created_at: ago(2) },
        { id: 1, thread_id: 'free', status: 'assigned', title: 'Plan the summer menu', created_at: ago(3) },
      ] } }) : route.fallback());
    await openBoard(page, rows(), phone);
    await visitPage(page, 'Inbox');
    await expect(page.locator('.notice-ask')).toHaveText(['Blue or green?', 'Assigned to you', reason]);
    const row = page.locator('.notice-row').first();
    await expect(row.getByRole('button', { name: 'Pick a colour', exact: true })).toHaveAccessibleDescription('Blue or green?');
    const [title, ask] = [(await row.locator('.notice-title > :first-child').boundingBox())!, (await row.locator('.notice-ask').boundingBox())!];
    expect(ask.x).toBe(title.x);
    expect(ask.y).toBeGreaterThanOrEqual(title.y + title.height);
    await row.getByRole('button', { name: 'Answer: Pick a colour' }).click();
    await expect(page).toHaveURL(/#request\/ask$/);
  });
}

test('an Inbox row about a teammate\'s ticket asks nothing of me and keeps to the fixed reasons', async ({ page }) => {
  const theirs = { mine: false, owner: 'bob', owner_name: 'Bob Lee', owner_mine: false, agent: 'Codex' };
  await page.route('**/ui/api/v1/notifications**', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { has_more: false, notifications: [
      { id: 4, thread_id: 'asked', status: 'comment', count: 2, title: 'Pick a font', created_at: ago(1) },
      { id: 3, thread_id: 'waits', status: 'needs_answer', title: 'Pick a paper', created_at: ago(2) },
      { id: 2, thread_id: 'private', status: 'done', title: 'Call the bank', created_at: ago(3) },
      { id: 1, thread_id: 'shared', status: 'done', title: 'Print the menu', created_at: ago(4) },
    ] } }) : route.fallback());
  await openBoard(page, [
    ...rows(),
    todoRow('asked', 'Pick a font', { ...theirs, status: 'needs_answer' }),
    todoRow('waits', 'Pick a paper', { ...theirs, status: 'needs_answer' }),
    todoRow('private', 'Call the bank', { ...theirs, status: 'done', outcome: 'failed', failure_reason: 'The bank said no' }),
    { ...todoRow('shared', 'Print the menu', { ...theirs, status: 'done', outcome: 'failed', failure_reason: 'The agent ran out of time' }), failure: 'timeout' } as ReturnType<typeof todoRow>,
  ]);
  await visitPage(page, 'Inbox');
  await expect(page.locator('.notice-ask')).toHaveText(['2 new comments', 'Waiting for an answer', 'Run failed', 'The agent ran out of time']);
  await expect(page.locator('.notification-list')).not.toContainText('The bank said no');
});

test('a draft dropped on the Working heading is sent once, also when only what waits for me shows', async ({ page }) => {
  const state = await openBoard(page, [rows()[1]]);
  await saveDraft(page, 'Fold the leaflets');
  const words = page.locator('.draft-task');
  if (!await words.isVisible()) await page.locator('.drafts-tray summary').click();
  await page.locator('.waiting-toggle').click();
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Working', 'Needs you']);
  const zone = page.getByRole('region', { name: 'Working drop zone', exact: true });
  const heading = page.getByRole('heading', { name: 'Working', exact: true });
  const start = async (from: ReturnType<Page['locator']>) => {
    await from.hover();
    await page.mouse.down();
    await page.mouse.move(700, 700, { steps: 4 });
  };
  // A ticket is not a draft, so it finds nowhere to be sent.
  await start(card(page, 'ask').locator('.ticket-open'));
  await expect(zone).toHaveCount(0);
  await page.mouse.up();
  expect(state.created).toHaveLength(0);
  await start(words);
  await expect(zone).toBeVisible();
  const at = (await heading.boundingBox())!;
  await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2, { steps: 4 });
  await page.mouse.up();
  await expect.poll(() => state.created.length).toBe(1);
  expect(state.created[0]).toMatchObject({ task: 'Fold the leaflets' });
  await expect(page.locator('.drafts-tray')).toHaveCount(0);
  expect(state.created).toHaveLength(1);
});

for (const older of [true, false]) {
  test(`a search that finds nothing ${older ? 'says that older requests were not searched' : 'says only that when every request is loaded'}`, async ({ page }) => {
    await mockTickets(page, rows());
    await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: rows(), has_more: older, next_cursor: older ? 'next' : undefined } }));
    await signIn(page, test.info());
    await expect(card(page, 'ask')).toBeVisible();
    await page.locator('.page-actions .filter-button').click();
    await page.locator('.board-search input').fill('nothing like this');
    await expect(page.locator('.workbench p[data-message="note"]').filter({ hasText: 'No matching tickets' })).toContainText(older ? 'No matching tickets in the loaded history' : /^No matching tickets(?! in)/);
  });
}
