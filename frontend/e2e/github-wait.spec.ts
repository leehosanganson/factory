import { expect, test, type Page } from './fixture.js';
import { expectGap, expectSizes } from './sizes.js';
import { openReview, result, review } from './review-mock.js';

test.beforeEach(async ({ page }) => {
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async route => {
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page closed while this read was in flight.
      const agents = ['Patch', 'Scout'].map(name => ({ name, label: name, ready: true }));
      await route.fulfill({ response, json: { ...body, agents, execution_ready: true } });
    });
  }
});

const commit = 'a'.repeat(40);
const url = 'https://github.com/example/shop/pull/42';
const run = 'https://github.com/example/shop/actions/runs/12';
const criteria = ['Only filtered orders', 'One row per order', 'Column headings', 'Dates use local time', 'Totals include tax'].map((text, i) => ({ id: String(i), text, checked: false, revision: 1 }));
const report = { answer: 'good', commit, results: criteria.map(({ id }) => ({ id, revision: 1, passed: true, proof: 'Verified with a sample order.' })) };
function ticket(state: string) {
  const ready = state === 'passed';
  const red = state === 'failed';
  const step = { builder: 'Patch', checker: 'Scout', state: 'succeeded', round: 1 };
  const failed = ready || red ? [{ name: 'preview', url: run, required: false }] : [];
  if (red) failed.unshift({ name: 'export-csv', url: run, required: true }, { name: 'integration-'.repeat(12), url: run, required: true });
  const thread = { title: 'Export orders as CSV', mine: true, project: 'shop', step_turn: 'nobody', github_check_state: state,
    status: ready ? 'done' : red ? 'needs_answer' : 'in_progress', state: ready ? 'review' : red ? 'needs_you' : 'working',
    review: { paired: true, send_back: true, latest_id: 'two', take_over: !ready, job_id: ready ? 'one' : undefined },
    steps: [{ ...step, job_id: 'one', kind: 'build', agent: 'Patch' }, { ...step, job_id: 'two', kind: 'check', agent: 'Scout', report, github_checks: { state, failed } }] };
  const specification = { repository: 'shop', task: thread.title };
  const jobs = [result({ id: 'one', agent: 'Patch', specification, reply: 'Added a CSV download.', changes: [{ path: 'export.ts', added: 9, deleted: 0 }], pull_request: { url, number: 42, commit, review: { state: 'waiting' }, can_merge: ready } }),
    result({ id: 'two', agent: 'Scout', specification, reply: 'Passed', changes: undefined, pull_request: undefined, verification: undefined })];
  return { thread, jobs, criteria };
}

async function picture(page: Page, state: string) {
  if (!process.env.STEP_PICTURES || test.info().repeatEachIndex) return;
  await page.evaluate(() => document.fonts.ready);
  for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    for (const colorScheme of ['dark', 'light'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.screenshot({ path: `../bin/pictures/${state}-${width}-${colorScheme}.png`, animations: 'disabled' });
    }
  }
}

test('GitHub wait clears on its own; optional failure does not block approval', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const mock = await openReview(page, ticket('waiting'));
  const line = review(page).locator('.ticket-steps');
  await expect(line.locator('[aria-current=step]')).toContainText('GitHub');
  await expect(line).toContainText('Waiting for GitHub');
  await expect(line.getByRole('link', { name: 'GitHub', exact: true })).toHaveAttribute('href', url);
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  for (const name of ['Stop', 'Take over', 'Send back']) await expect(review(page).getByRole('button', { name, exact: true })).toBeVisible();
  await picture(page, 'waiting');
  Object.assign(mock.thread, ticket('passed').thread);
  mock.jobs = ticket('passed').jobs;
  await expect(line).toContainText('GitHub passed', { timeout: 15000 });
  await expect(line).toContainText('Not required');
  // The ring shows whose turn it is.
  await expect(line.locator('[aria-current=step] [data-face]')).toHaveCSS('outline-style', 'solid');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await picture(page, 'ready');
});

for (const state of ['offline', 'failed']) test(`GitHub ${state} on a phone`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, ticket(state));
  const line = review(page).locator('.ticket-steps');
  if (state === 'failed') {
    await expect(line.getByRole('link', { name: /failed/ })).toHaveCount(3);
    await expect(review(page).getByLabel('Your answer')).toHaveCount(0);
    await expect(line.getByRole('link', { name: 'export-csv failed' })).toHaveAttribute('href', run);
    await expect(line).not.toContainText('5 of 5 met');
    expect(await line.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  } else {
    await expect(line).toContainText('GitHub does not answer');
    await expect(line).toContainText('Retrying');
  }
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await picture(page, state);
});

test('Board names the GitHub wait', async ({ page }) => {
  await openReview(page, ticket('waiting'));
  await page.evaluate(() => { location.hash = '#workbench'; });
  await expect(page.getByRole('article').filter({ hasText: 'Export orders as CSV' })).toContainText('Waiting for GitHub');
  await picture(page, 'board');
});

test('GitHub wait keeps the sizes of its drawing on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, ticket('waiting'));
  const line = review(page).locator('.ticket-steps');
  const state = line.getByText('Waiting for GitHub', { exact: true });
  const count = line.getByText('5 of 5 met', { exact: true });
  await expectSizes(line.locator('[data-face]').first(), { width: 20, height: 20, radius: 5 });
  await expectSizes(line.locator('li').first(), { gap: 4 });
  await expectSizes(state, { text: 15 });
  await expectSizes(count, { text: 14 });
  await expectGap(state, count, 8);
});

const output = [...Array.from({ length: 30 }, (_, i) => `ok ${i + 1} - row ${i + 1}`), 'not ok 31 - totals include tax', 'expected 12.10, got 10.00', 'Error: Process completed with exit code 1.'].join('\n');
const tests = { name: 'export-csv', url: run, required: true, output, output_truncated: true };
// Scout passed the change, GitHub turned red, and Patch has it again.
function repair(failed: object[] = [tests, { name: 'style', url: run, required: false }]) {
  const { thread, jobs, criteria } = ticket('failed');
  const [build, check] = thread.steps;
  return { criteria,
    thread: { ...thread, status: 'in_progress', state: 'working', step_turn: 'agent', ticket_turn: 'fix', github_check_state: undefined, github_failed: failed.filter(item => 'required' in item && item.required).map(item => (item as typeof tests).name), correction: 1, run_agent: 'Patch',
      review: { latest_id: 'three' },
      steps: [build, { ...check, github_checks: { state: 'failed', correction: 1, failed } }, { ...build, job_id: 'three', state: 'running', round: 2 }] },
    jobs: [...jobs, result({ id: 'three', agent: 'Patch', status: 'running', specification: { repository: 'shop', task: thread.title }, reply: undefined, changes: undefined, pull_request: undefined, verification: undefined })] };
}

for (const width of [1440, 390]) test(`a repair names the check and folds its output at ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await openReview(page, repair());
  const line = review(page).locator('.ticket-steps');
  await expect(line.getByText('Fixing export-csv · Correction 1', { exact: true })).toBeVisible();
  await expect(line.locator('[aria-current=step]')).toContainText('Patch');
  await expect(line.getByRole('link', { name: 'GitHub', exact: true })).toHaveAttribute('href', url);
  await expect(line.getByRole('link', { name: 'GitHub check failed' })).toHaveAttribute('href', run);
  await expect(line).not.toContainText('style');
  // The repair is about GitHub. What Scout verified still stands.
  await expect(review(page).getByText('5 of 5', { exact: true })).toBeVisible();
  const steps = await line.locator('li').all();
  const tops = await Promise.all(steps.map(async step => { const box = (await step.boundingBox())!; return box.y + box.height / 2; }));
  expect(Math.max(...tops) - Math.min(...tops)).toBeLessThanOrEqual(1);
  await expect(line.getByText('expected 12.10')).toHaveCount(0);
  await picture(page, 'repair');
  await page.setViewportSize({ width, height: 900 });
  // The fold opens with the keyboard and starts at the end, where the reason is.
  await line.getByText('Last output').focus();
  await page.keyboard.press('Enter');
  const box = line.getByRole('region', { name: 'Last output of export-csv' });
  await expect(box).toContainText('expected 12.10, got 10.00');
  expect(await box.evaluate(el => el.scrollTop + el.clientHeight >= el.scrollHeight - 1)).toBe(true);
  expect(await line.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  for (const name of ['Approve', 'Send back']) await expect(review(page).getByRole('button', { name, exact: true })).toHaveCount(0);
  await picture(page, 'repair-output');
});

test('a repair of several checks counts them and says why an output is missing', async ({ page }) => {
  await openReview(page, repair([tests, { name: 'build', url: run, required: true, no_output: 'permission' }, { name: 'keys', url: run, required: true, no_output: 'secret' }, { name: 'legacy', url: run, required: true, no_output: 'unavailable' }]));
  const line = review(page).locator('.ticket-steps');
  await expect(line).toContainText('Fixing 4 checks · Correction 1');
  await expect(line.locator('.failed-check')).toHaveText([/^export-csv failedLast output/, 'build failed · Output not allowed', 'keys failed · Output hidden, possible secret', 'legacy failed']);
});

test('after the correction the ticket needs you and names the check', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const data = ticket('failed');
  Object.assign(data.thread.steps[1], { round: 3, github_checks: { state: 'failed', failed: [tests], stuck: 'The new plan did not help. What should the builder try next?' } });
  Object.assign(data.thread, { github_failed: ['export-csv'] });
  await openReview(page, data);
  const line = review(page).locator('.ticket-steps');
  await expect(line.getByText('New plan failed · Correction 2', { exact: true })).toBeVisible();
  await expect(review(page).locator('.decision-review')).toHaveText('New plan failed · Correction 2');
  await expect(line).toContainText('5 of 5 met');
  await expect(line).toContainText('The new plan did not help. What should the builder try next?');
  await expect(line.getByRole('link', { name: 'export-csv failed' })).toBeVisible();
  await expect(line.getByText('Last output')).toBeVisible();
  await expect(line.locator('[aria-current=step]')).toContainText('You');
  await picture(page, 'needs-you');
});

test('a closed pull request and a cancelled check are not repairs', async ({ page }) => {
  const data = ticket('failed');
  data.thread.steps[1] = { ...data.thread.steps[1], github_checks: { state: 'failed', reason: 'closed', failed: [tests] } } as never;
  const mock = await openReview(page, data);
  const line = review(page).locator('.ticket-steps');
  await expect(line).toContainText('Pull request closed');
  const waiting = ticket('waiting');
  waiting.thread.steps[1] = { ...waiting.thread.steps[1], github_checks: { state: 'waiting', failed: [{ name: 'export-csv', url: run, required: true, result: 'cancelled' }] } } as never;
  Object.assign(mock.thread, waiting.thread);
  await expect(line).toContainText('export-csv cancelled', { timeout: 15000 });
  await expect(line).toContainText('Waiting for GitHub');
});

test('an approval on GitHub shows beside a failed check', async ({ page }) => {
  const data = ticket('failed');
  data.thread.steps[1] = { ...data.thread.steps[1], github_checks: { state: 'failed', failed: [{ name: 'deploy', url: run, required: true, result: 'action_required' }, tests] } } as never;
  await openReview(page, data);
  await expect(review(page).locator('.failed-check')).toHaveText(['deploy needs approval on GitHub', /^export-csv failed/]);
});

test('a pull request closed during the wait says so on the ticket and its card', async ({ page }) => {
  const data = ticket('failed');
  data.thread.steps[1] = { ...data.thread.steps[1], github_checks: { state: 'failed', reason: 'closed', failed: [tests] } } as never;
  Object.assign(data.thread, { github_failed: ['export-csv'], github_check_reason: 'closed' });
  const mock = await openReview(page, data);
  await expect(review(page).locator('.ticket-steps')).toContainText('Pull request closed');
  await page.evaluate(() => { location.hash = '#workbench'; });
  await expect(page.getByRole('article').filter({ hasText: 'Export orders as CSV' }).locator('.ticket-reason')).toHaveText('Pull request closed');
  // An older server gives no reason, so the card does not guess one.
  Object.assign(mock.thread, { github_failed: undefined, github_check_reason: undefined });
  await expect(page.getByRole('article').filter({ hasText: 'Export orders as CSV' }).locator('.ticket-reason')).toHaveText('GitHub check failed', { timeout: 15000 });
});

test('Board cards name the repair and the failed check without a button', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const mock = await openReview(page, repair());
  await page.evaluate(() => { location.hash = '#workbench'; });
  const card = page.getByRole('article').filter({ hasText: 'Export orders as CSV' });
  await expect(card.locator('.ticket-reason')).toHaveText('Fixing export-csv · Correction 1');
  await expect(card.getByRole('img', { name: 'A check failed' })).toBeVisible();
  await expect(card.getByRole('button', { name: /fix|check|log|output/i })).toHaveCount(0);
  await picture(page, 'board-repair');
  await page.setViewportSize({ width: 1440, height: 900 });
  Object.assign(mock.thread, ticket('failed').thread, { ticket_turn: undefined, correction: undefined, github_failed: ['export-csv'] });
  await expect(card.locator('.ticket-reason')).toHaveText('export-csv failed', { timeout: 15000 });
  await picture(page, 'board-needs-you');
});
