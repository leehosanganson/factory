import { expect, type Page } from '@playwright/test';
import { review, Then, When } from './shared.js';

const green = new WeakSet<Page>();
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
