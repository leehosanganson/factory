import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import type { TestInfo } from '@playwright/test';
import { expect, test, type Page } from './fixture.js';
import { shortReads } from './link-events.js';
import { LiveMock } from './live-mock.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { signIn, todoRow } from './tickets-mock.js';

// Every asset shows when it last changed. Tickets and schedules come from the real server with its own stream; notes and
// pictures from a mock, because this server has no Worker to read them.
const line = (page: Page) => page.locator('.updated-line:visible button');
const stamp = (page: Page) => page.locator('.updated-line:visible time').getAttribute('datetime');
const go = (page: Page, hash: string) => page.evaluate(to => { window.location.hash = to; }, hash);
const row = (page: Page, title: string) => page.locator('.every-row').filter({ has: page.locator('.every-link', { hasText: title }) });
const exactly = (page: Page, time: string) => page.evaluate(value => new Date(value).toLocaleString(), time);

async function call(page: Page, method: string, path: string, body?: object) {
  return page.evaluate(async ({ method, path, body }) => {
    const session = await (await fetch('/ui/session')).json() as { csrf: string; repositories: string[] };
    const revision = method === 'POST' ? '' : (await fetch('/ui/api/v1/' + path)).headers.get('ETag') ?? '';
    const answer = await fetch('/ui/api/v1/' + path, { method, body: body && JSON.stringify(path === 'threads' || path === 'schedules' ? { repository: session.repositories[0], ...body } : body),
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf, 'Idempotency-Key': crypto.randomUUID(), ...(revision && { 'If-Match': revision }) } });
    if (!answer.ok) throw new Error(`${path}: ${answer.status} ${await answer.text()}`);
    return (answer.status === 204 ? {} : await answer.json()) as { thread?: { id: string; updated_at: string }; schedule?: { id: string } };
  }, { method, path, body });
}

async function openAdmin(page: Page, info: TestInfo) {
  const { url, token } = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// expectExactTime reads the exact time with the pointer, the keyboard and a press.
async function expectExactTime(page: Page) {
  const exact = await exactly(page, (await stamp(page))!);
  await expect(line(page)).toHaveAccessibleDescription(exact);
  await line(page).focus();
  await page.keyboard.press('Shift');
  await line(page).press('Enter');
  await expect(line(page)).toContainText('Updated ' + exact);
  await line(page).press('Enter');
  await expect(line(page)).toContainText('Updated just now');
  await page.mouse.move(0, 0);
  await line(page).hover();
  await expect(line(page).locator('.icon-hint')).toHaveText(exact);
  await expect(line(page).locator('.icon-hint')).toBeVisible();
}

test.describe('with the live stream', () => {
  test.use({ liveBoard: true });

  test('a ticket says who changed it when, follows a change without a reload, and is not changed by reading', async ({ page }, info) => {
    await openAdmin(page, info);
    const title = `Hang the sign ${Date.now().toString(36)}`;
    const { id, updated_at: created } = (await call(page, 'POST', 'threads', { task: title, start: false })).thread!;
    await go(page, '#request/' + id);
    await expect(line(page)).toHaveText(/^Updated just now by you/);
    await expectExactTime(page);
    const first = (await stamp(page))!;
    expect(Date.parse(first) - Date.parse(created)).toBeLessThan(5000);
    await page.reload();
    await expect(line(page)).toBeVisible();
    expect(await stamp(page), 'opening it changes nothing').toBe(first);

    // The time is said once, under the title.
    await expect(page.getByText(/^Updated /)).toHaveCount(1);
    await call(page, 'POST', `threads/${id}/comments`, { body: 'On the left wall.', start: false });
    await expect.poll(() => stamp(page)).not.toBe(first);

    await go(page, '#everything');
    const time = row(page, title).locator('.every-time');
    await expect(time).toHaveText('now');
    await expect(time).toHaveAttribute('title', / by you$/);
    const before = await time.getAttribute('datetime');
    await call(page, 'PUT', `threads/${id}/priority`, { priority: 'high' });
    await expect.poll(() => time.getAttribute('datetime')).not.toBe(before);
    const after = await time.getAttribute('datetime');
    await call(page, 'PUT', `threads/${id}/priority`, { priority: 'high' });
    await page.reload();
    await expect(time).toHaveAttribute('datetime', after!);
    await call(page, 'POST', `threads/${id}/complete`);
  });

  test('a new ticket and a changed schedule reach open Assets', async ({ page }, info) => {
    await openAdmin(page, info);
    const run = Date.now().toString(36);
    const repository = await page.evaluate(async () => ((await (await fetch('/ui/session')).json()) as { repositories: string[] }).repositories[0]);
    const id = (await call(page, 'POST', 'schedules', { task: `Sweep the floor ${run}`, cron: '0 0 1 1 *' })).schedule!.id;
    try {
      await go(page, '#everything');
      const time = row(page, `Sweep the floor ${run}`).locator('.every-time');
      await expect(time).toHaveAttribute('title', / by you$/);
      const before = await time.getAttribute('datetime');
      await call(page, 'POST', 'threads', { task: `Hang the sign ${run}`, start: false });
      await expect(row(page, `Hang the sign ${run}`)).toBeVisible();
      await call(page, 'PATCH', 'schedules/' + id, { action: 'edit', task: `Mop the floor ${run}`, cron: '0 0 1 1 *', time_zone: 'UTC', repository });
      const mopped = row(page, `Mop the floor ${run}`).locator('.every-time');
      await expect(mopped).toBeVisible();
      expect(await mopped.getAttribute('datetime')).not.toBe(before);

      await go(page, '#operations/' + id);
      await expect(line(page)).toHaveText(/^Updated just now by you/);
      await expectExactTime(page);
      await expectNoHorizontalScroll(page);
    } finally {
      await call(page, 'DELETE', 'schedules/' + id);
    }
  });
});

// openShop signs in to one project with a note and a picture. state is what its Worker holds, and tell sends one event of
// the stream.
async function openShop(page: Page, info: TestInfo, picture = false) {
  const content = '# The plan\n\nBuy tiles.\n' + (picture ? '\n![Shop front](front.png)\n' : '');
  const changed = new Date(Date.now() - 3 * 60_000).toISOString();
  const state = {
    note: changed, picture: new Date(Date.now() - 2 * 3600_000).toISOString() as string | undefined, noHistory: false, lists: 0,
    version: { id: '1'.repeat(40), time: changed, who: 'Mira', makers: [{ name: 'Mira' }], description: 'Updated the plan' },
  };
  await page.addInitScript(() => {
    const Native = window.EventSource;
    class Stream extends EventTarget { close() {} readyState = 1; }
    window.EventSource = new Proxy(Native, {
      construct(target, [url]: [string]) {
        if (!url.endsWith('/threads/events')) return new target(url);
        return Object.assign(window, { stream: new Stream() }).stream;
      },
    });
  });
  const root = '/ui/api/v1/folder/notebooks';
  await page.route(`**${root}**`, route => {
    const path = new URL(route.request().url()).pathname.slice(root.length);
    const note = { file: 'plan.md', asset_id: 'A-7', title: 'The plan', type: 'note', hash: 'a'.repeat(64), size: 11, updated_at: state.note };
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'shop', title: 'Shop' }] } });
    if (path === '/shop/pages') {
      state.lists++;
      return route.fulfill({ json: { pages: [note], pictures: [{ file: 'front.png', size: 3, asset_id: 'A-8', updated_at: state.picture }], truncated: false, skipped: [] } });
    }
    if (path === '/shop/pages/plan.md') return route.fulfill({ json: { page: note, content } });
    if (path === '/shop/pictures/front.png') return route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="560" height="360"><rect width="560" height="360" fill="#dae4ed"/><path fill="#49617b" d="M100 90h360v220H100z"/><path fill="#f7eed6" d="M120 160h185v130H120zM325 160h115v150H325z"/><path fill="#ba5544" d="M100 70h360l20 70H80z"/></svg>' });
    if (path === '/shop/pages/plan.md/history' && !state.noHistory) return route.fulfill({ json: { versions: [state.version], truncated: false } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  // Keep both the member's own tickets and shared projects in the same shop as the notebook.
  await page.route(/\/v1\/threads\?limit=100/, route => {
    const shared = new URL(route.request().url()).searchParams.has('scope');
    const threads = shared ? [] : [todoRow('sign', 'Hang the shop sign', { project: 'shop' })];
    return route.fulfill({ json: { threads } });
  });
  const live = new LiveMock(content);
  await live.attach(page, 'shop', 'plan.md');
  await signIn(page, info);
  return { state, tell: (event: string, data = '{}') => page.evaluate(({ event, data }) => {
    (window as unknown as { stream: EventTarget }).stream.dispatchEvent(new MessageEvent(event, { data }));
  }, { event, data }) };
}

for (const [size, width, hasTouch] of [['a computer', 1440, false], ['a tablet', 820, true], ['a phone', 390, true]] as const) test.describe(`on ${size}`, () => {
  test.use({ viewport: { width, height: 900 }, hasTouch });

  test(`a note counts on, and shows a change by somebody else, on ${size}`, async ({ page }, info) => {
    await page.clock.install();
    const { state, tell } = await openShop(page, info);
    await go(page, '#notebook/shop/plan.md');
    await expect(line(page)).toHaveText(/^Updated 3 min ago by Mira/);
    const type = (await page.locator('.note-meta .page-type').boundingBox())!;
    const update = (await line(page).boundingBox())!;
    expect(Math.abs(type.y + type.height / 2 - update.y - update.height / 2)).toBeLessThan(3);
    if (hasTouch) expect(Math.min(type.width, type.height)).toBeGreaterThanOrEqual(44);
    expect((await line(page).locator('time').boundingBox())!.height).toBeLessThan(24);
    await page.clock.runFor(60_000);
    await expect(line(page)).toHaveText(/^Updated 4 min ago by Mira/);
    expect(await page.locator('.updated-line').evaluate(element => !!element.closest('[aria-live], [role=status], [role=alert]'))).toBe(false);
    expect((await new AxeBuilder({ page }).include('.updated-line').analyze()).violations).toEqual([]);
    if (hasTouch) {
      expect((await line(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
      await line(page).tap();
      await expect(line(page)).toContainText(await exactly(page, state.note));
      await line(page).tap();
    }
    await expectNoHorizontalScroll(page);

    // Leo saves. The old words stay until his version is read.
    state.note = await page.evaluate(() => new Date().toISOString());
    state.version = { ...state.version, id: '2'.repeat(40), time: state.note, who: 'Leo', makers: [{ name: 'Leo' }] };
    await tell('notes', '{"projects":["other"]}');
    await page.clock.runFor(3000);
    await expect(line(page)).toHaveText(/by Mira/);
    await tell('notes', '{"projects":["shop"]}');
    await page.clock.runFor(3000);
    await expect(line(page)).toHaveText(/^Updated just now by Leo/);
  });
});

test('Assets search forgets a project when access is withdrawn and asks again', async ({ page }, info) => {
  const { tell } = await openShop(page, info);
  let searches = 0;
  await page.route('**/folder/notebooks/search?*', route => {
    searches++;
    return route.fulfill({ json: { results: [{ notebook: 'shop', notebook_title: 'Shop', file: 'plan.md', title: 'The plan', snippet: 'Buy tiles.' }] } });
  });
  await go(page, '#everything?q=tiles');
  await expect(row(page, 'The plan')).toBeVisible();
  await page.getByRole('button', { name: 'Show cards' }).click();
  await expect(page.locator('.asset-sample')).toHaveText('Buy tiles.');
  const before = searches;
  await page.route('**/folder/notebooks/shop/pages', route => route.fulfill({ status: 404, json: { error: { code: 'not_found' } } }));
  await tell('notes', '{"projects":["shop"]}');
  await expect(page.getByText('The plan', { exact: true })).toHaveCount(0);
  await expect.poll(() => searches).toBeGreaterThan(before);
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible();
  await expect(page.locator('.asset-sample')).toHaveCount(0);
});

test('Assets search dates notes outside the first page of results', async ({ page }, info) => {
  const { state } = await openShop(page, info);
  await page.route('**/folder/notebooks/shop/pages', route => route.fulfill({ json: { pages: [], truncated: true } }));
  await page.route('**/folder/notebooks/search?*', route => route.fulfill({ json: { results: [
    { notebook: 'shop', file: 'plan.md', title: 'The plan', snippet: 'Buy tiles.', updated_at: state.note },
    { notebook: 'shop', file: 'old.md', title: 'Older Worker', snippet: 'Sell tiles.' },
  ] } }));
  await go(page, '#everything?q=tiles');
  await expect(row(page, 'The plan').locator('.every-time')).toHaveAttribute('datetime', state.note);
  await expect(row(page, 'Older Worker')).toBeVisible();
  await expect(row(page, 'Older Worker').locator('.every-time')).toHaveCount(0);
});

test('Assets reads only the project that changed, and keeps its rows meanwhile', async ({ page }, info) => {
  const { state, tell } = await openShop(page, info);
  await go(page, '#everything');
  const note = row(page, 'The plan').locator('.every-time');
  await expect(note).toHaveText('3m');
  await expect(row(page, 'front.png').locator('.every-time')).toHaveText('2h');
  const lists = state.lists;
  await tell('notes', '{"projects":["other"]}');
  await tell('notes', '{"projects":["shop"]}');
  await tell('notes', '{"projects":["shop"]}');
  state.note = state.picture = new Date().toISOString();
  await expect(note).toHaveText('now');
  await expect(row(page, 'front.png').locator('.every-time')).toHaveText('now');
  expect(state.lists).toBe(lists + 1);
  // A save between the initial read and the first connection has no replay.
  state.note = new Date(Date.now() - 6 * 60_000).toISOString();
  await tell('ready');
  await expect(note).toHaveText('6m');
  // A connection that came back may have missed something.
  await tell('ready');
  await expect.poll(() => state.lists).toBe(lists + 3);
});

for (const alone of [false, true]) test(`Assets race: late pages cannot undo an edit or restore a hidden ticket${alone ? ', also when it was the only one' : ''}`, async ({ page }, info) => {
  const { tell } = await openShop(page, info);
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  const threads = [todoRow('hidden', 'Hidden ticket'), ...(alone ? [] : [todoRow('edited', 'Old ticket')])];
  const title = 'New ticket ' + 'x'.repeat(80);
  await page.route('**/v1/threads/hidden', route => route.fulfill({ status: 404, json: {} }));
  await page.route('**/v1/threads/edited', route => route.fulfill({ json: { thread: todoRow('edited', title) } }));
  await page.route(/\/v1\/threads\?limit=100/, async route => {
    const cursor = Number(new URL(route.request().url()).searchParams.get('cursor'));
    if (cursor === 1) await wait;
    if (cursor === 2) return route.fulfill({ status: 500, json: {} });
    return route.fulfill({ json: { threads, has_more: true, next_cursor: String(cursor + 1) } });
  });
  await go(page, '#everything');
  await expect(row(page, 'Hidden ticket')).toBeVisible();
  await tell('threads', JSON.stringify({ ids: threads.map(({ id }) => id) }));
  await expect(row(page, 'Hidden ticket')).toHaveCount(0);
  await expect(row(page, 'New ticket')).toHaveCount(alone ? 0 : 1);
  release();
  await expect(page.locator('main').getByText(/ickets could not be loaded/)).toBeVisible();
  await expect(row(page, 'New ticket')).toHaveCount(alone ? 0 : 1);
  await expect(row(page, 'Hidden ticket')).toHaveCount(0);
});

test('Assets race: reconnect during a stalled ticket page keeps rows and resumes refresh', async ({ page }, info) => {
  await shortReads(page);
  await page.clock.install();
  const { tell } = await openShop(page, info);
  let listings = 0;
  let stalled = false;
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await page.route(/\/v1\/threads\?limit=100/, async route => {
    const params = new URL(route.request().url()).searchParams;
    if (params.has('scope')) return route.fulfill({ json: { threads: [] } });
    if (params.has('cursor')) { stalled = true; return; }
    const n = ++listings;
    if (n === 3) await wait;
    await route.fulfill({ json: { threads: [todoRow('one', 'Listing ' + n)], has_more: n === 2, next_cursor: 'next' } });
  });
  await go(page, '#everything');
  await expect(row(page, 'Listing 1')).toBeVisible();
  await tell('ready');
  await page.clock.fastForward(1100);
  await expect.poll(() => stalled).toBe(true);
  const resumed = page.waitForRequest(request => request.url().endsWith('/v1/threads?limit=100'));
  await tell('error');
  await tell('ready');
  await page.clock.fastForward(1100);
  await resumed;
  await expect(row(page, 'Listing 1')).toBeVisible();
  release();
  await expect(row(page, 'Listing 3')).toBeVisible();
});

test('Assets race: steady news lets a slow listing finish and queues one more', async ({ page }, info) => {
  const { tell } = await openShop(page, info);
  const news = () => tell('threads', JSON.stringify({ ids: Array.from({ length: 21 }, (_, i) => String(i)) }));
  const second = () => page.evaluate(() => new Promise(resolve => { setTimeout(resolve, 1200); }));
  const release: (() => void)[] = [];
  const waits = [0, 1].map(n => new Promise<void>(resolve => { release[n] = resolve; }));
  let listings = 0;
  await page.route(/\/v1\/threads\?limit=100/, async route => {
    if (route.request().url().includes('scope=project')) return route.fulfill({ json: { threads: [] } });
    const n = ++listings;
    await waits[n - 2];
    await route.fulfill({ json: { threads: [todoRow('one', `Listing ${n}`)] } });
  });
  await go(page, '#everything');
  await expect(row(page, 'Listing 1')).toBeVisible();
  await news();
  await expect.poll(() => listings).toBe(2);
  for (let i = 0; i < 3; i++) {
    await news();
    await second();
  }
  expect(listings, 'the slow listing goes on').toBe(2);
  release[0]();
  await expect(row(page, 'Listing 2')).toBeVisible();
  await expect.poll(() => listings).toBe(3);
  release[1]();
  await expect(row(page, 'Listing 3')).toBeVisible();
  await second();
  expect(listings, 'one more covers all the news').toBe(3);
});

test('Assets race: a failed live read before the first note arrives offers a retry', async ({ page }, info) => {
  const { tell } = await openShop(page, info);
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  let reads = 0;
  await page.route('**/shop/pages', async route => {
    if (++reads === 1) { await wait; return route.fallback(); }
    return route.fulfill({ status: 500, json: {} });
  }, { times: 2 });
  await go(page, '#everything');
  await expect.poll(() => reads).toBe(1);
  await tell('notes', '{"projects":["shop"]}');
  await expect.poll(() => reads).toBe(2);
  release();
  const failure = page.locator('[data-message="error"]').filter({ hasText: 'Pages of Shop could not be read.' });
  await expect(failure).toBeVisible();
  await failure.getByRole('button', { name: 'Try again' }).click();
  await expect(row(page, 'The plan')).toBeVisible();
});

test('a late first version cannot replace a live save', async ({ page }, info) => {
  const { state, tell } = await openShop(page, info);
  const first = state.version;
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  let started = false;
  await page.route('**/shop/pages/plan.md/history*', async route => {
    started = true;
    await wait;
    await route.fulfill({ json: { versions: [first], truncated: false } });
  }, { times: 1 });
  await go(page, '#notebook/shop/plan.md');
  await expect.poll(() => started).toBe(true);
  state.version = { ...first, time: new Date().toISOString(), makers: [{ name: 'Leo' }] };
  await tell('notes', '{"projects":["shop"]}');
  await expect(line(page)).toContainText('by Leo');
  const answered = page.waitForResponse(response => response.url().includes('/plan.md/history'));
  release();
  await (await answered).finished();
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  await expect(line(page)).toContainText('by Leo');
});

test('the same picture opens with its time from Assets, a note and a project', async ({ page }, info) => {
  for (const path of ['**/ui/login', '**/ui/session']) await page.route(path, async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: ['shop'], folder_projects: ['shop'] } });
  });
  const { state } = await openShop(page, info, true);
  for (const [address, link] of [
    ['#everything', row(page, 'front.png').locator('.every-link')],
    ['#notebook/shop/plan.md', page.getByRole('button', { name: 'Shop front' })],
    ['#project/folder/shop', page.locator('.project-pictures .page-picture')],
  ] as const) {
    await go(page, address);
    if (address === '#everything') await expect(row(page, 'Hang the shop sign')).toBeVisible();
    await link.click();
    const viewer = page.locator('.picture-view');
    await expect(viewer.locator('time')).toHaveAttribute('datetime', state.picture!);
    await viewer.getByRole('button', { name: 'Close' }).click();
    await expect(viewer).toHaveCount(0);
  }
});

test('a clock that is behind says now, and an unknown time or name shows nothing', async ({ page }, info) => {
  const { state, tell } = await openShop(page, info);
  state.note = new Date(Date.now() + 3 * 60_000).toISOString();
  state.version = { ...state.version, time: state.note, who: 'Someone', makers: [{ name: 'Someone' }] };
  state.picture = undefined;
  await go(page, '#everything');
  await expect(row(page, 'The plan').locator('.every-time')).toHaveText('now');
  await expect(row(page, 'front.png')).toBeVisible();
  await expect(row(page, 'front.png').locator('.every-time')).toHaveCount(0);
  await go(page, '#notebook/shop/plan.md');
  await expect(line(page).locator('time')).toHaveText('Updated just now');
  await expect(line(page)).not.toContainText(' by ');
  // Something outside Factory wrote the file later than its newest version.
  state.version = { ...state.version, time: new Date(Date.now() - 3600_000).toISOString(), who: 'Mira', makers: [{ name: 'Mira' }] };
  state.note = new Date(Date.now() - 5 * 60_000).toISOString();
  await page.reload();
  await expect(line(page).locator('time')).toHaveText('Updated 5 min ago');
  await expect(line(page)).not.toContainText(' by ');
  // An older Worker or a history that cannot be read leaves the time of the file.
  state.noHistory = true;
  await page.reload();
  await expect(line(page).locator('time')).toHaveText('Updated 5 min ago');
  await tell('notes', '{"projects":["shop"]}');
  await page.waitForTimeout(1500);
  await expect(line(page).locator('time')).toHaveText('Updated 5 min ago');
});
