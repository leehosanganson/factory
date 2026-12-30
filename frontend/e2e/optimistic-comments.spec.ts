import { test, expect, type Page, type TestInfo } from './fixture.js';
import { openAccount } from './controls.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';
import { openReview, requestID } from './review-mock.js';

const path = '**/threads/shop/comments';
const text = 'Agreed. Let us keep one line on every phone, and cut long names with three dots.';
const entry = (body: string, id: string, client_id?: string) => ({ body, id, client_id, kind: 'comment', author_kind: 'person', author: 'alice', author_name: 'Alice Ray', created_at: new Date().toISOString() });
const ticket = todoRow('shop', 'Show the price beside the name');
async function open(page: Page, info: TestInfo) {
  const entries = [{ ...entry('The shop page on the old phone is the worst one.', 'old'), author: 'bob', author_name: 'Bob Lee' }];
  await mockTickets(page, [ticket], 'alice');
  await page.route('**/threads/shop/entries?*', route => route.fulfill({ json: { entries, mention_choices: [{ kind: 'person', id: 'bob', name: 'Bob Lee' }] } }));
  await signIn(page, info);
  await page.locator('[data-thread-id="shop"]').click();
  await expect(page.getByText(entries[0].body)).toBeVisible();
  return entries;
}
async function send(page: Page, body: string) {
  const field = page.locator('#thread-comment');
  await field.fill(body);
  await field.press('Control+Enter');
  await expect(field).toHaveValue('');
}

for (const width of [390, 820, 1180, 1440]) test(`slow sends at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: width === 820 ? 1180 : 844 });
  await page.emulateMedia({ colorScheme: info.repeatEachIndex % 2 ? 'dark' : 'light' });
  await open(page, info);
  const keys: string[] = [];
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route(path, async route => {
    keys.push(route.request().headers()['idempotency-key']);
    await held;
    await route.abort();
  });
  await send(page, text);
  const list = page.getByRole('list', { name: 'Discussion' });
  await expect(list.getByText(text)).toBeVisible();
  await expect(list).not.toContainText('Sending…');
  await expect(list).toContainText('Sending…');
  await send(page, 'Second.');
  await expect(list.locator('.discussion-text')).toContainText(['Second.', text]);
  await page.getByRole('button', { name: /Newest first/ }).click();
  await expect(list.locator('.discussion-text')).toContainText([text, 'Second.']);
  expect(keys).toHaveLength(1);
  release();
  await expect(list.getByText('Not sent', { exact: true })).toHaveCount(2);
  expect(new Set(keys).size).toBe(2);
  await expect(list).toContainText('No connection');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  await list.getByRole('button', { name: 'Discard' }).first().click();
  await expect(page.locator('#thread-comment')).toBeFocused();
  await expect(list.getByText(text)).toHaveCount(0);
  await expect(list.getByText('Second.')).toBeVisible();
});

test('live first: identical words have separate identities and the same DOM row survives', async ({ page }, info) => {
  const entries = await open(page, info);
  entries.push(entry(text, 'other'));
  const spoken: string[] = [];
  await page.exposeFunction('recordSpeech', (words: string) => spoken.push(words));
  await page.locator('[data-announcer="polite"]').evaluate(el => {
    new MutationObserver(() => {
      const words = el.textContent;
      if (words?.includes('Comment added.')) (window as Window & { recordSpeech?: (words: string) => void }).recordSpeech?.(words);
    }).observe(el, { childList: true });
  });
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route(path, async route => {
    const saved = entry(text, 'saved', route.request().headers()['idempotency-key'].replace('comment:', ''));
    entries.push(saved);
    await held;
    await route.fulfill({ json: { entry: saved } });
  });
  await send(page, text);
  const row = page.locator('.ticket-discussion li').first();
  await row.evaluate(el => el.setAttribute('data-original', 'yes'));
  await expect(page.getByText(text, { exact: true })).toHaveCount(2, { timeout: 10000 });
  await expect(row.locator('time')).toBeVisible();
  await expect.poll(() => spoken).toHaveLength(1);
  const replied = page.waitForResponse(path);
  release();
  await replied;
  await page.clock.install();
  await page.clock.runFor(600);
  expect(spoken).toHaveLength(1);
  await expect(row).toHaveAttribute('data-original', 'yes');
  await expect(page.getByText(text, { exact: true })).toHaveCount(2);
});

test('return in a full page, retry once with the same key, answer before timeline', async ({ page }, info) => {
  const entries = await open(page, info);
  const keys: string[] = [];
  await page.route(path, route => {
    keys.push(route.request().headers()['idempotency-key']);
    return keys.length === 1 ? route.fulfill({ status: 409, json: {} }) : route.fulfill({ json: { entry: entry(text, 'saved') } });
  });
  await send(page, text);
  const list = page.locator('.ticket-discussion');
  await expect(list).toContainText('Ticket changed');
  await page.getByRole('link', { name: 'Open full page' }).click();
  await page.reload();
  await expect(list).toContainText(text);
  await list.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('#thread-comment')).toBeFocused();
  await expect(list.locator('li').first().locator('time')).toBeVisible();
  expect(keys).toEqual([keys[0], keys[0]]);
  await expect(list.getByText(text)).toHaveCount(1);
  entries.push(entry(text, 'saved'));
  await page.reload();
  await expect(list.getByText(text)).toHaveCount(1);
  await expect(list).not.toContainText('Not sent');
});

test('lost answer: timeout, reload under another account, then original author sees the saved copy once', async ({ page }, info) => {
  const entries = await open(page, info);
  await page.clock.install();
  let saved = entry(text, 'saved');
  await page.route(path, route => { saved = entry(text, 'saved', route.request().headers()['idempotency-key'].replace('comment:', '')); });
  await send(page, text);
  await expect.poll(() => !!saved.client_id).toBe(true);
  await page.clock.fastForward(16000);
  await expect(page.locator('.ticket-discussion')).toContainText('No answer');
  await mockTickets(page, [ticket], 'bob');
  await page.reload();
  await expect(page.locator('#thread-comment')).toBeVisible();
  await expect(page.getByText(text)).toHaveCount(0);
  expect(await stored(page)).toHaveLength(0);
  entries.push(saved);
  await mockTickets(page, [ticket], 'alice');
  await page.reload();
  await expect(page.getByText(text)).toHaveCount(1);
  await expect(page.locator('.ticket-discussion')).not.toContainText('Not sent');
});

test('long text, links, reduced motion, refusals and lost access', async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' });
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, info);
  const animations: string[] = [];
  await page.exposeFunction('rowAnimated', (name: string) => animations.push(name));
  await page.evaluate(() => {
    document.documentElement.style.fontSize = '32px';
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (...args) {
      if (this.closest('.ticket-discussion li')) (window as Window & { rowAnimated?: (name: string) => void }).rowAnimated?.(this.tagName);
      return animate.apply(this, args);
    };
  });
  const list = page.locator('.ticket-discussion');
  for (const [status, reason] of [[413, 'Too long'], [500, 'Server error'], [403, 'Not allowed'], [404, 'Ticket unavailable']] as const) {
    await page.route(path, route => route.fulfill({ status, json: {} }));
    await send(page, '@Bob Lee [Shop](#asset/A-142) ' + 'w'.repeat(3900));
    await expect(list).toContainText(reason);
    await expect(list.locator('a.mention')).toContainText('Bob Lee');
    await expect(list).toContainText('Shop');
    expect(await list.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await list.getByRole('button', { name: 'Discard' }).click();
  }
  expect(animations).toEqual([]);
  await send(page, 'Private after removal');
  await expect(list).toContainText('Ticket unavailable');
  await page.route('**/threads/shop', route => route.fulfill({ status: 404, json: {} }));
  await page.reload();
  await expect(page.getByText('This ticket is not available.', { exact: true })).toBeVisible();
  await expect(page.getByText('Private after removal')).toHaveCount(0);
  await expect(page.locator('#thread-comment')).toHaveCount(0);
});

const stored = (page: Page) => page.evaluate(() => Object.keys(sessionStorage).filter(key => key.startsWith('factory.comment.v1:')));

test('another tab sees only saved comments; a duplicate retries with the same key', async ({ page }, info) => {
  const entries = await open(page, info);
  const keys: string[] = [];
  await page.route(path, route => { keys.push(route.request().headers()['idempotency-key']); return route.abort(); });
  await send(page, text);
  await expect(page.getByText('No connection')).toBeVisible();
  const other = await page.context().newPage();
  await mockTickets(other, [ticket], 'alice');
  await other.route('**/threads/shop/entries?*', route => route.fulfill({ json: { entries } }));
  await other.goto(page.url());
  await expect(other.getByText(entries[0].body)).toBeVisible();
  await expect(other.getByText(text)).toHaveCount(0);
  const popup = page.waitForEvent('popup');
  await page.evaluate(() => { window.open('about:blank'); });
  const copy = await popup;
  await mockTickets(copy, [ticket], 'alice');
  await copy.route('**/threads/shop/entries?*', route => route.fulfill({ json: { entries } }));
  await copy.route(path, route => {
    keys.push(route.request().headers()['idempotency-key']);
    const saved = entry(text, 'saved', keys[1].slice(8));
    entries.push(saved);
    return route.fulfill({ json: { entry: saved } });
  });
  await copy.goto(page.url());
  await copy.getByRole('button', { name: 'Try again' }).click();
  await expect(other.getByText(text)).toHaveCount(1, { timeout: 12000 });
  await expect(page.getByRole('button', { name: 'Try again' })).toHaveCount(0, { timeout: 12000 });
  await expect(page.getByText(text)).toHaveCount(1);
  expect(keys).toEqual([keys[0], keys[0]]);
});

test('sign out clears the stored text', async ({ page }, info) => {
  await open(page, info);
  await page.route(path, route => route.abort());
  await send(page, text);
  expect(await stored(page)).toHaveLength(1);
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  expect(await stored(page)).toHaveLength(0);
});

for (const authenticated of [true, false]) test('failed startup keeps a refusal until confirmed session without a principal: ' + authenticated, async ({ page }, info) => {
  await open(page, info);
  await page.route(path, route => route.abort());
  await send(page, text);
  await expect(page.getByText('No connection')).toBeVisible();
  await page.route('**/ui/session', route => route.abort());
  await page.reload();
  await expect(page.getByLabel('Access token')).toBeVisible();
  expect(await stored(page)).toHaveLength(1);
  await page.route('**/ui/session', route => route.fulfill({ json: { authenticated } }));
  await page.reload();
  await expect.poll(() => stored(page)).toHaveLength(0);
});

test('reload never resends interrupted comments without Try again', async ({ page }, info) => {
  await open(page, info);
  const keys: string[] = [];
  await page.route(path, route => {
    keys.push(route.request().headers()['idempotency-key']);
    if (keys.length === 1) return route.abort();
  });
  await send(page, text);
  await expect(page.getByText('No connection')).toBeVisible();
  await send(page, 'Still here');
  await expect.poll(() => keys.length).toBe(2);
  await page.reload();
  await expect(page.getByText('Not sent', { exact: true })).toHaveCount(2);
  await expect(page.locator('.discussion-text')).toContainText(['Still here', text]);
  expect(await stored(page)).toHaveLength(2);
  expect(keys).toHaveLength(2);
  await page.locator('.ticket-discussion li').filter({ hasText: 'Still here' }).getByRole('button', { name: 'Try again' }).click();
  await expect.poll(() => keys).toEqual([keys[0], keys[1], keys[1]]);
});

for (const storage of ['full', 'blocked']) test('retry in memory with storage ' + storage, async ({ page }, info) => {
  await open(page, info);
  await page.evaluate(mode => {
    Storage.prototype.setItem = () => { throw new DOMException('Full', 'QuotaExceededError'); };
    if (mode === 'blocked') Object.defineProperty(window, 'sessionStorage', { get() { throw new DOMException('Blocked', 'SecurityError'); } });
  }, storage);
  const keys: string[] = [];
  await page.route(path, route => {
    keys.push(route.request().headers()['idempotency-key']);
    return keys.length === 1 ? route.abort() : route.fulfill({ json: { entry: entry(text, 'saved') } });
  });
  await send(page, text);
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.ticket-discussion li').filter({ hasText: text }).locator('time')).toBeVisible();
  expect(keys).toEqual([keys[0], keys[0]]);
});

test('plain HTTP without randomUUID sends a version 4 key', async ({ page }, info) => {
  await page.addInitScript(() => Object.defineProperty(crypto, 'randomUUID', { value: undefined }));
  await open(page, info);
  let key = '';
  await page.route(path, route => { key = route.request().headers()['idempotency-key']; return route.abort(); });
  await send(page, text);
  await expect.poll(() => key).toMatch(/^comment:[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/);
});

test('confirming the first comment leaves the second newest while waiting, refused and reloaded', async ({ page }, info) => {
  const entries = await open(page, info);
  let confirm!: () => void, refuse!: () => void;
  const first = new Promise<void>(resolve => { confirm = resolve; });
  const second = new Promise<void>(resolve => { refuse = resolve; });
  await page.route(path, async route => {
    if (route.request().postDataJSON().body === 'First') {
      await first;
      const saved = entry('First', 'first', route.request().headers()['idempotency-key'].slice(8));
      entries.push(saved);
      return route.fulfill({ json: { entry: saved } });
    }
    await second;
    return route.fulfill({ status: 409, json: {} });
  });
  const rows = page.locator('.ticket-discussion .discussion-text');
  async function bothOrders() {
    await expect(rows).toHaveText(['Second', 'First', entries[0].body]);
    await page.getByRole('button', { name: /Newest first/ }).click();
    await expect(rows).toHaveText([entries[0].body, 'First', 'Second']);
    await page.getByRole('button', { name: /Oldest first/ }).click();
  }
  await send(page, 'First');
  await send(page, 'Second');
  await expect(rows).toHaveText(['Second', 'First', entries[0].body]);
  confirm();
  await expect(page.locator('.ticket-discussion li').filter({ hasText: 'First' }).locator('time')).toBeVisible();
  await bothOrders();
  refuse();
  await expect(page.getByText('Ticket changed')).toBeVisible();
  await bothOrders();
  await page.reload();
  await expect(page.getByText('Ticket changed')).toBeVisible();
  await bothOrders();
});

for (const failed of [false, true]) test('sending before history arrives keeps retry visible after a ' + (failed ? 'failed read' : 'slow read'), async ({ page }, info) => {
  await mockTickets(page, [ticket], 'alice');
  const entries = Array.from({ length: 10 }, (_, i) => entry('Earlier ' + i, String(i)));
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/threads/shop/entries?*', async route => {
    await held;
    await route.fulfill({ json: { entries } });
  });
  if (failed) await page.route('**/threads/shop/entries?*', route => route.abort(), { times: 1 });
  await page.route(path, route => route.fulfill({ status: 409, json: {} }));
  await signIn(page, info);
  await page.locator('[data-thread-id="shop"]').click();
  if (failed) await expect(page.getByText('Could not refresh comments.')).toBeVisible();
  await send(page, 'Still here');
  await expect(page.getByText('Ticket changed')).toBeVisible();
  if (failed) await page.getByRole('button', { name: 'Retry', exact: true }).click();
  release();
  await expect(page.getByText('Earlier 9')).toBeVisible();
  await expect(page.locator('.ticket-discussion li').first()).toContainText('Still here');
  await expect(page.getByRole('button', { name: /Try again/ })).toBeVisible();
});

test('all refused comments keep individually named controls outside history', async ({ page }, info) => {
  await open(page, info);
  await page.route(path, route => route.abort());
  for (let i = 1; i <= 7; i++) await send(page, 'Plan ' + i);
  const list = page.locator('.ticket-discussion');
  await expect(list.getByText('Not sent', { exact: true })).toHaveCount(7);
  await expect(list.getByRole('button', { name: /Try again.*Plan 1/ })).toBeVisible();
  await list.getByRole('button', { name: /Discard.*Plan 2/ }).click();
  await expect(list.getByText('Plan 2')).toHaveCount(0);
});

for (const minutes of [-10, 10]) test('refusal stays newest with clock offset ' + minutes, async ({ page }, info) => {
  await page.clock.setFixedTime(Date.now() + minutes * 60000);
  const entries = await open(page, info);
  await page.route(path, route => route.abort(), { times: 1 });
  await send(page, text);
  await expect(page.getByText('No connection')).toBeVisible();
  await page.route(path, route => {
    const saved = entry('Next', 'next', route.request().headers()['idempotency-key'].slice(8));
    entries.push(saved);
    return route.fulfill({ json: { entry: saved } });
  });
  await send(page, 'Next');
  await expect(page.locator('.ticket-discussion li').filter({ hasText: 'Next' }).locator('time')).toBeVisible();
  const rows = page.locator('.ticket-discussion .discussion-text');
  await expect(rows).toContainText([text, 'Next', entries[0].body]);
  await page.getByRole('button', { name: /Newest first/ }).click();
  await expect(rows).toContainText([entries[0].body, 'Next', text]);
  entries.push({ ...entry('Last', 'last'), author: 'bob', author_name: 'Bob Lee' });
  await page.reload();
  await expect(rows).toContainText([entries[0].body, 'Next', 'Last', text]);
  await page.getByRole('button', { name: /Oldest first/ }).click();
  await expect(rows).toContainText([text, 'Last', 'Next', entries[0].body]);
});

test('older server: retry reconciles a lost answer without a client ID', async ({ page }, info) => {
  const entries = await open(page, info);
  const saved = entry(text, 'saved');
  const keys: string[] = [];
  await page.route(path, route => {
    keys.push(route.request().headers()['idempotency-key']);
    if (keys.length === 1) { entries.push(saved); return route.abort(); }
    return route.fulfill({ json: { entry: saved } });
  });
  await send(page, text);
  await expect(page.getByText('No connection')).toBeVisible();
  await page.reload();
  await expect(page.getByText(text)).toHaveCount(2);
  await page.route('**/threads/shop/entries?*', route => route.abort());
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText(text)).toHaveCount(1);
  expect(keys).toEqual([keys[0], keys[0]]);
});

test('Results yields to a new follow-up without claiming the agent is working', async ({ page }) => {
  await openReview(page, { entries: [entry('Earlier', 'old')] });
  await page.route(`**/threads/${requestID}/comments`, () => {});
  await page.getByRole('button', { name: 'Results', exact: true }).click();
  await send(page, 'Make it shorter');
  await expect(page.locator('.ticket-discussion')).toContainText('Make it shorter');
  await expect(page.locator('.ticket-discussion')).toContainText('Starting…');
  await expect(page.locator('.ticket-discussion')).not.toContainText('Working');
});
