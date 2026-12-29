import type { Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { card, lane, mockTickets, signIn, todoRow } from './tickets-mock.js';

const toggle = (page: Page) => page.getByRole('button', { name: /^Backlog \d+$/ });
const list = (page: Page) => page.locator('[data-lane="backlog"]');
const title = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`);
async function open(page: Page, info: TestInfo, width = 1440) {
  await page.setViewportSize({ width, height: 844 });
  const state = await mockTickets(page, [
    todoRow('a', 'Plant beans', { position: 60, backlog: false }),
    todoRow('b', 'Water the garden', { position: 40, backlog: false }),
    todoRow('c', 'Build a shed', { position: 20, backlog: true }),
    todoRow('d', 'Gather seeds', { position: 10, backlog: true }),
  ]);
  await signIn(page, info);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 2');
  await toggle(page).click();
  return state;
}

test('an empty list takes a long title and gives it back', async ({ page }, info) => {
  const name = 'Greenhouse'.repeat(24);
  await mockTickets(page, [todoRow('a', name, { position: 10, backlog: false })]);
  await signIn(page, info);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  await toggle(page).click();
  await expect(list(page).getByText('No tickets')).toBeVisible();
  await title(page, 'a').dragTo(list(page));
  await expect(list(page).getByText(name)).toBeVisible();
  await expect(title(page, 'a').locator('span')).toHaveAttribute('title', name);
  expect(await list(page).evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await title(page, 'a').dragTo(lane(page, 'todo'));
  await expect(lane(page, 'todo').getByText(name)).toBeVisible();
});

test('an older server keeps the existing Todo board', async ({ page }, info) => {
  await mockTickets(page, [todoRow('a', 'Plant beans', { position: 10 })]);
  await signIn(page, info);
  await expect(lane(page, 'todo').getByText('Plant beans')).toBeVisible();
  await expect(toggle(page)).toHaveCount(0);
});

test('a ticket that belongs to someone else has no Backlog move', async ({ page }, info) => {
  const state = await mockTickets(page, [todoRow('a', 'Plant beans', { position: 10, owner: 'bob', owner_name: 'Bob Lee', backlog: false })]);
  await signIn(page, info);
  await title(page, 'a').press('Shift+ArrowLeft');
  await expect(toggle(page)).toHaveAccessibleName('Backlog 0');
  await expect(lane(page, 'todo').getByText('Plant beans')).toBeVisible();
  expect(state.fieldPuts).toHaveLength(0);
});

test('Backlog and Todo share keyboard moves, focus and Undo', async ({ page }, info) => {
  await open(page, info);
  await title(page, 'c').press('Shift+ArrowRight');
  await expect(lane(page, 'todo').getByText('Build a shed')).toBeVisible();
  await expect(title(page, 'c')).toBeFocused();
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(list(page).getByText('Build a shed')).toBeVisible();
  await title(page, 'a').press('Shift+ArrowLeft');
  await expect(list(page).getByText('Plant beans')).toBeVisible();
  await expect(title(page, 'a')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(list(page)).toBeHidden();
});

test('drop in a gap, back on the closed control and reorder Backlog', async ({ page }, info) => {
  const state = await open(page, info);
  await title(page, 'c').dragTo(card(page, 'b'), { targetPosition: { x: 40, y: 3 } });
  await expect(lane(page, 'todo').locator('.ticket-open')).toHaveText(['Plant beans', 'Build a shed', 'Water the garden']);
  await expect.poll(() => state.fieldPuts[0]?.body).toEqual({ above: 'a', below: 'b', backlog: false });
  await toggle(page).click();
  await title(page, 'c').dragTo(toggle(page));
  await expect(toggle(page)).toHaveAccessibleName('Backlog 2');
  await toggle(page).click();
  await title(page, 'd').dragTo(card(page, 'c'), { targetPosition: { x: 40, y: 2 } });
  await expect(list(page).locator('.ticket-open')).toHaveText(['Gather seeds', 'Build a shed']);
});

test('menu, failed save and filter preserve placement', async ({ page }, info) => {
  const state = await open(page, info);
  state.refuse = field => field === 'position' ? 'abort' : undefined;
  await title(page, 'c').click({ button: 'right' });
  await page.getByRole('menuitem', { name: 'Move to Todo' }).click();
  await expect(page.getByText(/The card was not moved/).first()).toBeVisible();
  await expect(list(page).getByText('Build a shed')).toBeVisible();
  state.refuse = undefined;
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('searchbox', { name: 'Search tickets' }).fill('seeds');
  await expect(list(page).locator('.ticket-open')).toHaveText(['Gather seeds']);
  await expect(toggle(page)).toHaveAccessibleName('Backlog 1');
});

test('hover opens Backlog and Working still asks who will start', async ({ page }, info) => {
  await open(page, info);
  await toggle(page).click();
  await title(page, 'a').hover();
  await page.mouse.down();
  await toggle(page).hover();
  await expect(list(page)).toBeVisible();
  await page.mouse.up();
  await expect(list(page).getByText('Plant beans')).toBeVisible();
  await title(page, 'c').dragTo(lane(page, 'work'));
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await expect(lane(page, 'work').getByText('Build a shed')).toBeVisible();
});

test.describe('touch', () => {
  test.use({ hasTouch: true, isMobile: true });
  for (const width of [390, 820, 1180]) test(`move from Backlog at ${width}`, async ({ page }, info) => {
    await open(page, info, width);
    const sheet = page.getByRole('dialog', { name: 'Backlog' });
    if (width < 941) await expect(sheet).toBeVisible();
    else await expect(sheet).toHaveCount(0);
    const client = await page.context().newCDPSession(page);
    const source = title(page, 'c');
    const face = card(page, 'c').getByRole('button', { name: /Assignee/ });
    expect((await face.boundingBox())!.x).toBeGreaterThan((await source.boundingBox())!.x + 100);
    await source.evaluate(node => Promise.all(node.getAnimations({ subtree: true }).map(item => item.finished)));
    await source.hover();
    const box = (await source.boundingBox())!;
    await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: box.x + 20, y: box.y + box.height / 2 }] });
    const first = page.getByRole('menuitem').first();
    await expect(first).toHaveAccessibleName('Move to Todo');
    if (width >= 941) {
      const dest = (await title(page, 'a').boundingBox())!;
      await client.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: dest.x + 20, y: dest.y + 3 }] });
    }
    await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    if (width < 941) await first.tap();
    await expect(lane(page, 'todo').getByText('Build a shed')).toBeVisible();
    await expect(sheet).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
});

test('create in Backlog and remember the open list', async ({ page }, info) => {
  const state = await open(page, info);
  await page.getByRole('button', { name: 'Add to Backlog', exact: true }).click();
  await page.getByLabel('Ticket title', { exact: true }).fill('Collect rainwater');
  await page.locator('#add-ticket').click();
  await expect(list(page).getByText('Collect rainwater')).toBeVisible();
  expect(state.created[0]).toMatchObject({ backlog: true, start: false });
  await page.reload();
  await expect(list(page).getByText('Collect rainwater')).toBeVisible();
});
