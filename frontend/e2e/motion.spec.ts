import type { Locator, Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { event, mockCalendar } from './calendar-mock.js';
import { openEditor } from './editor-page.js';
import { openReview } from './review-mock.js';
import { card, lane, mockEvents, mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';

test.use({ contextOptions: { reducedMotion: 'no-preference' } });

// How things move: every test slows or holds the browser's animation clock, so it reads a place in the middle of a
// movement without racing it.
const rows = (count = 0): Row[] => [
  todoRow('a', 'Alpha', { position: 900 }), todoRow('b', 'Bravo', { position: 800 }), todoRow('c', 'Charlie', { position: 700 }),
  todoRow('w', 'Whiskey', { position: 600, status: 'in_progress', assigned_agent: 'codex', agent: 'Codex' }),
  todoRow('r', 'Romeo', { position: 500, status: 'done' }),
  ...Array.from({ length: count }, (_, i) => todoRow('more' + i, 'Extra ' + i, { position: 400 - i })),
];
async function open(page: Page, info: TestInfo, list = rows(), size = { width: 1440, height: 900 }) {
  await page.setViewportSize(size);
  const state = await mockTickets(page, list);
  await signIn(page, info);
  await expect(card(page, list[0].id)).toBeVisible();
  await still(page);
  return state;
}
const still = (page: Page) => page.waitForFunction(() => !document.getAnimations().some((one) => one.playState === 'running' && one.effect?.getComputedTiming().iterations !== Infinity));
async function clock(page: Page) {
  const client = await page.context().newCDPSession(page);
  await client.send('Animation.enable');
  return (rate: number) => client.send('Animation.setPlaybackRate', { playbackRate: rate });
}
const frames = (page: Page, count = 3) => page.evaluate((left) => new Promise<void>((done) => requestAnimationFrame(function next() { if (--left) requestAnimationFrame(next); else done(); })), count);
const box = (target: Locator) => target.evaluate((one) => { const { x, y, width, height } = one.getBoundingClientRect(); return { x, y, width, height }; });
const middle = async (target: Locator) => { const { x, y, width, height } = await box(target); return { x: x + width / 2, y: y + height / 2 }; };
const peek = (page: Page) => page.locator('.request-peek:not([inert] *)');
const leaving = (page: Page) => page.locator('.is-leaving');
const title = (page: Page, id: string) => card(page, id).locator('.ticket-open');
const order = (page: Page) => lane(page, 'todo').locator('.request-card:not(.card-ghost) .ticket-open').allTextContents();
async function lift(page: Page, id: string) {
  const place = await box(card(page, id));
  const from = { x: place.x + place.width / 2, y: place.y + place.height / 2, place };
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  await page.mouse.move(from.x + 4, from.y + 12, { steps: 2 });
  return from;
}
// inHand checks that the card itself is in the hand: its own size, held at the point where it was taken.
const inHand = async (page: Page, from: { x: number; y: number; place: { x: number; y: number; width: number; height: number } }, point: { x: number; y: number }) => {
  const at = await box(page.locator('.card-ghost'));
  const wanted = { x: from.place.x + point.x - from.x, y: from.place.y + point.y - from.y, width: from.place.width, height: from.place.height };
  for (const side of ['x', 'y', 'width', 'height'] as const) expect(Math.abs(at[side] - wanted[side]), side).toBeLessThan(1);
};
// watchTitles counts in every frame how often a title can be read on the Board, and whether the list of people opened
// while the card was still in the air.
const watchTitles = (page: Page, words: string) => page.evaluate((words) => {
  const seen = { counts: [] as number[], listInAir: false, wide: 0 };
  Object.assign(window, { seen });
  (function look() {
    const cards = [...document.querySelectorAll<HTMLElement>('.request-card')].filter((one) => one.querySelector('.ticket-open')?.textContent === words);
    seen.counts.push(cards.filter((one) => one.querySelector('.ticket-open')!.checkVisibility({ opacityProperty: true, visibilityProperty: true })).length);
    if (document.querySelector('.card-ghost') && document.querySelector('.assignee-menu')?.checkVisibility()) seen.listInAir = true;
    seen.wide = Math.max(seen.wide, document.documentElement.scrollWidth - innerWidth);
    requestAnimationFrame(look);
  })();
}, words);
const watched = (page: Page) => page.evaluate(() => { const { counts, ...rest } = (window as unknown as { seen: { counts: number[]; listInAir: boolean; wide: number } }).seen; return { ...rest, most: Math.max(...counts), least: Math.min(...counts), frames: counts.length }; });

test('a press shows before anything else happens', async ({ page }, info) => {
  await open(page, info);
  for (const target of [card(page, 'a'), page.getByRole('link', { name: 'Assets', exact: true }).locator('visible=true').first(), page.locator('.filter-button'), page.getByRole('button', { name: 'Everyone' })]) {
    const at = await middle(target);
    const look = () => target.evaluate((one) => { const link = one.querySelector('.ticket-open'); return getComputedStyle(one).backgroundColor + (link ? getComputedStyle(link, '::after').backgroundColor : ''); });
    await page.mouse.move(at.x, at.y);
    await still(page);
    const before = await look();
    await page.mouse.down();
    await frames(page, 6);
    expect(await look()).not.toBe(before);
    await page.mouse.move(4, 4);
    await page.mouse.up();
  }
});

for (const views of [true, false]) test(`a ticket opened and closed five times fast ends as asked, view transitions: ${views}`, async ({ page }, info) => {
  if (!views) await page.addInitScript(() => { delete (Document.prototype as { startViewTransition?: unknown }).startViewTransition; });
  await open(page, info);
  for (let i = 0; i < 5; i++) {
    await title(page, 'a').click();
    await expect(peek(page)).toHaveCount(1);
    await page.keyboard.press('Escape');
    await expect(peek(page)).toHaveCount(0);
  }
  await expect(leaving(page)).toHaveCount(0);
  await expect(title(page, 'a')).toBeFocused();
  await title(page, 'a').click();
  await still(page);
  await expect(peek(page)).toHaveCSS('opacity', '1');
  expect(await peek(page).evaluate((one) => getComputedStyle(one).transform)).toBe('none');
});

test('a closing ticket is only a picture, and opening again turns it round from where it is', async ({ page }, info) => {
  await open(page, info);
  const rate = await clock(page);
  await title(page, 'a').click();
  await still(page);
  await rate(.05);
  await page.keyboard.press('Escape');
  // The page is usable at once: the copy is out of reach and holds no ID, name or focus.
  await expect(title(page, 'a')).toBeFocused();
  await expect(leaving(page)).toHaveCount(1);
  await expect(leaving(page)).toHaveAttribute('aria-hidden', 'true');
  expect(await leaving(page).evaluate((one: HTMLElement) => [one.inert, one.querySelectorAll('[id], [name], [autofocus]').length, getComputedStyle(one).pointerEvents])).toEqual([true, 0, 'none']);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.waitForFunction(() => Number(getComputedStyle(document.querySelector('.is-leaving .request-peek')!).opacity) < .8);
  const seen = await leaving(page).locator('.request-peek').evaluate((one) => Number(getComputedStyle(one).opacity));
  await page.evaluate(() => document.querySelector<HTMLElement>('[data-thread-id="a"]')!.click());
  await expect(leaving(page)).toHaveCount(0);
  const again = await peek(page).evaluate((one) => Number(getComputedStyle(one).opacity));
  expect(again).toBeGreaterThan(seen - .35);
  expect(again).toBeLessThan(1);
  await rate(1);
  await still(page);
  await expect(peek(page)).toHaveCSS('opacity', '1');
});

test('reduced motion travels nowhere, also when it is switched on while a ticket is open', async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await open(page, info);
  await title(page, 'a').click();
  await expect(peek(page)).toHaveCSS('opacity', '1');
  await page.keyboard.press('Escape');
  await expect(leaving(page)).toHaveCount(0);
  await expect(title(page, 'a')).toBeFocused();
  // A drag still follows the pointer, and nothing flies back.
  const from = await lift(page, 'a');
  await page.mouse.move(from.x + 30, from.y + 140);
  await inHand(page, from, { x: from.x + 30, y: from.y + 140 });
  await page.keyboard.press('Escape');
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  expect(await page.evaluate(() => document.getAnimations().filter((one) => one.playState === 'running').length)).toBe(0);
  await page.mouse.up();
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await title(page, 'a').click();
  await still(page);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.keyboard.press('Escape');
  await expect(peek(page)).toHaveCount(0);
  expect(await leaving(page).count()).toBe(0);
});

test('a hidden tab keeps no copy waiting for a movement that is not shown', async ({ page }, info) => {
  await open(page, info);
  const rate = await clock(page);
  await title(page, 'a').click();
  await still(page);
  await rate(.01);
  await page.keyboard.press('Escape');
  await expect(leaving(page)).toHaveCount(1);
  const hide = () => page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, value: true }); document.dispatchEvent(new Event('visibilitychange')); });
  await hide();
  await expect(leaving(page)).toHaveCount(0);
  await title(page, 'b').click();
  await page.keyboard.press('Escape');
  await expect(peek(page)).toHaveCount(0);
  expect(await leaving(page).count()).toBe(0);
});

test('the copy of a held card stays at the pointer while the lanes scroll sideways', async ({ page }, info) => {
  await open(page, info, rows(), { width: 1000, height: 800 });
  const lanes = page.locator('.ticket-lanes');
  const edge = await lanes.evaluate((one) => one.getBoundingClientRect().right);
  const alpha = await lift(page, 'a');
  const point = { x: edge - 20, y: 300 };
  await page.mouse.move(point.x, point.y, { steps: 6 });
  await expect.poll(() => lanes.evaluate((one) => one.scrollLeft)).toBeGreaterThan(60);
  await inHand(page, alpha, point);
  await expect.poll(() => lanes.evaluate((one) => one.scrollWidth - one.clientWidth - one.scrollLeft)).toBeLessThan(2);
  await inHand(page, alpha, point);
  await page.keyboard.press('Escape');
  await page.mouse.up();
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  // Romeo is in Ready to review, the fourth lane. Start just before the end, so the card can be taken and the lanes still have room to move.
  await lanes.evaluate((one) => { one.scrollLeft = one.scrollWidth - one.clientWidth - 40; });
  const romeo = await lift(page, 'r');
  await page.mouse.move(edge - 20, 300, { steps: 4 });
  await expect.poll(() => lanes.evaluate((one) => one.scrollWidth - one.clientWidth - one.scrollLeft)).toBeLessThan(2);
  const own = await box(lane(page, 'finished'));
  const over = { x: own.x + 90, y: 200 };
  await page.mouse.move(over.x, over.y, { steps: 3 });
  await inHand(page, romeo, over);
  await page.keyboard.press('Escape');
  await page.mouse.up();
});

for (const how of ['Escape', 'refused lane', 'lost pointer'] as const) test(`a held card glides back: ${how}`, async ({ page }, info) => {
  await open(page, info);
  const rate = await clock(page);
  await lift(page, 'a');
  const to = await middle(lane(page, 'finished'));
  await page.mouse.move(to.x, to.y, { steps: 4 });
  await rate(.05);
  if (how === 'Escape') await page.keyboard.press('Escape');
  else if (how === 'lost pointer') await page.evaluate(() => window.dispatchEvent(new PointerEvent('pointercancel', { pointerId: 1 })));
  else await page.mouse.up();
  const ghost = page.locator('.card-ghost');
  await expect(ghost).toHaveCount(1);
  // It starts where it was let go, not at its end.
  const away = await box(ghost);
  expect(Math.abs(away.x + away.width / 2 - to.x)).toBeLessThan(120);
  await expect(title(page, 'a')).toBeFocused();
  expect(await card(page, 'a').evaluate(one => [getComputedStyle(one).opacity, getComputedStyle(one).outlineStyle])).toEqual(['1', 'solid']);
  if (how === 'refused lane') await expect(page.locator('.action-toast')).toContainText('A card moves to Ready to review');
  await rate(1);
  await expect(ghost).toHaveCount(0);
  await page.mouse.up();
  expect(await order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
});

for (const end of ['settles', 'refused lane', 'server refuses', 'Escape', 'list opens', 'reduced motion'] as const) test(`one title in every frame: ${end}`, async ({ page }, info) => {
  if (end === 'reduced motion') await page.emulateMedia({ reducedMotion: 'reduce' });
  const state = await open(page, info);
  if (end === 'server refuses') state.refuse = () => ({ status: 500, code: 'internal' });
  await watchTitles(page, 'Alpha');
  const from = await lift(page, 'a');
  const to = end === 'refused lane' ? await middle(lane(page, 'finished')) : end === 'list opens' ? await middle(lane(page, 'work')) : { x: from.x, y: (await middle(card(page, 'c'))).y + 12 };
  await page.mouse.move(to.x, to.y, { steps: 6 });
  await inHand(page, from, to);
  if (end === 'Escape') await page.keyboard.press('Escape');
  await page.mouse.up();
  if (end === 'reduced motion') {
    await frames(page, 2);
    await expect(page.locator('.card-ghost')).toHaveCount(0);
  }
  if (end === 'server refuses') await expect(page.locator('.action-toast')).toContainText('The card was not moved.');
  if (end === 'list opens') await expect(page.locator('.assignee-menu').first()).toBeVisible();
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await still(page);
  await frames(page, 3);
  expect(await order(page)).toEqual(end === 'settles' || end === 'reduced motion' ? ['Bravo', 'Charlie', 'Alpha'] : ['Alpha', 'Bravo', 'Charlie']);
  await expect(card(page, 'a')).toHaveCSS('opacity', '1');
  const { frames: looked, ...seen } = await watched(page);
  expect(looked).toBeGreaterThan(10);
  expect(seen).toEqual({ most: 1, least: 1, listInAir: end === 'list opens', wide: 0 });
});

test('drop opens Assignee before the card lands, even if the Board refreshes', async ({ page }, info) => {
  const state = await open(page, info, [todoRow('a', 'Long'.repeat(20), { position: 900 })]);
  const events = await mockEvents(page);
  await page.reload();
  await expect(card(page, 'a')).toBeVisible();
  await still(page);
  const rate = await clock(page);
  await lift(page, 'a');
  const to = await middle(lane(page, 'work').locator('h2'));
  await page.mouse.move(to.x, to.y, { steps: 4 });
  await expect(lane(page, 'work')).toHaveAttribute('data-drop', 'assign');
  await rate(0);
  await page.mouse.up();
  await frames(page);
  expect(await page.locator('.assignee-menu').isVisible()).toBe(true);
  state.rows.push(todoRow('b', 'Bravo', { position: 800 }));
  await events.send(['b']);
  await expect(card(page, 'b')).toBeVisible();
  await expect(page.locator('.assignee-menu')).toBeVisible();
  await rate(1);
});

test('an owner change while landing cannot start work', async ({ page }, info) => {
  const state = await open(page, info);
  const events = await mockEvents(page);
  await page.reload();
  await expect(card(page, 'a')).toBeVisible();
  await still(page);
  let started = false;
  await page.route('**/threads/a/working', route => { started = true; return route.abort(); });
  const rate = await clock(page);
  await lift(page, 'a');
  const to = await middle(lane(page, 'work'));
  await page.mouse.move(to.x, to.y);
  await rate(0);
  await page.mouse.up();
  Object.assign(state.rows[0], { owner: 'alice', owner_name: 'Alice Ray', owner_mine: true });
  await events.send(['a']);
  await expect(page.locator('#assignee-a')).toHaveAttribute('aria-label', /Alice/);
  await rate(1);
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await frames(page);
  expect(started).toBe(false);
  await expect(page.locator('.assignee-menu')).toBeVisible();
});

test('after Escape and blur the next Board press opens the ticket', async ({ page }, info) => {
  await open(page, info);
  await lift(page, 'a');
  await page.keyboard.press('Escape');
  await page.evaluate(() => window.dispatchEvent(new Event('blur')));
  await title(page, 'b').press('Enter');
  await expect(peek(page)).toBeVisible();
  await page.mouse.up();
});

test('a card taken while the last one still settles leaves nothing behind', async ({ page }, info) => {
  await open(page, info);
  const rate = await clock(page);
  await lift(page, 'a');
  const to = await middle(lane(page, 'work'));
  await page.mouse.move(to.x, to.y, { steps: 3 });
  await rate(.05);
  await page.mouse.up();
  await frames(page, 3);
  expect(await page.locator('.assignee-menu').isVisible()).toBe(true);
  // The open list covers part of the Todo lane. Take a card in a different lane.
  await lift(page, 'w');
  await expect(page.locator('.card-ghost')).toHaveCount(1);
  await expect(page.locator('.card-ghost')).toContainText('Whiskey');
  await expect(card(page, 'a')).toHaveCSS('opacity', '1');
  await rate(1);
  await page.keyboard.press('Escape');
  await page.mouse.up();
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await expect(page.locator('.assignee-menu')).toHaveCount(0);
});

test('neighbours slide to make room, turn round from where they are, and the drop settles', async ({ page }, info) => {
  await open(page, info);
  const [a, b, c] = [await box(card(page, 'a')), await box(card(page, 'b')), await box(card(page, 'c'))];
  const rate = await clock(page);
  await lift(page, 'a');
  await rate(.05);
  await page.mouse.move(b.x + 40, b.y + b.height - 2);
  await frames(page, 6);
  const up = (await box(card(page, 'b'))).y;
  expect(up).toBeLessThanOrEqual(b.y);
  expect(up).toBeGreaterThan(a.y + 1);
  // Back again in the middle of the slide: it goes on from this place.
  await page.mouse.move(a.x + 40, a.y + 6);
  await frames(page, 2);
  expect(Math.abs((await box(card(page, 'b'))).y - up)).toBeLessThan(12);
  await rate(1);
  await page.mouse.move(c.x + 40, c.y + c.height - 2);
  await page.mouse.up();
  await expect.poll(() => order(page)).toEqual(['Bravo', 'Charlie', 'Alpha']);
  await expect(page.locator('.card-ghost')).toHaveCount(0);
  await still(page);
  expect((await box(card(page, 'b'))).y).toBeCloseTo(a.y, 0);
});

test('a refused move slides back from where the card was', async ({ page }, info) => {
  const state = await open(page, info);
  state.refuse = () => ({ status: 500, code: 'internal' });
  const c = await box(card(page, 'c'));
  await lift(page, 'a');
  await page.mouse.move(c.x + 40, c.y + c.height - 2, { steps: 3 });
  await page.mouse.up();
  await expect(page.locator('.action-toast')).toContainText('The card was not moved. Try again.');
  await expect.poll(() => order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
  await still(page);
  await expect(page.locator('.card-ghost')).toHaveCount(0);
});

test('a live change during a drag moves neither the held copy nor the neighbours', async ({ page }, info) => {
  const state = await open(page, info);
  const events = await mockEvents(page);
  await page.reload();
  await expect(card(page, 'a')).toBeVisible();
  await still(page);
  const from = await lift(page, 'a');
  const point = { x: from.x + 40, y: from.y + 20 };
  await page.mouse.move(point.x, point.y);
  await still(page);
  const b = await box(card(page, 'b'));
  const read = page.waitForResponse((response) => response.url().includes('/threads?limit=50'));
  state.rows = [todoRow('new', 'November', { position: 1000 }), ...state.rows];
  await events.send(['new']);
  await read;
  await frames(page, 4);
  await inHand(page, from, point);
  expect(await box(card(page, 'b'))).toEqual(b);
  await page.keyboard.press('Escape');
  await page.mouse.up();
  await expect(card(page, 'new')).toBeVisible();
});

test('with 100 cards only those in sight move', async ({ page }, info) => {
  await open(page, info, rows(95));
  const rate = await clock(page);
  const last = await box(card(page, 'more5'));
  await lift(page, 'a');
  await rate(.05);
  await page.mouse.move(last.x + 40, Math.min(last.y + 10, 800));
  await frames(page, 4);
  const moving = await page.evaluate(() => [...document.querySelectorAll('.request-card')].filter((one) => one.getAnimations().some((move) => !(move instanceof CSSTransition))).map((one) => one.getBoundingClientRect().top));
  expect(moving.length).toBeGreaterThan(3);
  expect(moving.length).toBeLessThan(25);
  await rate(1);
  await page.keyboard.press('Escape');
  await page.mouse.up();
});

test('a notice about hidden work waits until no card is under the pointer', async ({ page }, info) => {
  const state = await open(page, info);
  const events = await mockEvents(page);
  await page.reload();
  await expect(card(page, 'a')).toBeVisible();
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('Alpha');
  await page.locator('.filter-button').click();
  await still(page);
  const at = await middle(card(page, 'a'));
  await page.mouse.move(at.x, at.y);
  const before = await box(card(page, 'a'));
  state.rows = [...state.rows, todoRow('q', 'Quebec', { position: 1, status: 'needs_answer' })];
  const read = page.waitForResponse((response) => response.url().includes('/threads?limit=50'));
  await events.send(['q']);
  await read;
  await expect(page.getByRole('button', { name: '1 ticket needs you' })).toBeVisible();
  await frames(page, 3);
  expect(await box(card(page, 'a'))).toEqual(before);
  await page.mouse.move(4, 400);
  await expect(page.locator('.hidden-needs-you')).toBeVisible();
});

test('the Board comes back at the same place after a ticket and after another page', async ({ page }, info) => {
  await open(page, info, rows(40), { width: 1440, height: 700 });
  await page.evaluate(() => window.scrollTo(0, 600));
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(600);
  const target = page.locator('[data-lane="todo"] .ticket-open').filter({ hasText: 'Extra 10' });
  await target.evaluate((one: HTMLElement) => one.click());
  await expect(peek(page)).toBeVisible();
  await page.goBack();
  await expect(peek(page)).toHaveCount(0);
  expect(await page.evaluate(() => scrollY)).toBe(600);
  await page.getByRole('link', { name: 'Assets', exact: true }).locator('visible=true').first().click();
  await expect(page.getByRole('heading', { level: 1, name: 'Assets' })).toBeVisible();
  await page.goBack();
  await expect(card(page, 'a')).toBeAttached();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(600);
});

test('a menu opens from its button and leaves without holding the page', async ({ page }, info) => {
  await open(page, info);
  const rate = await clock(page);
  await rate(.05);
  await card(page, 'a').hover();
  const more = card(page, 'a').getByRole('button', { name: 'More', exact: true });
  await more.click();
  const menu = page.locator('.card-popover:not([inert])');
  await expect(menu).toBeVisible();
  expect(Number(await menu.evaluate((one) => getComputedStyle(one).opacity))).toBeLessThan(1);
  await page.keyboard.press('Escape');
  await expect(menu).toHaveCount(0);
  await expect(title(page, 'a')).toBeFocused();
  await more.click();
  await expect(menu).toHaveCount(1);
  await expect(leaving(page)).toHaveCount(0);
  await rate(1);
});

test.describe('success criteria', () => {
  const lines = ['One', 'Two', 'Three'].map((text) => ({ id: text, text, revision: 1, checked: false }));
  const line = (page: Page, text: string) => page.locator('.success-criteria li').filter({ hasText: text });
  const texts = (page: Page) => page.locator('.success-criteria li input[type=checkbox]').evaluateAll((all) => all.map((one) => one.closest('li')!.textContent));
  async function carry(page: Page, refuse = false) {
    const mock = await openReview(page, { thread: { status: 'todo', task: 'Say hello' }, jobs: [], criteria: lines });
    let answer = () => {};
    const asked = new Promise<void>((done) => { answer = done; });
    await page.route('**/criteria/One/position', async (route) => {
      await asked;
      if (refuse) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
      mock.criteria = [lines[1], lines[2], { ...lines[0], revision: 2 }];
      return route.fulfill({ json: { ...lines[0], revision: 2 } });
    });
    await expect(line(page, 'One')).toBeVisible();
    await still(page);
    const start = await box(line(page, 'One')), last = await box(line(page, 'Three'));
    const by = last.y - start.y + 4;
    const from = await middle(line(page, 'One').getByRole('button', { name: 'Edit One', exact: true }));
    await page.mouse.move(from.x, from.y);
    await page.mouse.down();
    await page.mouse.move(from.x, from.y + by, { steps: 4 });
    return { answer, start, by };
  }

  test('a line stays at the pointer, makes room and stands in its place before the server answers', async ({ page }) => {
    const { answer, start, by } = await carry(page);
    expect((await box(line(page, 'One'))).y).toBeCloseTo(start.y + by, 0);
    await still(page);
    expect((await box(line(page, 'Two'))).y).toBeCloseTo(start.y, 0);
    await page.mouse.up();
    expect(await texts(page)).toEqual([expect.stringContaining('Two'), expect.stringContaining('Three'), expect.stringContaining('One')]);
    answer();
    await still(page);
    await expect(line(page, 'One').getByRole('checkbox')).toBeEnabled();
    expect((await texts(page))[2]).toContain('One');
  });

  test('a refused line goes back to its place', async ({ page }) => {
    const { answer, start } = await carry(page, true);
    await page.mouse.up();
    expect((await texts(page))[2]).toContain('One');
    answer();
    await expect.poll(async () => (await texts(page))[0]).toContain('One');
    await still(page);
    expect((await box(line(page, 'One'))).x).toBeCloseTo(start.x, 0);
  });

  test('after pointer cancellation the next criterion press edits the line', async ({ page }) => {
    await carry(page);
    await page.evaluate(() => window.dispatchEvent(new PointerEvent('pointercancel', { pointerId: 1 })));
    await line(page, 'Two').getByRole('button', { name: 'Edit Two', exact: true }).press('Enter');
    await expect(page.getByRole('textbox', { name: 'Criterion' })).toBeVisible();
    await page.mouse.up();
  });

  test('Escape puts a held line back and keeps the ticket open', async ({ page }) => {
    const { start } = await carry(page);
    await page.keyboard.press('Escape');
    await page.mouse.up();
    await still(page);
    expect((await box(line(page, 'One'))).y).toBeCloseTo(start.y, 0);
    expect((await texts(page))[0]).toContain('One');
    await expect(peek(page)).toBeVisible();
    await expect(page.getByRole('textbox', { name: 'Criterion' })).toHaveCount(0);
  });
});

test.describe('calendar', () => {
  test.use({ timezoneId: 'UTC' });
  async function openCalendar(page: Page, info: TestInfo) {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.clock.setFixedTime(new Date('2026-12-16T10:00:00Z'));
    await mockTickets(page, []);
    const state = await mockCalendar(page, { events: [event('retro', 'Retro', '2026-12-16T14:00', '2026-12-16T15:00')] });
    await signIn(page, info);
    await page.evaluate(() => { location.hash = '#calendar'; });
    const retro = page.locator('.calendar-surface [data-item="event:retro"]');
    await expect(retro).toBeVisible();
    await still(page);
    const start = await box(retro), from = await middle(retro);
    const to = await middle(page.locator('.calendar-cell[data-day="2026-12-09"]'));
    return { retro, start, from, to, state };
  }

  test('after blur the next calendar press opens the event', async ({ page }, info) => {
    const { retro, from, to } = await openCalendar(page, info);
    await page.mouse.move(from.x, from.y);
    await page.mouse.down();
    await page.mouse.move(to.x, to.y, { steps: 5 });
    await page.evaluate(() => window.dispatchEvent(new Event('blur')));
    await retro.press('Enter');
    await expect(page.locator('.event-sheet[open]')).toBeVisible();
    await page.mouse.up();
  });

  test('an event stays at the pointer and slides into its day, and back after Escape', async ({ page }, info) => {
    const { retro, start, from, to, state } = await openCalendar(page, info);
    for (const how of ['Escape', 'drop']) {
      await page.mouse.move(from.x, from.y);
      await page.mouse.down();
      await page.mouse.move(to.x + 7, to.y + 5, { steps: 5 });
      const held = await box(retro);
      expect(held.x - start.x).toBeCloseTo(to.x + 7 - from.x, 0);
      expect(held.y - start.y).toBeCloseTo(to.y + 5 - from.y, 0);
      if (how === 'Escape') await page.keyboard.press('Escape');
      await page.mouse.up();
      await still(page);
      if (how === 'Escape') { expect(await box(retro)).toEqual(start); expect(state.writes).toEqual([]); }
    }
    await expect.poll(() => state.writes.length).toBe(1);
    const day = await box(page.locator('.calendar-cell[data-day="2026-12-09"]'));
    await expect.poll(async () => (await box(retro)).x - day.x).toBeLessThan(10);
    expect(await retro.evaluate((one: HTMLElement) => one.style.transform)).toBe('');
  });
});

test('a moved block of a note slides to its line, and its words go with the pointer', async ({ page }) => {
  await openEditor(page, 'Buy tiles\n\nCall Ada\n\nPaint\n');
  const line = (words: string) => page.locator('.cm-line').filter({ hasText: words });
  await line('Paint').hover();
  const grip = await box(page.locator('.block-grip'));
  await page.mouse.move(grip.x + 8, grip.y + 12);
  await page.mouse.down();
  const to = await box(line('Buy tiles'));
  await page.mouse.move(to.x, to.y + 2, { steps: 5 });
  const words = page.locator('.block-words').first();
  await expect(words).toHaveText('Paint');
  expect((await box(words)).x).toBeCloseTo(to.x + 12, 0);
  const rate = await clock(page);
  await rate(.05);
  await page.mouse.up();
  // The line that made room slides from where it was.
  const during = await box(line('Buy tiles'));
  await rate(1);
  await still(page);
  await expect(page.locator('.block-words')).toHaveCount(1);
  await expect(words).toBeHidden();
  expect((await box(line('Buy tiles'))).y).toBeGreaterThan(during.y + 4);
  expect(during.y).toBeGreaterThanOrEqual(to.y);
});

test.describe('phone', () => {
  test.use({ hasTouch: true, isMobile: true });
  const phone = { width: 390, height: 844 };
  async function finger(page: Page) {
    const client = await page.context().newCDPSession(page);
    // at is when it happened, in seconds, so that the speed of a flick does not depend on how busy this machine is.
    return (type: 'Start' | 'Move' | 'End' | 'Cancel', x = 0, y = 0, at?: number) => client.send('Input.dispatchTouchEvent', { type: `touch${type}` as 'touchStart', timestamp: at, touchPoints: type === 'End' || type === 'Cancel' ? [] : [{ x, y }] });
  }
  const sheetTop = (page: Page) => peek(page).evaluate((one) => one.getBoundingClientRect().top);

  test('catching an opening sheet without pulling does not close it', async ({ page }, info) => {
    await open(page, info, rows(), phone);
    const touch = await finger(page);
    const rate = await clock(page);
    await rate(0);
    await title(page, 'a').tap();
    await peek(page).evaluate(one => { one.getAnimations()[0].currentTime = 40; });
    const top = await sheetTop(page);
    expect(top).toBeGreaterThan(60);
    await touch('Start', 195, top + 10);
    await touch('End');
    await rate(1);
    await still(page);
    await expect(peek(page)).toBeVisible();
    expect(await sheetTop(page)).toBe(0);
  });

  test('a reopened sheet stays under the second finger', async ({ page }, info) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await open(page, info, rows(), phone);
    const touch = await finger(page);
    const sheet = page.locator('.ticket-compose[open]');
    const start = async () => {
      await page.locator('#new-request').evaluate((button: HTMLElement) => button.click());
      await expect(sheet).toBeVisible();
      const at = await middle(sheet.locator('.sheet-handle'));
      await touch('Start', at.x, at.y);
      await touch('Move', at.x, at.y + 90);
      await frames(page);
    };
    await start();
    await touch('End');
    await expect(sheet).toHaveCount(0);
    await start();
    await page.waitForTimeout(350);
    expect(await sheet.evaluate(one => new DOMMatrix(getComputedStyle(one).transform).m42)).toBeCloseTo(90, 0);
    await touch('Cancel');
  });

  for (const colorScheme of ['light', 'dark'] as const) test('opaque phone card through landing: ' + colorScheme, async ({ page }, info) => {
    await page.emulateMedia({ colorScheme });
    await open(page, info, rows(), phone);
    const rate = await clock(page);
    const ghost = page.locator('.card-ghost');
    const from = await lift(page, 'a');
    await page.mouse.move(from.x, from.y + 90);
    await still(page);
    expect(await ghost.evaluate(one => getComputedStyle(one).opacity)).toBe('1');
    await rate(0);
    await page.keyboard.press('Escape');
    await frames(page);
    expect(await ghost.evaluate(one => getComputedStyle(one).opacity)).toBe('1');
    await page.mouse.up();
    await rate(1);
  });

  test('a sheet follows the finger, returns after a short pull, and closes by a flick or Back', async ({ page }, info) => {
    await open(page, info, rows(), phone);
    const touch = await finger(page);
    await title(page, 'a').tap();
    await still(page);
    await touch('Start', 195, 10);
    for (const y of [14, 20, 30, 45]) { await touch('Move', 195, y); await frames(page, 2); expect(await sheetTop(page)).toBeCloseTo(y - 10, 0); }
    // Held still, so there is no speed left to throw it with.
    await page.waitForTimeout(150);
    await touch('End');
    await expect.poll(() => sheetTop(page)).toBe(0);
    await touch('Start', 195, 10);
    for (const y of [30, 60, 110]) await touch('Move', 195, y);
    await frames(page, 2);
    await touch('Cancel');
    await expect.poll(() => sheetTop(page)).toBe(0);
    const thrown = Date.now() / 1000;
    await touch('Start', 195, 10, thrown);
    for (const [i, y] of [22, 38, 56].entries()) { await touch('Move', 195, y, thrown + (i + 1) * .016); await frames(page, 2); }
    await touch('End', 0, 0, thrown + .056);
    await expect(peek(page)).toHaveCount(0);
    await expect(title(page, 'a')).toBeFocused();
    await expect(leaving(page)).toHaveCount(0);
    // Chrome takes the first tap after a flick for the end of a scroll, so the ticket is opened with a click.
    await title(page, 'a').click();
    await expect(peek(page)).toHaveCount(1);
    await still(page);
    const rate = await clock(page);
    await rate(.05);
    await page.goBack();
    await expect(peek(page)).toHaveCount(0);
    await expect(leaving(page)).toHaveCount(1);
    await rate(1);
    await expect(leaving(page)).toHaveCount(0);
  });

  test('a thrown sheet stays down while the browser is slow to go back', async ({ page }, info) => {
    await open(page, info, rows(), phone);
    const touch = await finger(page);
    await page.evaluate(() => {
      const back = history.back.bind(history);
      history.back = () => { setTimeout(back, 300); };
    });
    await title(page, 'a').tap();
    await still(page);
    await touch('Start', 195, 10);
    for (const y of [60, 160, 300]) { await touch('Move', 195, y); await frames(page, 2); }
    // The lowest place so far, and how far the sheet ever came back up from it.
    await peek(page).evaluate((one) => {
      const seen = window as unknown as { rose: number };
      seen.rose = 0;
      let low = one.getBoundingClientRect().top;
      requestAnimationFrame(function look() {
        if (!one.isConnected || one.closest('[inert]')) return;
        const top = one.getBoundingClientRect().top;
        seen.rose = Math.max(seen.rose, low - top);
        low = Math.max(low, top);
        requestAnimationFrame(look);
      });
    });
    await touch('End');
    await expect(peek(page)).toHaveCount(0);
    expect(await page.evaluate(() => (window as unknown as { rose: number }).rose)).toBeLessThan(2);
    await expect(leaving(page)).toHaveCount(0);
  });

  test('a menu sheet follows the finger too', async ({ page }, info) => {
    await open(page, info, rows(), phone);
    const touch = await finger(page);
    const at = await middle(card(page, 'b'));
    await touch('Start', at.x, at.y);
    const sheet = page.locator('.card-sheet:not([inert])');
    await expect(sheet).toBeVisible();
    // The finger that opened the menu may shake: nothing is dragged, opened or scrolled by it.
    await touch('Move', at.x + 2, at.y + 6);
    await touch('End');
    await still(page);
    await expect(peek(page)).toHaveCount(0);
    expect(await order(page)).toEqual(['Alpha', 'Bravo', 'Charlie']);
    const top = (await box(sheet)).y;
    await touch('Start', 195, top + 8);
    await touch('Move', 195, top + 28);
    await touch('Move', 195, top + 48);
    await frames(page, 2);
    expect((await box(sheet)).y).toBeCloseTo(top + 40, 0);
    await touch('Move', 195, top + 90);
    await touch('End');
    await expect(sheet).toHaveCount(0);
    await expect(title(page, 'b')).toBeFocused();
  });

  test('a finger that goes on after a long press lifts the card, and the page neither scrolls nor widens', async ({ page }, info) => {
    await open(page, info, rows(20), phone);
    await watchTitles(page, 'Alpha');
    const touch = await finger(page);
    const place = await box(card(page, 'a'));
    const from = { x: place.x + 60, y: place.y + 12, place };
    const c = await box(card(page, 'c'));
    await touch('Start', from.x, from.y);
    await expect(page.locator('.card-sheet:not([inert])')).toBeVisible();
    const point = { x: from.x + 200, y: c.y + c.height - 2 };
    for (let i = 1; i <= 6; i++) { await touch('Move', from.x + i * 200 / 6, from.y + (point.y - from.y) * i / 6); await frames(page, 1); }
    await expect(page.locator('.card-sheet:not([inert])')).toHaveCount(0);
    await inHand(page, from, point);
    expect(await page.evaluate(() => scrollY)).toBe(0);
    await touch('End');
    await expect(page.locator('.card-ghost')).toHaveCount(0);
    await still(page);
    expect((await order(page)).slice(0, 3)).toEqual(['Bravo', 'Charlie', 'Alpha']);
    await expect(peek(page)).toHaveCount(0);
    expect(await watched(page)).toMatchObject({ most: 1, least: 1, wide: 0 });
  });

  test('a finger up or down scrolls, a finger sideways moves the card with it', async ({ page }, info) => {
    await open(page, info, rows(20), phone);
    const touch = await finger(page);
    let at = await middle(card(page, 'c'));
    // A flick can keep moving the card even after scrollTo. Catch scrollend even if it fires at lift-off.
    const swipe = await page.evaluateHandle(() => ({
      ended: new Promise<Event>(resolve => document.addEventListener('scrollend', resolve, { once: true })),
    }));
    const time = Date.now() / 1000;
    await touch('Start', at.x, at.y, time);
    for (let i = 1; i <= 8; i++) await touch('Move', at.x + 2, at.y - i * 20, time + i * 0.01);
    await touch('End', 0, 0, time + 0.09);
    await swipe.evaluate(async ({ ended }) => { await ended; });
    await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(50);
    expect((await box(card(page, 'c'))).x).toBe((await box(card(page, 'b'))).x);
    await page.evaluate(() => window.scrollTo(0, 0));
    await expect(card(page, 'c')).toBeInViewport({ ratio: 1 });
    const start = await box(card(page, 'c'));
    at = await middle(card(page, 'c'));
    await touch('Start', at.x, at.y);
    for (let i = 1; i <= 4; i++) await touch('Move', at.x - i * 10, at.y);
    await expect.poll(async () => (await box(card(page, 'c'))).x).toBeCloseTo(start.x - 40, 0);
    await touch('End');
    await still(page);
    expect((await box(card(page, 'c'))).x).toBe(start.x);
    await expect(card(page, 'c')).toHaveAttribute('data-revealed', 'false');
  });
});
