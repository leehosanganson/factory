import { expect, test } from './fixture.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const width of [1440, 390]) {
  test(`New ticket keeps the draft action aligned and the picker visible at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await mockTickets(page, []);
    await signIn(page, info);
    await page.getByRole('button', { name: 'New ticket', exact: true }).first().click();
    const dialog = page.getByRole('dialog', { name: 'New ticket' });
    const title = dialog.getByLabel('Ticket title');
    await title.fill('Compare flour prices');
    const draft = dialog.getByRole('button', { name: 'Save draft' });
    const start = await draft.boundingBox();
    expect(start!.x).toBe((await title.boundingBox())!.x);
    const padding = await draft.evaluate(button => {
      const range = document.createRange();
      range.selectNodeContents(button);
      return range.getBoundingClientRect().left - button.getBoundingClientRect().left;
    });
    expect(padding).toBeGreaterThanOrEqual(12);
    await dialog.locator('.assignee-trigger').click();
    const menu = dialog.locator('.assignee-menu');
    await expect(menu).toBeInViewport({ ratio: 1 });
    await menu.getByRole('menuitemradio', { name: /Alice Ray/ }).click();
    await expect(dialog.locator('.assignee-trigger')).toContainText('Alice Ray');
  });
}

test('ticket review stays under the pointer when its details arrive', async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mockTickets(page, [todoRow('oven', 'Order the oven', { task: 'Check delivery times. '.repeat(60) })]);
  await signIn(page, info);
  let release!: () => void;
  const hold = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/threads/oven', async route => { await hold; await route.fallback(); });
  await page.locator('[data-thread-id="oven"]').click();
  const review = page.getByRole('dialog', { name: 'Ticket review' });
  await expect(review).toBeVisible();
  const top = (await review.boundingBox())!.y;
  release();
  await expect(review.locator('[data-current-thread]')).toBeVisible();
  expect((await review.boundingBox())!.y).toBe(top);
});
