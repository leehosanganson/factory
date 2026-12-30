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
