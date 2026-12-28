import { expect, test } from './fixture.js';
import { card, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';
import { openReview, requestID, review, runningJob } from './review-mock.js';

const now = Date.parse('2026-12-21T10:10:00Z');
const step = (code: string, minutes = 0) => ({ code, at: new Date(now - minutes * 60_000).toISOString() });
const active = { status: 'in_progress', assigned_agent: 'codex', agent: 'Codex' };

test('Only working cards show known steps', async ({ page }, info) => {
  await page.clock.setFixedTime(now);
  const labels = {
    reading: 'Reading the files', editing: 'Making changes', testing: 'Running the tests', running: 'Running a command',
    searching: 'Looking it up online', planning: 'Planning', helping: 'Using a helper', working: 'Using a tool', thinking: 'Thinking',
  };
  await mockTickets(page, [
    ...Object.keys(labels).map(code => todoRow(code, code, { ...active, step: step(code) })),
    todoRow('unknown', 'Unknown', { ...active, step: step('constructor') }),
    todoRow('missing', 'Missing', active),
    todoRow('finished', 'Finished', { status: 'done', step: step('testing') }),
    todoRow('queued', 'Queued', { ...active, queued: true, step: step('testing') }),
    todoRow('waiting', 'Waiting', { status: 'needs_answer', step: step('testing') }),
    todoRow('stopped', 'Stopped', { status: 'done', outcome: 'stopped', step: step('testing') }),
  ]);
  await signIn(page, info);
  for (const [code, words] of Object.entries(labels)) await expect(card(page, code).locator('.live-step')).toHaveText(words);
  await expect(page.locator('.live-step')).toHaveCount(9);
});

test('Time moves on without a new step', async ({ page }, info) => {
  await page.clock.install({ time: now });
  await mockTickets(page, ['testing', 'thinking'].map(code => todoRow(code, code, { ...active, step: step(code, 4) })));
  await signIn(page, info);
  const tool = card(page, 'testing').locator('.live-step');
  const thought = card(page, 'thinking').locator('.live-step');
  await expect(tool).toHaveText('Running the tests');
  await expect(thought).toHaveText('Thinking');
  for (const minutes of [6, 65]) {
    await page.clock.fastForward((minutes === 6 ? 2 : 59) * 60_000);
    await expect(tool).toHaveText(`Running the tests for ${minutes} min`);
    await expect(thought).toHaveText(`Quiet for ${minutes} min`);
  }
});

test('A finished ticket hides its last step and history', async ({ page }) => {
  await openReview(page, { jobs: [{ ...runningJob([step('planning'), step('reading')]), status: 'succeeded' }] });
  await expect(review(page).locator('.live-step')).toHaveCount(0);
  await expect(review(page).getByText('Earlier steps')).toHaveCount(0);
});

test('An agent without steps keeps the recorded stage', async ({ page }) => {
  await openReview(page, { thread: active, jobs: [{ ...runningJob(), recorded_progress: { stage: 'implement', state: 'started' } }] });
  await expect(review(page).getByRole('img', { name: /Last recorded step: making the change, started/ })).toBeVisible();
  await expect(review(page).getByText('Earlier steps')).toHaveCount(0);
});

for (const width of [390, 820, 1180, 1440]) for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(`${width}px ${colorScheme}`, () => {
    test.use({ viewport: { width, height: width === 820 ? 1180 : 844 }, hasTouch: width < 1200 });
    test.beforeEach(async ({ page }) => { await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' }); });

    test('A live update keeps the order and height of cards', async ({ page }, info) => {
      await page.clock.setFixedTime(now);
      const work = todoRow('site', 'Show the delivery date on the order page and in the email that confirms the order', { ...active, project: 'Shop', step: step('planning') });
      await mockTickets(page, [work, todoRow('copy', 'Update the welcome page', { ...active, project: 'Site', step: step('reading') })]);
      const events = await mockEvents(page);
      await signIn(page, info);
      const ticket = card(page, work.id);
      const line = ticket.locator('.live-step');
      await expect(line).toHaveText('Planning');
      await page.evaluate(() => document.fonts.ready);
      const height = () => ticket.evaluate(el => el.clientHeight);
      const order = () => page.locator('.ticket-open').allTextContents();
      const before = { height: await height(), order: await order() };
      work.step = step('helping', 65);
      await events.send([work.id]);
      await expect(line).toHaveText('Using a helper for 65 min');
      expect({ height: await height(), order: await order() }).toEqual(before);
      const time = line.getByText('for 65 min');
      expect(await time.evaluate(el => el.getBoundingClientRect().right <= el.closest('.ticket')!.getBoundingClientRect().right)).toBe(true);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
    });

    test('The ticket follows new steps and keeps earlier ones behind a disclosure', async ({ page }) => {
      await page.clock.setFixedTime(now);
      const events = await mockEvents(page);
      const steps = [step('reading', 9), step('editing', 8)];
      const mock = await openReview(page, { thread: active, jobs: [runningJob(steps)] });
      const ticket = review(page);
      const run = ticket.locator('.thread-block').filter({ has: page.locator('.live-step') });
      await expect(run.locator('.discussion-byline')).toContainText('Codex');
      await expect(run.locator('.live-step')).toHaveText('Making changes for 8 min');
      mock.jobs = [runningJob([...steps, step('testing', 6)])];
      await events.send([requestID]);
      await expect(ticket.locator('.live-step')).toHaveText('Running the tests for 6 min');
      const summary = run.getByText('Earlier steps', { exact: true });
      const earlier = ticket.locator('.earlier-steps li');
      await expect(earlier.first()).toBeHidden();
      if (width < 1200) await summary.tap();
      else await summary.click();
      await expect(earlier.first()).toBeVisible();
      await expect(earlier).toHaveText([/Making changes/, /Reading the files/]);
      await expect(earlier.first().locator('time')).toHaveAttribute('datetime', steps[1].at);
      await summary.press('Enter');
      await expect(earlier.first()).toBeHidden();
      await summary.press('Space');
      await expect(earlier.first()).toBeVisible();
    });
  });
}
