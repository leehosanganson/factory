import { expect, test } from './fixture.js';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

test('a short answer is sent from a card on a phone without opening the ticket', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const ask = { ...todoRow('tea', 'Choose tea', { status: 'needs_answer' }), question: 'Which tea?' };
  const state = await mockTickets(page, [todoRow('menu', 'Plan the menu'), ask]);
  const bodies: string[] = [];
  await page.route('**/ui/api/v1/threads/tea/comments', route => {
    bodies.push(route.request().postDataJSON().body);
    state.rows[1] = { ...ask, status: 'in_progress' };
    return route.fulfill({ json: { started_job_id: 'run' } });
  });
  await signIn(page, info);
  // Every lane with tickets is on the page, one below the other at full width.
  const ticket = card(page, 'tea');
  await expect(ticket).toBeInViewport({ ratio: 1 });
  await expect(card(page, 'menu')).toBeInViewport({ ratio: 1 });
  const [todo, asked] = await Promise.all([card(page, 'menu').boundingBox(), ticket.boundingBox()]);
  expect(asked!.y).toBeGreaterThan(todo!.y + todo!.height);
  expect(asked!.x).toBe(todo!.x);
  expect(asked!.width).toBeGreaterThan(340);
  await ticket.getByLabel('Answer: Choose tea').click();
  await ticket.getByLabel('Your answer').fill('Green');
  await ticket.getByLabel('Your answer').press('Enter');
  await expect.poll(() => bodies).toEqual(['Green']);
  await expect(page.locator('[data-lane="work"] [data-thread-id="tea"]')).toHaveCount(1);
  await expect(page.locator('.request-peek')).toHaveCount(0);
});

test('card approval warns about unchecked changes and pins the confirmed job', async ({ page }, info) => {
  const row = todoRow('map', 'Map the trail', { status: 'done' });
  const state = await mockTickets(page, [row]);
  const approvals: string[] = [];
  await page.route('**/ui/api/v1/threads/map', route => route.fulfill({ json: {
    thread: row, jobs: [{ id: 'latest', status: 'succeeded', can_accept: true, download: true }],
  } }));
  await page.route('**/ui/api/v1/threads/map/merge', route => {
    approvals.push(route.request().headers()['if-match']);
    state.rows = [];
    return route.fulfill({ json: {} });
  });
  await signIn(page, info);
  const approve = card(page, 'map').getByLabel('Approve', { exact: true });
  await approve.click();
  const confirm = page.getByRole('dialog');
  await expect(confirm).toContainText('whether this work was checked');
  await page.keyboard.press('Escape');
  await expect(confirm).toHaveCount(0);
  expect(approvals).toEqual([]);
  await approve.click();
  await confirm.getByRole('button', { name: 'Approve anyway' }).click();
  await expect.poll(() => approvals).toEqual(['"latest"']);
  await expect(card(page, 'map')).toHaveCount(0);
});

test('Enter in search opens the chosen page, not the card that had the focus', async ({ page }, info) => {
  await mockTickets(page, [todoRow('menu', 'Plan the menu')]);
  await signIn(page, info);
  await card(page, 'menu').getByRole('button', { name: 'Plan the menu', exact: true }).click();
  await expect(page.locator('.request-peek')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('.request-peek')).toHaveCount(0);
  await expect(card(page, 'menu').getByRole('button', { name: 'Plan the menu', exact: true })).toBeFocused();
  await page.keyboard.press('Control+k');
  await page.getByRole('combobox', { name: 'Search Factory' }).fill('Goals');
  await expect(page.getByRole('option', { name: 'Goals', exact: true })).toHaveAttribute('aria-selected', 'true');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Goals', level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/#goals$/);
});
