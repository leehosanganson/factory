import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import type { TestInfo } from '@playwright/test';
import { expect, test, type Page } from './fixture.js';
import { LiveMock } from './live-mock.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { signIn } from './tickets-mock.js';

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
async function openShop(page: Page, info: TestInfo) {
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
    if (path === '/shop/pages/plan.md') return route.fulfill({ json: { page: note, content: '# The plan\n' } });
    if (path === '/shop/pages/plan.md/history' && !state.noHistory) return route.fulfill({ json: { versions: [state.version], truncated: false } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  const live = new LiveMock('# The plan\n\nBuy tiles.\n');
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
    // Nothing beside it makes it break into two lines.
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
  // The first connection says that the stream is ready, which nobody missed anything before.
  await tell('ready');
  await page.waitForTimeout(1500);
  expect(state.lists).toBe(lists + 1);
  // A connection that came back may have missed something.
  await tell('ready');
  await expect.poll(() => state.lists).toBe(lists + 2);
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
