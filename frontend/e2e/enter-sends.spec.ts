import type { Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { addNote, openReview, requestID, result } from './review-mock.js';

// Enter in the ticket's box does what the button beside it does.

const box = (page: Page) => page.locator('#thread-comment');
const steer = { id: 'run-1', status: 'running', changes: undefined, pull_request: undefined, verification: undefined, reply: undefined };

test('Enter sends the ticket back, and Shift+Enter makes a new line', async ({ page }) => {
  const mock = await openReview(page);
  await box(page).focus();
  await page.keyboard.type('Say hello');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('twice.');
  await expect(box(page)).toHaveValue('Say hello\ntwice.');
  expect(mock.bodies).toEqual([]);
  await page.keyboard.press('Enter');
  await expect.poll(() => mock.bodies).toEqual(['Say hello\ntwice.']);
  await expect(box(page)).toHaveValue('');
});

test('Enter does nothing in an empty box, while a word is being composed, or when it repeats', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, '“Use make run to start.”', 'Once is enough.');
  await box(page).focus();
  await page.keyboard.press('Enter');
  await expect(box(page)).toHaveValue('');
  await box(page).fill('Konnichiwa');
  const press = (init: { isComposing?: boolean; repeat?: boolean }) => box(page).evaluate((field, event) => field.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true, ...event })), init);
  // An unhandled key event returns true, so the browser keeps it for the word being composed.
  expect(await press({ isComposing: true })).toBe(true);
  expect(await press({ repeat: true })).toBe(false);
  await box(page).fill('x'.repeat(4001));
  await page.keyboard.press('Enter');
  await expect(box(page)).toHaveValue('x'.repeat(4001));
  expect(mock.bodies).toEqual([]);
});

test('a second Enter while the first is on its way sends nothing more', async ({ page }) => {
  const mock = await openReview(page);
  let sent = 0;
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route(`**/ui/api/v1/threads/${requestID}/comments`, async (route) => { sent++; await held; await route.fallback(); });
  await box(page).fill('Once.');
  await page.keyboard.press('Enter');
  await expect.poll(() => sent).toBe(1);
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');
  release();
  await expect.poll(() => mock.bodies).toEqual(['Once.']);
  expect(sent).toBe(1);
});

test('Enter answers a question', async ({ page }) => {
  const mock = await openReview(page, { jobs: [result({ changes: undefined, pull_request: undefined, awaiting_answer: { question: 'Which colour?' } })], thread: { status: 'needs_answer' } });
  await page.getByLabel('Your answer', { exact: true }).fill('Blue.');
  await page.keyboard.press('Enter');
  await expect.poll(() => mock.bodies).toEqual(['Blue.']);
});

for (const now of [true, false]) {
  test(`Enter does what ${now ? 'Send now' : 'Comment'} does while the agent works`, async ({ page }) => {
    const bodies: unknown[] = [];
    // Playwright asks the newest route first, so these go in after the review's own.
    await openReview(page, { thread: { status: 'in_progress' }, jobs: [result(steer)] });
    await page.route(`**/ui/api/v1/threads/${requestID}/entries**`, (route) => route.fulfill({ json: { entries: [], has_more: false, next_cursor: '', steerable_job_id: 'run-1', steerable_now: true } }));
    await page.route(`**/ui/api/v1/threads/${requestID}/comments`, (route) => { bodies.push(route.request().postDataJSON()); return route.fulfill({ json: { entry: {} } }); });
    await page.reload();
    if (now) await page.getByText('Interrupt', { exact: true }).click();
    await expect(page.getByRole('button', { name: now ? 'Send now' : 'Comment', exact: true })).toBeVisible();
    await box(page).fill('Use blue.');
    await page.keyboard.press('Enter');
    await expect.poll(() => bodies).toEqual([now ? { body: 'Use blue.', steer_job_id: 'run-1' } : { body: 'Use blue.' }]);
  });
}

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('Enter makes a new line', async ({ page }) => {
    const mock = await openReview(page);
    await box(page).tap();
    await page.keyboard.type('Say');
    await page.keyboard.press('Enter');
    await page.keyboard.type('hello');
    await expect(box(page)).toHaveValue('Say\nhello');
    expect(mock.bodies).toEqual([]);
  });
});
