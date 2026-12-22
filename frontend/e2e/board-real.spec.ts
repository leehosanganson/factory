import type { Browser, Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { lane, signIn } from './tickets-mock.js';

// The board against the real server and its SQLite store: no route is replaced, so the page and the API must agree.
test.use({ liveBoard: true });

const named = (page: Page, title: string) => page.locator('.request-card').filter({ has: page.locator('.ticket-open', { hasText: title }) });

// elsewhere signs the same person in again in another browser and changes a ticket through the API alone.
async function elsewhere(browser: Browser, info: TestInfo) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await context.newPage();
  await signIn(page, info);
  return {
    put: (path: string, body: object) => page.evaluate(async ({ path, body }) => {
      const session = await (await fetch('/ui/session')).json() as { csrf: string };
      const answer = await fetch(`/ui/api/v1/threads/${path}`, { method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf }, body: JSON.stringify(body) });
      return { status: answer.status, body: await answer.json() as Record<string, unknown> };
    }, { path, body }),
    close: () => context.close(),
  };
}

test('adds, marks and moves tickets on the real server, and follows a change made elsewhere', async ({ page, browser }, info) => {
  test.setTimeout(90_000);
  // Other specs share this server, so the titles are this run's own.
  const run = Date.now().toString(36);
  const titles = ['One', 'Two', 'Three'].map((name) => `${name} ${run}`);
  const mine = async () => (await lane(page, 'todo').locator('.ticket-open').allTextContents()).filter((title) => title.endsWith(run));
  await page.setViewportSize({ width: 1440, height: 900 });
  const stream = page.waitForResponse('**/ui/api/v1/threads/events');
  await signIn(page, info);
  expect((await stream).headers()['content-type']).toContain('text/event-stream');

  await page.getByRole('button', { name: 'Add to Todo' }).click();
  for (const title of titles) {
    await page.keyboard.type(title);
    await page.keyboard.press('Enter');
    await expect(named(page, title)).toBeVisible();
  }
  await page.keyboard.press('Escape');
  await expect.poll(mine).toEqual([titles[2], titles[1], titles[0]]);

  const saved = (field: string) => page.waitForResponse((response) => response.request().method() === 'PUT' && response.url().endsWith(`/${field}`));
  const one = named(page, titles[0]);
  await one.locator('.ticket-open').focus();
  await page.keyboard.press('p');
  let answer = saved('priority');
  await page.getByRole('menuitemradio', { name: 'High' }).click();
  expect((await answer).status()).toBe(200);
  await expect(one.getByRole('img', { name: 'High priority' })).toBeVisible();
  await one.locator('.ticket-open').focus();
  await page.keyboard.press('l');
  answer = saved('labels');
  await page.keyboard.type(`Real ${run}`);
  await page.keyboard.press('Enter');
  expect((await answer).status()).toBe(200);
  await page.keyboard.press('Escape');
  await expect(one.locator('.label-chip')).toHaveText([`Real ${run}`]);

  // The first ticket goes to the top by dragging. The page may have scrolled, and a card dropped on the top bar stays
  // where it was, so the target is brought to the middle first.
  await named(page, titles[2]).evaluate((card) => card.scrollIntoView({ block: 'center', behavior: 'instant' }));
  const from = (await one.boundingBox())!;
  const top = (await named(page, titles[2]).boundingBox())!;
  answer = saved('position');
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(top.x + top.width / 2, top.y + 4, { steps: 10 });
  await page.mouse.up();
  expect((await answer).status()).toBe(200);
  const moved = [titles[0], titles[2], titles[1]];
  await expect.poll(mine).toEqual(moved);

  await page.reload();
  await expect(one).toBeVisible();
  expect(await mine()).toEqual(moved);
  await expect(one.getByRole('img', { name: 'High priority' })).toBeVisible();
  await expect(one.locator('.label-chip')).toHaveText([`Real ${run}`]);

  // A second browser changes a ticket. The page's clock stands still, so no timed refresh can bring the change.
  await page.clock.install();
  const live = page.waitForResponse('**/ui/api/v1/threads/events');
  await page.reload();
  await live;
  await expect(one).toBeVisible();
  await page.clock.pauseAt(Date.now() + 3000);
  const id = await named(page, titles[1]).locator('.ticket-open').getAttribute('data-thread-id');
  const other = await elsewhere(browser, info);
  expect(await other.put(`${id}/priority`, { priority: 'urgent' })).toMatchObject({ status: 200 });
  await expect(named(page, titles[1]).getByRole('img', { name: 'Urgent priority' })).toBeVisible();
  const first = await one.locator('.ticket-open').getAttribute('data-thread-id');
  expect(await other.put(`${id}/position`, { above: null, below: first })).toMatchObject({ status: 200 });
  await expect.poll(mine).toEqual([titles[1], titles[0], titles[2]]);
  await other.close();
});
