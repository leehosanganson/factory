import { expect, type Page } from '@playwright/test';
import { review, Then, When } from './shared.js';

const missing = { program: 'cmp', environment: 'sandbox' };
const older = { program: 'go', environment: 'host', installed: '1.26.11', minimum: '1.26.12' };
const worker = { id: 'worker-04', name: 'Spruce', online: true, sandboxed: true, running: 0, agents: [], harnesses: [{ name: 'Pi', ready: true }] };
const output = 'sh: line 1: cmp: command not found\nmake: *** [test-changed] Error 127';
const computer = (page: Page) => review(page).getByRole('link', { name: 'Spruce' });
const checks = (page: Page) => page.locator('section').filter({ has: page.getByRole('heading', { name: 'Project checks' }) }).getByRole('listitem');

async function openCheck(page: Page, problem?: typeof missing | typeof older) {
  const at = new Date().toISOString();
  const thread = { id: 'map-review', title: 'Keep the map in view', project: 'Trails', status: 'done', created_at: at, updated_at: at };
  const setup = problem && { ...problem, worker_id: worker.id, worker_name: worker.name };
  const check = { name: 'tests', outcome: 'failed', duration_ms: 2000, setup, output: problem === older ? 'go: go.mod requires go >= 1.26.12 (running go 1.26.11)' : output };
  const job = { id: 'map-run', status: 'succeeded', created_at: at, updated_at: at, specification: { repository: thread.project, task: thread.title },
    reply: 'The map now stays above the list on phones.', agent: 'Pip', verification: { checks: [check] }, changes: [{ path: 'map.ts', added: 2, deleted: 1 }],
    pull_request: { number: 3, url: 'https://github.com/example/trails/pull/3', can_merge: true, review: { state: 'waiting' } } };
  await page.route('**/ui/api/v1/threads/map-review', route => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route('**/ui/api/v1/threads/map-review/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [{ ...worker, project_checks: [missing, older] }] } }));
  await page.evaluate(() => { location.hash = '#request/map-review'; });
}

When('I open a ticket where Spruce confirmed a missing program', ({ page }) => openCheck(page, missing));
When('I open a ticket where Spruce confirmed an older Go', ({ page }) => openCheck(page, older));
When('I open a ticket with an unconfirmed command error', ({ page }) => openCheck(page));
Then('I see one setup problem and the original cmp log', async ({ page }) => {
  await expect(review(page).getByText('1 setup problem', { exact: true })).toBeVisible();
  await expect(review(page).getByText('cmp missing on Spruce')).toBeVisible();
  await expect(review(page).getByRole('region', { name: 'Project tests output' })).toHaveText(output);
});
Then('the check shows both Go versions and links to Spruce', async ({ page }) => {
  await expect(review(page).getByText('Go 1.26.11 on Spruce')).toBeVisible();
  await expect(review(page).getByText('Needs 1.26.12 or later')).toBeVisible();
  await expect(computer(page)).toHaveAttribute('href', '#settings/compute/worker-04');
});
Then('the check still counts as failed with its original log', async ({ page }) => {
  await expect(review(page).getByRole('button', { name: /^1 failed:/ })).toBeVisible();
  await expect(review(page).getByRole('region', { name: 'Project tests output' })).toHaveText(output);
  await expect(computer(page)).toHaveCount(0);
});
When('I follow Spruce from the check', ({ page }) => computer(page).click());
Then('Spruce lists missing cmp in the sandbox and the older Go on the host', async ({ page }) => {
  await expect(page.getByRole('heading', { name: 'Spruce' })).toBeVisible();
  await expect(checks(page)).toHaveText([/cmp.*Sandbox.*Missing/, /Go 1.26.11.*Host.*Needs 1.26.12 or later/]);
});
When('a later check passes with cmp in that sandbox and I reopen Spruce', async ({ page }) => {
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [{ ...worker, project_checks: [older] }] } }));
  await page.reload();
});
Then('only the Go warning remains on Spruce', ({ page }) => expect(checks(page)).toHaveText([/Go 1.26.11.*Needs 1.26.12 or later/]));
When('I return to the original check', async ({ page }) => { await page.goBack(); });
