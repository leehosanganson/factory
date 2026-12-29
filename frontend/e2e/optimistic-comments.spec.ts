import { test, expect, type Page, type TestInfo } from './fixture.js';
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
  await page.evaluate(() => { document.documentElement.style.fontSize = '32px'; });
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
  await send(page, 'Private after removal');
  await expect(list).toContainText('Ticket unavailable');
  await page.route('**/threads/shop', route => route.fulfill({ status: 404, json: {} }));
  await page.reload();
  await expect(page.getByText('This ticket is not available.', { exact: true })).toBeVisible();
  await expect(page.getByText('Private after removal')).toHaveCount(0);
  await expect(page.locator('#thread-comment')).toHaveCount(0);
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
