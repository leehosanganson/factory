import { readFile } from 'node:fs/promises';
import type { Page, TestInfo } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { openAccount } from './controls.js';
import { expect, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { card, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

type Word = { client_id: string; state: 'open' | 'typing' | 'closed'; ticket: string };
const faces = (page: Page) => page.locator('.ticket-people');
const typing = (page: Page) => page.locator('.ticket-typing');
const field = (page: Page) => page.getByRole('textbox', { name: 'Add a comment' });

async function open(page: Page, info: TestInfo, size = { width: 1440, height: 900 }) {
  await page.setViewportSize(size);
  await mockTickets(page, [todoRow('a', 'Alpha'), todoRow('b', 'Bravo')]);
  // The server does not know these tickets. A failed read of the comments adds a line, which moves the middle of the window.
  await page.route('**/ui/api/v1/threads/*/entries?*', (route) => route.fulfill({ json: { entries: [], has_more: false } }));
  const words: Word[] = [];
  await page.route('**/ui/api/v1/threads/*/presence', (route) => {
    const ticket = new URL(route.request().url()).pathname.split('/')[5];
    words.push({ ...route.request().postDataJSON() as Omit<Word, 'ticket'>, ticket });
    return route.fulfill({ status: 204 });
  });
  const events = await mockEvents(page);
  await signIn(page, info);
  await card(page, 'a').locator('.ticket-open').click();
  await expect(page.getByRole('heading', { name: 'Alpha' })).toBeFocused();
  return { events, words };
}

test('faces show who else has the ticket open, until they leave', async ({ page }, info) => {
  const { events } = await open(page, info);
  await events.here('b', 'Zed');
  await events.here('a', 'Ben', 'Ana');
  await expect(faces(page)).toHaveAccessibleName('Also here: Ben, Ana');
  await expect(faces(page).locator('.ticket-face')).toHaveCount(2);
  await events.here('a', 'Ben', 'Ana', 'Cleo', 'Dan');
  await expect(faces(page).locator('.ticket-face')).toHaveText([/^B/, /^A/, '+2']);
  await events.here('a');
  await expect(faces(page)).toHaveCount(0);
  // The full page shows them too, and the other ticket shows only its own.
  await events.here('a', 'Ben');
  await page.getByRole('link', { name: 'Open full page' }).click();
  await events.here('a', 'Ben');
  await expect(faces(page)).toHaveAccessibleName('Also here: Ben');
  await page.evaluate(() => { window.location.hash = '#request/b'; });
  await expect(page.getByRole('heading', { name: 'Bravo' })).toBeVisible();
  await expect(faces(page)).toHaveCount(0);
});

test('the line above the field names who is typing, and moves nothing', async ({ page }, info) => {
  const { events } = await open(page, info);
  // The sheet may still slide in from the side, so only the height counts.
  const place = async () => { const { y, height } = (await field(page).boundingBox())!; return { y, height }; };
  const before = await place();
  await events.here('a', 'Ben…', 'Ana');
  await expect(typing(page)).toHaveText('Ben is typing');
  expect(await place()).toEqual(before);
  await events.here('a', 'Ben…', 'Ana…');
  await expect(typing(page)).toHaveText('Ben and Ana are typing');
  await events.here('a', 'Ben…', 'Ana…', 'Cleo…');
  await expect(typing(page)).toHaveText('3 people are typing');
  await events.here('a', 'Ben', 'Ana');
  await expect(typing(page)).toHaveCount(0);
  await expect(faces(page)).toBeVisible();
});

test('a tab says when it opens a ticket, types, stops, hides and leaves', async ({ page }, info) => {
  const { events, words } = await open(page, info);
  // It repeats itself, so only the changes count.
  const said = () => words.map((word) => word.state).filter((state, index, all) => state !== all[index - 1]);
  await expect.poll(said).toEqual(['open']);
  await field(page).pressSequentially('Hello');
  await expect.poll(said).toEqual(['open', 'typing']);
  // A pause ends it without another key.
  await expect.poll(said, { timeout: 5000 }).toEqual(['open', 'typing', 'open']);
  await field(page).pressSequentially('!');
  await field(page).fill('');
  await expect.poll(said).toEqual(['open', 'typing', 'open', 'typing', 'open']);
  const first = words[0].client_id;
  expect(words.every((word) => word.client_id === first && word.ticket === 'a')).toBe(true);

  const show = (state: string) => page.evaluate((value) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => value });
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);
  await show('hidden');
  await expect.poll(() => words.at(-1)).toEqual({ client_id: first, state: 'closed', ticket: 'a' });
  const hidden = words.length;
  await page.waitForTimeout(5500);
  expect(words).toHaveLength(hidden);
  await events.here('a', 'Ben');
  await expect(faces(page)).toBeVisible();
  await show('visible');
  await expect.poll(() => words.at(-1)?.state).toBe('open');
  // Whoever was there before may have left meanwhile.
  await expect(faces(page)).toHaveCount(0, { timeout: 1000 });
  const second = words.at(-1)!.client_id;
  expect(second).not.toBe(first);
  // It repeats itself while the ticket stays open.
  await expect.poll(() => words.filter((word) => word.client_id === second).length, { timeout: 7000 }).toBe(2);
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect.poll(() => words.at(-1)).toEqual({ client_id: second, state: 'closed', ticket: 'a' });
});

test('unexpected people in an event are left out', async ({ page }, info) => {
  const { events } = await open(page, info);
  await events.tell({ id: 'a', people: [null, 7, {}, { id: 'x', typing: true }, { id: 'ben', name: 'Ben', typing: true }] });
  await expect(faces(page)).toHaveAccessibleName('Also here: Ben');
  await expect(typing(page)).toHaveText('Ben is typing');
});

test('people on a ticket that is open in another tab are not kept', async ({ page }, info) => {
  const { events } = await open(page, info);
  await events.here('b', 'Zed');
  await events.here('a', 'Ben');
  await expect(faces(page)).toHaveAccessibleName('Also here: Ben');
  // This ticket never loads, so nothing asks for its people again.
  await page.route('**/ui/api/v1/threads/b', () => {});
  await page.evaluate(() => { window.location.hash = '#request/b'; });
  await expect(page.getByRole('heading', { name: 'Alpha' })).toHaveCount(0);
  await page.waitForTimeout(300);
  await expect(faces(page)).toHaveCount(0);
});

test('an answer to the agent has the typing line right above it, and moves nothing', async ({ page }, info) => {
  const { events } = await open(page, info);
  const job = { id: 'job-b', status: 'succeeded', created_at: '2026-12-19T09:00:00Z', updated_at: '2026-12-19T09:00:00Z', specification: { repository: 'fixture', task: 'Bravo' }, awaiting_answer: { question: 'Which colour?' } };
  await page.route('**/ui/api/v1/threads/b', (route) => route.fulfill({ json: { thread: todoRow('b', 'Bravo', { status: 'needs_answer', job_ids: ['job-b'] }), jobs: [job] } }));
  await page.evaluate(() => { window.location.hash = '#request/b'; });
  const answer = page.getByRole('textbox', { name: 'Your answer' });
  await expect(answer).toBeVisible();
  const places = () => page.locator('.comment-composer').evaluate((form) => [form.querySelector('textarea')!, form, form.closest('.answer-block')!.nextElementSibling!].map((part) => {
    const { top, height } = part.getBoundingClientRect();
    return { top, height };
  }));
  const before = await places();
  await events.here('b', 'Ben…');
  await expect(typing(page)).toHaveText('Ben is typing');
  expect(await places()).toEqual(before);
  const line = await page.locator('.comment-composer').evaluate((form) => {
    const [asked, words, box] = [form.previousElementSibling!, form.querySelector('.ticket-typing')!, form.querySelector('textarea')!].map((part) => part.getBoundingClientRect());
    return { under: words.top >= asked.bottom, above: words.bottom <= box.top };
  });
  expect(line).toEqual({ under: true, above: true });
});

for (const slow of [false, true]) {
  test(`signing out says that the person left first${slow ? ', and does not wait long for the answer' : ''}`, async ({ page }, info) => {
    const { words } = await open(page, info);
    await page.getByRole('link', { name: 'Open full page' }).click();
    await expect(page.getByRole('heading', { name: 'Alpha' })).toBeFocused();
    // The sheet that closed says so too. Only what the full page says counts from here.
    await expect.poll(() => words.map((word) => word.state)).toContain('closed');
    const said: string[] = [];
    await page.route('**/ui/api/v1/threads/a/presence', async (route) => {
      said.push(route.request().postDataJSON().state);
      if (!slow) await route.fulfill({ status: 204 });
    });
    await page.route('**/ui/logout', (route) => { said.push('signed out'); return route.fulfill({ status: 204 }); });
    await openAccount(page);
    await page.getByRole('button', { name: 'Sign out' }).click();
    // Factory waits one second for the answer.
    await expect(page.getByLabel('Access token')).toBeVisible({ timeout: 3000 });
    expect(said.filter((word) => word !== 'open')).toEqual(slow ? expect.arrayContaining(['signed out']) : ['closed', 'signed out']);
  });
}

test('leaving is said only after the word before it arrived', async ({ page }, info) => {
  await open(page, info);
  const said: string[] = [];
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads/a/presence', async (route) => {
    said.push(route.request().postDataJSON().state);
    if (said.at(-1) === 'typing') await held;
    await route.fulfill({ status: 204 });
  });
  await field(page).pressSequentially('H');
  await expect.poll(() => said.at(-1)).toBe('typing');
  await field(page).fill('');
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Alpha' })).toHaveCount(0);
  await page.waitForTimeout(500);
  expect(said.at(-1)).toBe('typing');
  release();
  await expect.poll(() => said.at(-1)).toBe('closed');
});

test('faces stay through a short break of the stream and go when it does not come back', async ({ page }, info) => {
  const { events } = await open(page, info);
  await events.here('a', 'Ben');
  await expect(faces(page)).toBeVisible();
  // The answer above ended the connection, and the next one is never ready.
  await page.waitForTimeout(3000);
  await expect(faces(page)).toBeVisible();
  await expect(faces(page)).toHaveCount(0, { timeout: 9000 });
});

for (const [name, size] of [['a computer', { width: 1280, height: 800 }], ['a phone', { width: 390, height: 844 }]] as const) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`faces and typing fit on ${name} in ${scheme}`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const { events } = await open(page, info, size);
      await events.here('a', 'Ben', 'Ana', 'Cleo', 'Maximiliana Wolfeschlegelsteinhausenbergerdorff the Third of Somewhere…');
      await expect(faces(page)).toBeInViewport({ ratio: 1 });
      await expect(typing(page)).toContainText('is typing');
      // One reading for all three, because the sheet may still be sliding in.
      const fits = await page.locator('.comment-composer').evaluate((composer) => {
        const [line, words, box] = [composer, composer.querySelector('.ticket-typing')!, composer.querySelector('textarea')!].map((part) => part.getBoundingClientRect());
        return { side: words.right <= line.right + 1, above: words.bottom <= box.top };
      });
      expect(fits).toEqual({ side: true, above: true });
      const result = await new AxeBuilder({ page }).include('.request-peek').withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(result.violations).toEqual([]);
    });
  }
}

// No route is replaced here: two people, two browsers and the real server.
test.describe('on the real server', () => {
  test.use({ liveBoard: true });
  test('two people see each other come, type and go', async ({ page, browser }, info) => {
    test.setTimeout(60_000);
    const name = `Together ${Date.now().toString(36)}`;
    await page.setViewportSize({ width: 1440, height: 900 });
    await signIn(page, info);
    await page.getByRole('button', { name: 'Add to Todo' }).click();
    await page.keyboard.type(name);
    await page.keyboard.press('Enter');
    await page.keyboard.press('Escape');
    const title = page.locator('.ticket-open', { hasText: name });
    await title.click();
    await expect(page.getByRole('heading', { name })).toBeVisible();
    const id = new URL(page.url()).hash.split('/')[1];

    const context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } });
    try {
      const other = await context.newPage();
      const fixture = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
      await other.goto(`${fixture.url}#request/${id}`);
      await other.getByLabel('Access token').fill(fixture.token);
      await other.getByRole('button', { name: 'Sign in' }).click();
      await expect(other.getByRole('heading', { name })).toBeVisible();
      await expect(faces(page).locator('.ticket-face')).toHaveCount(1);
      await expect(faces(other).locator('.ticket-face')).toHaveCount(1);
      await expect(typing(page)).toHaveCount(0);
      await field(other).pressSequentially('Hi');
      await expect(typing(page)).toContainText('is typing');
      await expect(typing(other)).toHaveCount(0);
      await expect(typing(page)).toHaveCount(0, { timeout: 8000 });
      await expect(faces(page)).toBeVisible();
      await other.evaluate(() => { window.location.hash = '#workbench'; });
      await expect(faces(page)).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
