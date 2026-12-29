import { expect, test } from './fixture.js';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

test('a phone card opens the ticket to answer a question', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const ask = { ...todoRow('tea', 'Choose tea', { status: 'needs_answer' }), question: 'Which tea?' };
  const state = await mockTickets(page, [todoRow('menu', 'Plan the menu'), ask]);
  await page.route('**/ui/api/v1/threads/tea', route => route.fulfill({ json: {
    thread: state.rows[1], jobs: [{ id: 'first', status: 'succeeded', created_at: ask.created_at, awaiting_answer: { question: ask.question } }],
  } }));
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
  expect(todo!.y).toBeGreaterThan(asked!.y + asked!.height);
  expect(asked!.x).toBe(todo!.x);
  expect(asked!.width).toBeGreaterThan(340);
  await ticket.locator('.ticket-open').click();
  const review = page.locator('.request-peek');
  await review.getByLabel('Your answer').fill('Green');
  await review.getByRole('button', { name: 'Answer', exact: true }).click();
  await expect.poll(() => bodies).toEqual(['Green']);
  await expect(page.locator('[data-lane="work"] [data-thread-id="tea"]')).toHaveCount(1);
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
