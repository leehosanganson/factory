import { chooseOption, nativeField } from './controls.js';
import { expect, test, reopen } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Every main page shares one layout: a header row with the only h1 and the tools, one message slot, then the body.
// The Requests board keeps at most four lanes side by side, with Failed above and Done and Stopped rows below.

async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
}

async function signIn(page: Page, token: string) {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true, level: 1 })).toBeVisible();
}

const created = '2026-12-10T09:00:00Z';
const goal = {
  goal: { id: 'goal_launch', project: 'fixture', name: 'Launch the spring menu', description: '', closed: false, can_edit: true, created_by: 'Operator', created_at: created, updated_at: created },
  progress: { total: 0, done: 0, in_progress: 0, needs_attention: 0 },
  requests: [], pull_requests: [],
};

// serveFolder answers the notebook calls for one notebook with one page and its History.
async function serveFolder(page: Page) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const parts = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '').split('/').filter(Boolean);
    const info = { file: 'plan.md', title: 'Renovation plan', hash: 'x', size: 4, updated_at: created };
    if (!parts.length) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (parts.length === 3) return route.fulfill({ json: { page: info, content: 'Plan' } });
    if (parts[3] === 'history') return route.fulfill({ json: { versions: [{ id: 'v1', time: created, who: 'You', description: 'You edited Renovation plan' }], truncated: false } });
    return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
  });
  await page.route('**/ui/api/v1/goals/goal_launch', (route) => route.fulfill({ json: goal }));
}

const mainPages = [
  ['Board', '#workbench', 'Board'],
  ['Assets', '#everything', 'Assets'],
  ['Inbox', '#inbox-title', 'Inbox'],
  ['Account', '#account', 'Account'],
  ['Users', '#users', 'Users'],
  ['Notebook', '#notebook/house-plan', 'House renovation plan'],
  ['Calendar', '#calendar', /^Calendar, /],
  ['Goals', '#goals', 'Goals'],
  ['Goal page', '#goal/goal_launch', 'Launch the spring menu'],
  ['This week', '#digest', /This week|\d/],
  ['Notifications', '#settings/notifications', 'Notifications'],
  ['History', '#notebook/house-plan/plan.md/history', 'History'],
  ['Settings', '#settings', 'Settings'],
  ['Settings section', '#settings/code', 'Code'],
  ['Add agent', '#agents/+', 'Add agent'],
  ['Schedules', '#operations', 'Schedules'],
] as const;

// geometry measures where the header sits against the page: the gap from the header to the first content, whether
// the tools share the title row, and where a back arrow's glyph sits against the page's left edge.
const geometry = (frame: Element) => {
  const box = (el: Element | null | undefined) => el?.getBoundingClientRect();
  const head = box(frame.querySelector('.page-head'))!;
  const h1 = box(frame.querySelector('.page-head h1'))!;
  const actions = frame.querySelector('.page-head > .page-actions');
  // On phones the board puts its scope below the title and its actions beside it.
  const tools = box(actions && getComputedStyle(actions).display === 'contents' ? actions.querySelector('.board-waits') : actions);
  const scope = box(frame.querySelector('.board-tools.is-line'));
  let first: DOMRect | undefined;
  for (const el of frame.querySelectorAll('.page-messages *, .page-content *')) {
    const rect = el.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0) { first = rect; break; }
  }
  return {
    height: head.height,
    scopeGap: scope && tools ? scope.top - tools.bottom : null,
    singleLine: !frame.querySelector('.page-subtitle') && h1.height <= parseFloat(getComputedStyle(frame.querySelector('h1')!).lineHeight) + 1,
    content: box(frame.querySelector('.page-content'))!.left,
    gap: first ? first.top - head.bottom : null,
    toolsOnTitleRow: !tools || (tools.top < h1.bottom && tools.bottom > h1.top),
    backGlyph: (box(frame.querySelector('.page-head > .icon-action svg'))?.left ?? null) as number | null,
    left: head.left + parseFloat(getComputedStyle(frame.querySelector('.page-head')!).paddingLeft),
    titleLeft: h1.left,
  };
};

for (const [width, height] of [[1280, 900], [1920, 1080], [390, 844]] as const) {
  test(`every main page uses the one page layout at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await serveFolder(page);
    await signIn(page, (await fixture()).token);
    const heights = new Map<string, number>();
    const gaps = new Map<string, number>();
    for (const [name, hash, title] of mainPages) {
      await test.step(name, async () => {
        await page.evaluate((target) => { location.hash = target; }, hash);
        const frame = page.locator('main .page-frame');
        await expect(frame).toHaveCount(1);
        const heading = frame.locator(':scope > .page-head h1');
        await expect(heading).toHaveText(title);
        await expect(page.locator('h1')).toHaveCount(1);
        // Header, message slot and body come in that order, so keyboard order is title, tools, then body.
        await expect(frame.locator(':scope > *')).toHaveCount(3);
        expect(await frame.evaluate((el) => [...el.children].map((child) => child.className))).toEqual(['page-head', 'page-messages', 'page-content']);
        const order = await frame.evaluate((el) => {
          const h1 = el.querySelector('.page-head h1')!;
          const tools = el.querySelector('.page-head > .page-actions');
          const body = el.querySelector('.page-content')!;
          const before = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
          return { toolsAfterTitle: !tools || before(h1, tools), bodyAfterTools: before(tools ?? h1, body) };
        });
        expect(order).toEqual({ toolsAfterTitle: true, bodyAfterTools: true });
        if (width === 390) {
          expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
        }
        // The page has settled once its first content shows. The Board shows bare rows until its tickets are here, and only
        // then knows whether one waits for the person, which is a line of its own on a phone.
        await expect(frame.locator('.loading-rows')).toHaveCount(0);
        await expect(frame.locator('.page-messages > [data-message="note"]').filter({ hasText: /Loading/ })).toHaveCount(0);
        const measured = await frame.evaluate(geometry);
        // A short page fits the window with its margins, so it does not scroll.
        if (['Account', 'Add agent'].includes(name)) expect(await page.evaluate(() => document.documentElement.scrollHeight - innerHeight)).toBeLessThanOrEqual(0);
        if (width === 390 && name === 'Board') {
          expect(measured.height).toBe(101);
          expect(measured.scopeGap).toBe(4);
        } else if (measured.singleLine) heights.set(name, measured.height);
        const whole = (await frame.boundingBox())!;
        const body = (await frame.locator('.page-content').boundingBox())!;
        const edge = width === 390 ? 16 : 20;
        // An agent's pages start their title where the narrow content starts, so the arrow stands in the gutter beside it.
        if (name === 'Add agent' && width !== 390) expect(Math.abs(measured.titleLeft - measured.content)).toBeLessThanOrEqual(4);
        else expect(measured.left).toBe(whole.x + edge);
        expect(body.width).toBeCloseTo(whole.width - 2 * (body.x - whole.x));
        if (width === 390 || name === 'Board' || name === 'Calendar') expect(measured.content).toBe(measured.left);
        if (['Inbox', 'Settings', 'Goals', 'Schedules'].includes(name)) {
          expect(body.width).toBeCloseTo(Math.min(960, whole.width - 2 * edge), 0);
          if (name === 'Inbox') expect((await frame.locator('.notification-list').boundingBox())!.width).toBe(body.width);
        }
        expect(measured.toolsOnTitleRow).toBe(true);
        // A back arrow's glyph lines up with the page's left edge, so its target reaches into the gutter.
        if (measured.backGlyph !== null) expect(Math.abs(measured.backGlyph - measured.left)).toBeLessThanOrEqual(2);
        else expect(measured.titleLeft).toBe(measured.left);
        expect(measured.gap).not.toBeNull();
        gaps.set(name, measured.gap!);
      });
    }
    const header = page.locator('main .page-head');
    await page.locator('main .page-content').evaluate(body => {
      body.prepend(Object.assign(document.createElement('div'), { style: 'height: 150vh' }));
      body.append(Object.assign(document.createElement('button'), { id: 'target' }), Object.assign(document.createElement('div'), { style: 'height: 150vh' }));
      document.getElementById('target')!.scrollIntoView();
    });
    const strip = (await header.boundingBox())!;
    expect(strip.y).toBe(0);
    expect(strip.width).toBe((await page.locator('main').boundingBox())!.width);
    expect((await page.locator('#target').boundingBox())!.y).toBeGreaterThanOrEqual(strip.height);
    // One vertical rhythm: the same gap from the header to the first content on every page.
    expect(new Set(heights.values()).size, JSON.stringify(Object.fromEntries(heights))).toBe(1);
    const values = [...gaps.values()];
    expect(Math.max(...values) - Math.min(...values), JSON.stringify(Object.fromEntries(gaps))).toBeLessThanOrEqual(2);
  });
}

const now = new Date().toISOString();
const thread = (id: string, status: string, extra: Record<string, unknown> = {}) => ({ id, title: `Request ${id}`, status, mine: true, created_at: now, updated_at: now, ...extra });
const boardThreads = [
  thread('failed', 'done', { outcome: 'failed' }),
  thread('question', 'needs_answer', { owner_mine: true, owner: 'me' }),
  thread('review', 'done'),
  thread('working', 'in_progress'),
  thread('closed', 'done', { completed_at: now }),
  thread('stopped', 'done', { outcome: 'stopped' }),
];

async function openBoard(page: Page, threads: unknown[]) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads, has_more: false } }));
  await signIn(page, (await fixture()).submitterToken);
}

const box = async (page: Page, selector: string) => (await page.locator(selector).boundingBox())!;

test('the board shows five lanes side by side, Failed above and Stopped below', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  // Lanes slide in one after another; measure them at rest.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await openBoard(page, boardThreads);
  const lanes = page.locator('.ticket-lanes > .ticket-lane');
  // An empty Todo keeps its place on a wide screen, for its add button.
  await expect(lanes).toHaveCount(5);
  await expect(lanes.last().locator('h2')).toHaveText(/^Done/);
  await expect(lanes.locator('.lane-heading h2')).toHaveText(['Todo', 'Working', 'Needs you', 'Ready to review']);
  const tops = await lanes.evaluateAll((items) => items.map((item) => Math.round(item.getBoundingClientRect().top)));
  expect(new Set(tops).size).toBe(1);
  const failed = await box(page, '[data-lane="failed"]');
  const row = await box(page, '.ticket-lanes');
  expect(failed.y + failed.height).toBeLessThanOrEqual(row.y);
  // The lanes scroll to the pane's edge; the first one starts where the wide lanes do.
  expect(Math.abs(failed.x - (await lanes.first().boundingBox())!.x)).toBeLessThanOrEqual(1);
  expect(failed.width).toBeGreaterThanOrEqual(row.width - 25);
  await expect(page.getByRole('region', { name: 'Run failed', exact: true }).locator('[data-thread-id="failed"]')).toBeVisible();
  const stopped = page.getByRole('region', { name: 'Stopped', exact: true });
  expect((await stopped.boundingBox())!.y).toBeGreaterThanOrEqual(row.y + row.height);
  expect((await stopped.boundingBox())!.width).toBeGreaterThanOrEqual(row.width - 25);
  await expect(lanes.locator('.lane-count')).toHaveText(['0', '1', '1', '1', '1']);
});

test('with the request sheet open, the Requests title stays on one line and the tools wrap beside it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBoard(page, boardThreads);
  await page.locator('[data-thread-id="review"]').click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toBeVisible();
  const title = page.locator('.page-head h1');
  await expect(title).toHaveText('Board');
  // One line: the title is no taller than its line height, so no word breaks inside it.
  const lines = await title.evaluate((el) => el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight));
  expect(lines).toBeLessThan(1.5);
  const head = await box(page, '.page-head');
  const tools = await box(page, '.page-head > .page-actions');
  expect(tools.x + tools.width).toBeLessThanOrEqual(head.x + head.width + 1);
});

test('Done and Stopped rows fold away and stay folded after a reload', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBoard(page, boardThreads);
  const done = page.getByRole('region', { name: 'Done', exact: true });
  const toggle = done.getByRole('button', { name: /^Done/ });
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
  await expect(done.locator('[data-thread-id="closed"]')).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(done.locator('[data-thread-id="closed"]')).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Stopped', exact: true }).locator('[data-thread-id="stopped"]')).toBeVisible();
  await reopen(page);
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(done.locator('[data-thread-id="closed"]')).toHaveCount(0);
  await toggle.click();
  await expect(done.locator('[data-thread-id="closed"]')).toBeVisible();
});

for (const id of ['failed', 'stopped', 'working', 'review']) {
  test('the board does not say All clear with only a ' + id + ' request', async ({ page }) => {
    await openBoard(page, boardThreads.filter(row => row.id === id || row.id === 'closed'));
    await expect(page.locator(`[data-thread-id="${id}"]`)).toBeVisible();
    await expect(page.locator('.all-clear')).toHaveCount(0);
  });
}

test('the board says All clear when every request is done', async ({ page }) => {
  await openBoard(page, boardThreads.filter(row => row.id === 'closed'));
  await expect(page.locator('.all-clear')).toContainText('All clear');
});

for (const storage of ['saved', 'blocked']) {
  test('opening a ticket reads its notices and a later one is unread again, with browser storage ' + storage, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    if (storage === 'blocked') await page.addInitScript(() => {
      const refuse = () => { throw new DOMException('Blocked', 'SecurityError'); };
      Storage.prototype.getItem = refuse;
      Storage.prototype.setItem = refuse;
      Storage.prototype.removeItem = refuse;
    });
    const notice = (id: number, thread_id: string) => ({ id, thread_id, status: 'done', title: thread_id, created_at: '2026-01-01T12:00:00Z' });
    let notifications = [notice(3, 'review'), notice(2, 'failed'), notice(1, 'review')];
    await page.route('**/ui/api/v1/notifications*', (route) => route.fulfill({ json: { has_more: false, notifications } }));
    await openBoard(page, boardThreads);
    const inbox = page.locator('.sidebar').getByRole('link', { name: 'Inbox' });
    await expect(inbox).toHaveAccessibleDescription('2 unread');
    // A link, as in a phone alert, counts the same as a click on the card.
    await page.evaluate(() => { location.hash = '#request/review'; });
    await expect(inbox).toHaveAccessibleDescription('1 unread');
    await page.evaluate(() => { location.hash = '#workbench'; });
    await expect(inbox).toHaveAccessibleDescription('1 unread');
    if (storage === 'saved') {
      await reopen(page);
      await expect(inbox).toHaveAccessibleDescription('1 unread');
      notifications = [notice(4, 'review'), ...notifications];
      await reopen(page);
      await expect(inbox).toHaveAccessibleDescription('2 unread');
    }
  });
}

test('Interrupted runs come first, and the lanes stand below each other in the same order on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, boardThreads.filter((row) => row.id !== 'question'));
  await expect(page.locator('.all-clear')).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Needs you', exact: true })).toHaveCount(0);
  const lanes = page.locator('.ticket-lanes > .ticket-lane');
  await expect(lanes.locator('.lane-heading h2')).toHaveText(['Working', 'Ready to review']);
  const [first, second] = await lanes.evaluateAll((items) => items.map((item) => item.getBoundingClientRect()).map(({ left, top, bottom }) => ({ left, top, bottom })));
  expect(second.left).toBe(first.left);
  expect(second.top).toBeGreaterThanOrEqual(first.bottom);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('a request that waits for an unavailable agent says so instead of All clear', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const waiting = 'Claude Code is not available right now. This starts when it is back.';
  await openBoard(page, [thread('review', 'done'), thread('queued', 'in_progress', { queued: true, waiting })]);
  await expect(page.locator('.agent-waiting')).toHaveText('1 ticket is waiting for an agent');
  await expect(page.getByText('All clear')).toHaveCount(0);
  const reason = page.locator('article', { has: page.locator('[data-thread-id="queued"]') }).locator('.ticket-reason');
  await expect(reason).toHaveText(waiting);
  // The whole sentence shows on a phone.
  expect(await reason.evaluate((el) => el.scrollHeight <= el.clientHeight && el.scrollWidth <= el.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('Filter shows the active filter as its label and clears it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBoard(page, boardThreads);
  const tools = page.locator('.page-head .page-actions');
  const filter = tools.getByRole('button', { name: 'Filter', exact: true });
  await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
  await filter.click();
  await expect(filter).toHaveAttribute('aria-expanded', 'true');
  await chooseOption(page.getByLabel('Owner', { exact: true }), 'me');
  const active = tools.getByRole('button', { name: 'Filter: Owner: Me', exact: true });
  await expect(active).toBeVisible();
  await expect(active).toContainText('Owner: Me');
  await expect(active.locator('.filter-count')).toHaveText('1');
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await tools.getByRole('button', { name: 'Clear filters', exact: true }).click();
  await expect(tools.getByRole('button', { name: 'Filter', exact: true })).toBeVisible();
  await expect(nativeField(page.getByLabel('Owner', { exact: true }))).toHaveValue('any');
  await expect(page.locator('[data-thread-id]')).toHaveCount(boardThreads.length);
});

const template = { id: 'tpl-hours', project: 'fixture', name: 'Update opening hours', task: 'Update the opening hours.', agent: '', can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created };

test('a filter that hides a request needing you says so instead of All clear, and Show clears it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.route('**/ui/api/v1/templates**', (route) => route.fulfill({ json: { templates: [template] } }));
  await openBoard(page, boardThreads);
  const tools = page.locator('.page-head .page-actions');
  await tools.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByLabel('Search tickets').fill('Request review');
  await tools.getByRole('button', { name: /^Filter: / }).click();
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await expect(page.getByText('All clear')).toHaveCount(0);
  const note = page.locator('.hidden-needs-you');
  await expect(note).toContainText('1 needs you · hidden by filter');
  // With the question out of sight, the jump to it says, in words, that a request needs the person.
  const jump = tools.getByRole('button', { name: '1 ticket needs you', exact: true });
  await expect(jump).toBeVisible();
  await expect(jump).toHaveText('1 ticket needs you', { useInnerText: true });

  // No group heading stands alone: the fixed Done column keeps its zero count when empty.
  const lonely = await page.locator('main .page-content').evaluate((content) => {
    const shown = (el: Element) => { const box = el.getBoundingClientRect(); return box.width > 0 && box.height > 0; };
    return [...content.querySelectorAll('h2, summary')].filter(shown).filter((heading) => {
      const group = heading.closest('section, details')!;
      const count = Number(group.querySelector('.lane-count')?.textContent ?? 0);
      const body = [...group.querySelectorAll('*')].some((el) => shown(el) && !heading.contains(el) && !el.contains(heading));
      return !body && !count && !group.matches('.done-lane');
    }).map((heading) => heading.textContent);
  });
  expect(lonely).toEqual([]);
  await expect(page.locator('.request-templates-panel summary')).toContainText('1');
  await expect(page.locator('.done-lane .lane-count')).toHaveText('0');
  for (const name of ['Run failed', 'Stopped']) await expect(page.getByRole('region', { name, exact: true })).toHaveCount(0);

  await note.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(tools.getByRole('button', { name: 'Filter', exact: true })).toBeVisible();
  await expect(page.getByLabel('Search tickets')).toHaveValue('');
  await expect(note).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Needs you', exact: true }).locator('[data-thread-id="question"]')).toBeVisible();
});

test('on a phone with a filter on the jump stays on the scope row below the title, and the jump keeps its words in its name', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, boardThreads);
  const tools = page.locator('.page-head .page-actions');
  await tools.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByLabel('Search tickets').fill('Request review');
  const active = tools.getByRole('button', { name: '\u201cRequest review\u201d', exact: false });
  await expect(active).toHaveAccessibleName('Filter: \u201cRequest review\u201d');
  await expect(tools.getByRole('button', { name: 'Clear filters', exact: true })).toBeVisible();
  const jump = tools.getByRole('button', { name: '1 ticket needs you', exact: true });
  await expect(jump).toBeVisible();
  // Only the count shows on a phone; the words are clipped away but stay in the name.
  expect((await jump.locator('.jump-words').boundingBox())!.width).toBeLessThanOrEqual(1);
  const heading = (await page.locator('.page-head h1').boundingBox())!;
  const jumpBox = (await jump.boundingBox())!;
  expect(jumpBox.y).toBeGreaterThanOrEqual(heading.y + heading.height);
  expect(jumpBox.height).toBeGreaterThanOrEqual(44);
  const scope = (await tools.locator('.board-scope').boundingBox())!;
  expect(Math.abs(scope.y - jumpBox.y)).toBeLessThanOrEqual(1);
  expect((await page.locator('.page-head .board-tools').boundingBox())!.y).toBeGreaterThanOrEqual(heading.y + heading.height);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('on a phone the active filter names itself when the header has room, and shows only its icon when not', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, boardThreads.filter((row) => row.id !== 'question'));
  const tools = page.locator('.page-head .page-actions');
  await tools.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByLabel('Search tickets').fill('review');
  const active = tools.getByRole('button', { name: 'Filter: \u201creview\u201d', exact: true });
  await expect(active).toBeVisible();
  const label = active.locator('.filter-label');
  await expect(label).toHaveText('\u201creview\u201d');
  expect((await label.boundingBox())!.width).toBeGreaterThan(40);
  await page.setViewportSize({ width: 320, height: 844 });
  await expect.poll(async () => (await label.boundingBox())!.width).toBeLessThanOrEqual(1);
  await expect(active).toHaveAccessibleName('Filter: \u201creview\u201d');
  // With a filter on, the tools make one line under the title.
  const heading = (await page.locator('.page-head h1').boundingBox())!;
  const line = (await page.locator('.page-head .board-tools').boundingBox())!;
  expect(line.y).toBeGreaterThanOrEqual(heading.y + heading.height);
  expect(line.height).toBeLessThan(50);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});
