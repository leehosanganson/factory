import { expect, test, type Page } from './fixture.js';
import { visitPage } from './navigation.js';
import { chooseProject } from './controls.js';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

// The board, an opened ticket and the Inbox say what they can with place, marks and faces, and what a card waits for with its own words.
const day = (days: number) => new Date(Date.now() + days * 86400_000).toLocaleDateString('en-CA');
const ago = (hours: number) => new Date(Date.now() - hours * 3600_000).toISOString();
const reason = 'The tests kept failing after three attempts';
const rows = () => [
  todoRow('free', 'Plan the summer menu', { position: 9, due_date: day(3), priority: 'urgent', labels: ['Docs'], updated_at: ago(50) }),
  { ...todoRow('ask', 'Pick a colour', { position: 8, status: 'needs_answer', agent: 'Codex', assigned_agent: 'codex' }), question: 'Blue or green?' },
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

async function saveDraft(page: Page, words: string) {
  await page.locator('#new-request').click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Request', { exact: true }).fill(words);
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
}

for (const phone of [false, true]) {
  test(`a card that asks shows the question, then an Answer button at the end of its details on a ${phone ? 'phone' : 'computer'}`, async ({ page }) => {
    await openBoard(page, rows(), phone);
    const answer = card(page, 'ask').getByRole('button', { name: 'Answer: Pick a colour', exact: true });
    await expect(answer).toBeVisible();
    await expect(answer.getByRole('tooltip', { includeHidden: true })).toHaveText('Answer');
    const [asked, details, button, whole] = [(await card(page, 'ask').locator('.ticket-reason').boundingBox())!, (await card(page, 'ask').locator('.ticket-label').boundingBox())!, (await answer.boundingBox())!, (await card(page, 'ask').boundingBox())!];
    expect(asked.y + asked.height).toBeLessThanOrEqual(details.y);
    expect(Math.abs(button.y + button.height / 2 - details.y - details.height / 2)).toBeLessThanOrEqual(2);
    expect(button.x + button.width).toBeLessThanOrEqual(whole.x + whole.width);
    expect(button.width).toBe(button.height);
    if (phone) expect(button.height).toBeGreaterThanOrEqual(44);
    await answer.click();
    await expect(page.getByRole('dialog', { name: 'Request review', exact: true })).toBeVisible();
  });
}

test('a card draws its due day, its age and an empty assignee instead of spelling them out', async ({ page }) => {
  await openBoard(page);
  const seen = (id: string, part: string) => card(page, id).locator(part).evaluate((element) => [...element.querySelectorAll('*'), element].flatMap((node) => [...node.childNodes].filter((child) => child.nodeType === 3 && child.parentElement!.getBoundingClientRect().width > 1).map((child) => child.textContent)).join('').trim());
  expect(await seen('free', '.ticket-when')).toBe('2d');
  await expect(card(page, 'free').locator('.ticket-when')).toHaveText('2d ago');
  await expect(card(page, 'free').locator('.ticket-due > svg')).toBeVisible();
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

test('on a computer the lanes are wells of one height, and on a phone an empty lane is left out', async ({ page }) => {
  await openBoard(page, rows().slice(0, 2));
  const heights = await page.locator('.ticket-lanes > .ticket-lane').evaluateAll((lanes) => lanes.map((lane) => Math.round(lane.getBoundingClientRect().height)));
  expect(heights).toHaveLength(4);
  expect(new Set(heights).size).toBe(1);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Todo', 'Needs you']);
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
  await page.getByLabel('Search requests').fill('nothing like this');
  await expect(page.locator('[data-message="note"]', { hasText: 'No matching requests' })).toHaveText('No matching requests Clear search');
  // A search that finds nothing leaves no empty lanes behind, only Todo with its add button.
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Todo']);
  await page.getByRole('button', { name: 'Clear search', exact: true }).click();
  await expect(page.locator('.filter-button')).toBeFocused();
  await expect(card(page, 'free')).toBeVisible();
});

test('Mine and Everyone are a quiet pair: only New request is filled with the accent', async ({ page }) => {
  await openBoard(page);
  const look = (selector: string) => page.locator(selector).first().evaluate((element) => { const style = getComputedStyle(element); return [style.backgroundColor, style.color]; });
  const [filled] = await look('#new-request');
  expect((await look('.board-scope [aria-pressed="true"]'))[0]).not.toBe(filled);
  const waiting = page.locator('.waiting-toggle');
  await waiting.click();
  await expect(waiting).toHaveAttribute('aria-pressed', 'true');
  await page.mouse.move(0, 0);
  const [ground, words] = await look('.waiting-toggle');
  expect(ground).not.toBe(filled);
  expect(ground).not.toBe(words);
});

test('a ticket keeps its facts on one line, with its priority as the same mark as on its card', async ({ page }) => {
  await openBoard(page);
  await card(page, 'free').locator('.thread-select').click();
  const facts = page.locator('.request-peek .ticket-facts');
  const priority = facts.getByRole('button', { name: 'Urgent priority', exact: true });
  await expect(priority).toHaveText('');
  await expect(priority).toHaveAttribute('title', 'Urgent priority');
  const middles = await Promise.all([facts.locator('.status-chip'), facts.getByRole('button', { name: 'Assignee: No one' }), priority].map(async (item) => { const at = (await item.boundingBox())!; return Math.round(at.y + at.height / 2); }));
  expect(Math.max(...middles) - Math.min(...middles)).toBeLessThanOrEqual(2);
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
    await expect(page.locator('.notice-ask')).toHaveText(['Blue or green?', reason, 'Assigned to you']);
    const row = page.locator('.notice-row').first();
    await expect(row.getByRole('button', { name: 'Pick a colour', exact: true })).toHaveAccessibleDescription('Blue or green?');
    const [title, ask] = [(await row.locator('.notice-title > :first-child').boundingBox())!, (await row.locator('.notice-ask').boundingBox())!];
    // Beside the title on a computer, under it on a phone.
    if (phone) expect(ask.y).toBeGreaterThanOrEqual(title.y + title.height);
    else expect(Math.abs(ask.y - title.y)).toBeLessThanOrEqual(2);
  });
}
