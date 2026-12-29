import { expect, test } from './fixture.js';
import { card, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const width of [640, 320]) test(`Todo quick entry keeps its focus at ${128000 / width}% reflow`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: width * 3 / 4 });
  await page.emulateMedia({ reducedMotion: 'reduce', forcedColors: 'active' });
  await mockTickets(page, [todoRow('first', 'Plant bulbs', { position: 1 })]);
  await signIn(page, info);
  const add = page.getByRole('button', { name: 'Add to Todo' });
  await expect(add).toBeVisible();
  expect((await add.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await add.press('Enter');
  const title = page.getByRole('textbox', { name: 'Title', exact: true });
  await expect(title).toBeFocused();
  await expect(title).toHaveCSS('outline-style', 'solid');
  await expect(title).toBeInViewport();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
  await page.keyboard.type('Pack seeds');
  await page.keyboard.press('Escape');
  await expect(add).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(title).toHaveValue('Pack seeds');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Pack seeds' })).toBeVisible();
  await expect(title).toBeFocused();
});

test('a filtered question arrives while another is visible, without moving focus', async ({ page }, info) => {
  const state = await mockTickets(page, [todoRow('one', 'Order seedlings', { status: 'needs_answer', position: 2 }), todoRow('two', 'Dig beds', { status: 'in_progress', position: 1 })]);
  const events = await mockEvents(page);
  await signIn(page, info);
  await page.locator('.filter-button').click();
  const search = page.getByLabel('Search tickets');
  await search.fill('Order');
  await expect(card(page, 'one')).toBeVisible();
  state.rows.unshift(todoRow('three', 'Choose pot size', { status: 'needs_answer', position: 3 }));
  await events.send(['three']);
  const note = page.locator('.hidden-needs-you');
  await expect(note).toContainText('1 needs you · hidden by filter', { timeout: 15000 });
  await expect(page.locator('[data-announcer="polite"]')).toContainText('Choose pot size needs you');
  await expect(search).toBeFocused();
  await expect(search).toHaveValue('Order');
  await note.getByRole('button', { name: 'Show' }).click();
  await expect(card(page, 'three')).toBeVisible();
  await expect(page.locator('.filter-button')).toBeFocused();
});

test('a partial list of closed work does not promise All clear', async ({ page }, info) => {
  const rows = [todoRow('one', 'Order seedlings', { status: 'done', completed_at: '2026-10-01T10:00:00Z' })];
  await mockTickets(page, rows);
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: rows, has_more: true, next_cursor: 'older' } }));
  await signIn(page, info);
  await expect(page.getByRole('button', { name: 'Load older tickets' })).toBeVisible();
  await expect(page.locator('.all-clear')).toHaveCount(0);
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('Order');
  await expect(page.getByText('Filters only the tickets loaded so far.')).toBeVisible();
  await page.getByLabel('Search tickets').fill('paint');
  await expect(page.getByText('No matching tickets in the loaded history')).toBeVisible();
});

for (const leave of [false, true]) test(`delayed refusal follows the card only if focus stayed (leave: ${leave})`, async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const state = await mockTickets(page, Array.from({ length: 24 }, (_, i) => todoRow(`row${i}`, `Order ${i}`, { position: 24 - i })));
  state.refuse = field => field === 'position' ? { status: 409, code: 'conflict' } : undefined;
  await signIn(page, info);
  const last = card(page, 'row23');
  const title = last.locator('.ticket-open');
  let release!: () => void;
  await page.route('**/ui/api/v1/threads/*/position', async route => {
    await new Promise<void>(done => { release = done; });
    await route.fallback();
  });
  await last.hover();
  await last.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Move to top' }).press('Enter');
  await expect(page.locator('.ticket-open').first()).toHaveText('Order 23');
  await expect(title).toBeInViewport();
  await expect.poll(() => !!release).toBe(true);
  const filter = page.locator('.filter-button');
  if (leave) await filter.press('Enter');
  release();
  await expect(page.locator('.action-toast')).toContainText('The card was not moved.');
  await expect(page.locator('.ticket-open').last()).toHaveText('Order 23');
  if (leave) {
    await expect(page.locator('#board-filters')).toContainText('Owner');
    expect(await page.locator('#board-filters').evaluate(el => el.contains(document.activeElement))).toBe(true);
    await expect(title).not.toBeInViewport();
  } else {
    await expect(title).toBeFocused();
    await expect(title).toBeInViewport({ ratio: 1 });
  }
});

test('Escape leaves the saved draft intact and discard moves focus to its neighbour', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.evaluate(() => {
    sessionStorage.setItem('factory.drafts.open', '1');
    sessionStorage.setItem('factory.drafts.v1', JSON.stringify(['A', 'B'].map(key => ({ key, requestKey: key, request: { task: key + '\n  details', repository: 'fixture', criteria: ['One', 'Two'] } }))));
  });
  await page.reload();
  const more = page.locator('.drafts-tray').getByRole('button', { name: 'More' });
  await more.first().press('Enter');
  await page.getByRole('button', { name: 'Edit', exact: true }).press('Enter');
  const task = page.getByLabel('Edit specification');
  await expect(task).toHaveValue('A\n  details');
  const criteria = page.getByLabel('Success criteria', { exact: true });
  await criteria.fill('Not saved either');
  await task.fill('Not saved');
  await task.press('Escape');
  await expect(more.first()).toBeFocused();
  await page.keyboard.press('Enter');
  await page.getByRole('button', { name: 'Edit', exact: true }).press('Enter');
  await expect(task).toHaveValue('A\n  details');
  await expect(criteria).toHaveValue('One\nTwo');
  await criteria.press('Escape');
  await page.keyboard.press('Enter');
  await page.getByRole('button', { name: 'Discard', exact: true }).press('Enter');
  await expect(more).toHaveCount(1);
  await expect(more).toBeFocused();
});
