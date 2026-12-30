import { expect, type Page } from '@playwright/test';
import { review, Then, When } from './shared.js';

const id = 'map-ticket';
const commit = 'a'.repeat(40);
const url = (number: number) => `https://github.com/example/site/pull/${number}`;

async function publishResult(page: Page, stage: 'open' | 'merged' | 'changed' | 'pending' | 'both') {
  const at = new Date(Date.now() - 300_000).toISOString();
  const completed = stage === 'merged' || stage === 'both';
  const finished = completed ? new Date().toISOString() : undefined;
  const thread = { id, status: 'done', title: 'Keep the map in view', project: 'site', created_at: at, updated_at: finished ?? at, completed_at: finished };
  const pull_request = { number: 3, url: url(3), commit, head: stage === 'changed' ? 'b'.repeat(40) : commit,
    review: stage === 'open' ? { state: 'waiting' } : { state: 'merged', by: 'fern', at }, can_merge: stage === 'open',
    merge_blocked: stage === 'changed' || stage === 'pending' ? stage : undefined };
  const job = { id: 'map-run', status: 'succeeded', created_at: at, updated_at: at, agent: 'Pip', reply: 'The map now stays beside the trail list.',
    specification: { repository: 'site', task: thread.title }, changes: [{ path: 'map.go', added: 1, deleted: 0 }], pull_request,
    verification: { checks: [{ name: 'tests', outcome: 'passed' }] } };
  const assets = [{ kind: 'pull_request', number: 3, url: url(3), state: pull_request.review.state, at }];
  if (stage === 'pending' || stage === 'both') assets.push({ kind: 'pull_request', number: 4, url: url(4), state: completed ? 'merged' : 'waiting', at });
  await page.route(`**/ui/api/v1/threads/${id}`, route => route.fulfill({ json: { thread, jobs: [job], assets } }));
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: [thread] } }));
}

async function openMap(page: Page, stage: 'open' | 'pending') {
  await publishResult(page, stage);
  await page.route(`**/ui/api/v1/threads/${id}/entries**`, route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
  await expect(review(page).getByText('Ready to review', { exact: true }).first()).toBeVisible();
}

const comment = (page: Page) => review(page).getByPlaceholder('Add a comment');
const request = (page: Page, number: number) => review(page).getByRole('region', { name: 'Changed' }).getByRole('link', { name: new RegExp(`Pull request #${number}`) });

When('I open the map ticket for review', async ({ page }) => {
  await openMap(page, 'open');
  await expect(request(page, 3)).toContainText('Open');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
});
When('I leave the comment {string} unsent', ({ page }, text: string) => comment(page).fill(text));
When('Fern merges the reviewed change on GitHub', ({ page }) => publishResult(page, 'merged'));
When('Fern merges a later version on GitHub', ({ page }) => publishResult(page, 'changed'));
Then('I see who merged the change and when instead of Approve', async ({ page }) => {
  await expect(request(page, 3)).toContainText('Merged');
  await expect(request(page, 3)).toHaveAttribute('href', url(3));
  await expect(review(page).getByText(/Merged by @fern/)).toContainText('5m ago');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
});
Then('the open ticket says it was updated just now', async ({ page }) => {
  await expect(review(page).getByText('Updated just now', { exact: true })).toBeVisible();
});
Then('my unsent comment still says {string}', async ({ page }, text: string) => {
  await expect(comment(page)).toHaveValue(text);
  await expect(review(page).getByRole('button', { name: 'Comment', exact: true })).toBeEnabled();
});
Then('the ticket explains why I must review the later commits', async ({ page }) => {
  await expect(review(page).getByText('More commits after Pip’s checks.')).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
});
Then('I can still close the ticket myself', async ({ page }) => {
  await review(page).getByRole('button', { name: 'More actions', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Close ticket', exact: true })).toBeVisible();
});
When('I open the map ticket with one of two changes merged', ({ page }) => openMap(page, 'pending'));
Then('I see one merged pull request and one open pull request', async ({ page }) => {
  await expect(request(page, 3)).toContainText('Merged');
  await expect(request(page, 4)).toContainText('Open');
  await expect(review(page).getByText('Not all pull requests have merged yet.')).toBeVisible();
});
When('Fern merges the other reviewed change on GitHub', ({ page }) => publishResult(page, 'both'));
Then('both pull requests say Merged', async ({ page }) => {
  for (const number of [3, 4]) await expect(request(page, number)).toContainText('Merged');
});
When('I return to Factory in a fresh view', async ({ page }) => {
  await page.goto(new URL('/ui', page.url()).href);
});
