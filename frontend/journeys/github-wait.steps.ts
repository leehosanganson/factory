import { expect, type Page } from '@playwright/test';
import { review, Then, When } from './shared.js';

const green = new WeakSet<Page>();
const red = new WeakMap<Page, 'repair' | 'needs you'>();
const failed = [{ name: 'export-csv', url: 'https://github.com/example/shop/actions/runs/12', required: true, output: 'not ok 31 - totals include tax\nexpected 12.10, got 10.00\nError: Process completed with exit code 1.' }];
When('I open a ticket that Scout passed while GitHub is still running', async ({ page }) => {
  const id = 'github-wait';
  const at = new Date().toISOString();
  const title = 'Export orders as CSV';
  const commit = 'a'.repeat(40);
  const criteria = [{ id: 'csv', text: 'Totals include tax', revision: 1, checked: false }];
  const step = { builder: 'Patch', checker: 'Scout', state: 'succeeded', round: 1 };
  const report = { answer: 'good', commit, results: [{ id: 'csv', revision: 1, passed: true, proof: 'Verified totals.' }] };
  const job = { status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'shop', task: title } };
  await page.route(`**/ui/api/v1/threads/${id}/entries**`, route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${id}`, route => {
    const ready = green.has(page);
    const thread = { id, title, project: 'shop', mine: true, created_at: at, updated_at: at, step_turn: 'nobody', status: ready ? 'done' : 'in_progress', state: ready ? 'review' : 'working',
      review: { paired: true, send_back: true, take_over: !ready, latest_id: 'two', job_id: ready ? 'one' : undefined },
      steps: [{ ...step, job_id: 'one', agent: 'Patch', kind: 'build' }, { ...step, job_id: 'two', agent: 'Scout', kind: 'check', report, github_checks: { state: ready ? 'passed' : 'waiting' } }] };
    const jobs = [{ ...job, id: 'one', agent: 'Patch', reply: 'Added CSV downloads.', pull_request: { number: 42, url: 'https://github.com/example/shop/pull/42', commit, can_merge: ready, review: { state: 'waiting' } } },
      { ...job, id: 'two', agent: 'Scout', reply: 'Passed' }];
    const now = red.get(page);
    if (now) {
      const [build, check] = thread.steps;
      const repair = { ...build, job_id: 'three', round: 2, state: now === 'repair' ? 'running' : 'succeeded' };
      const steps = [build, { ...check, github_checks: { state: 'failed', correction: 1, failed } }, repair];
      jobs.push({ ...job, id: 'three', agent: 'Patch', status: repair.state, reply: '' });
      if (now === 'repair') Object.assign(thread, { steps, step_turn: 'agent', ticket_turn: 'fix', correction: 1, github_failed: ['export-csv'], review: { latest_id: 'three' } });
      else {
        jobs.push({ ...job, id: 'four', agent: 'Scout', reply: 'Passed' });
        Object.assign(thread, { steps: [...steps, { ...check, job_id: 'four', round: 2, github_checks: { state: 'failed', failed } }], status: 'needs_answer', state: 'needs_you', github_check_state: 'failed', github_failed: ['export-csv'], review: { paired: true, send_back: true, take_over: true, latest_id: 'four' } });
      }
    }
    return route.fulfill({ json: { thread, jobs, criteria } });
  });
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
});
Then('the ticket says Waiting for GitHub and I cannot approve', async ({ page }) => {
  await expect(review(page).locator('.ticket-steps')).toContainText('Waiting for GitHub');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
});
When('GitHub passes the required checks', ({ page }) => { green.add(page); });
Then('the ticket becomes Ready to review without a press', async ({ page }) => {
  await expect(review(page).locator('.ticket-steps')).toContainText('GitHub passed');
  await expect(review(page).getByText('Ready to review', { exact: true }).first()).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
});
When('a required check of GitHub turns red', ({ page }) => { red.set(page, 'repair'); });
Then('Patch fixes that check without a press', async ({ page }) => {
  await expect(review(page).locator('.ticket-steps')).toContainText('Fixing export-csv · Correction 1');
  await expect(review(page).locator('.ticket-steps [aria-current=step]')).toContainText('Patch');
});
Then('I can read the last output of the check', async ({ page }) => {
  await review(page).getByText('Last output').click();
  await expect(review(page).getByRole('region', { name: 'Last output of export-csv' })).toContainText('expected 12.10, got 10.00');
});
When('the check is red again after the correction', ({ page }) => { red.set(page, 'needs you'); });
Then('the ticket needs me and names the check', async ({ page }) => {
  await expect(review(page).locator('.ticket-steps')).toContainText('GitHub check failed · Correction 1');
  await expect(review(page).getByRole('link', { name: 'export-csv failed' })).toBeVisible();
  await expect(review(page).getByText('Needs you', { exact: true }).first()).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
});
