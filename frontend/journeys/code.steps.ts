import { expect, type Page } from '@playwright/test';
import { Given, openProject, openSettings, review, sheet, startTicket, Then, When } from './shared.js';

Given('a computer with the folder {string} that Factory does not follow yet', ({ factory }, name: string) => factory.addPlainFolder(name));
When('I set up the folder {string} in the settings', async ({ page }, name: string) => {
  await openSettings(page, 'Code');
  await page.getByRole('link', { name: /^Folder on your server/ }).click();
  await page.getByRole('button', { name: `Set up ${name} to track changes`, exact: true }).click();
  await expect(page.getByRole('heading', { name: `Check ${name} before its first ticket` })).toBeVisible();
});

// Stand in for the published result, without a live hosting account.
const checkedCommit = 'c123456' + '0'.repeat(33);
When('I open a ticket with a GitHub correction to review', ({ page }) => openReview(page, false));
When('I open a ticket where no tests matched', ({ page }) => openReview(page, true));
Then('Factory asks me to confirm approval', ({ page }) => expect(page.getByRole('button', { name: 'Approve anyway' })).toBeVisible());

async function openReview(page: Page, skipped: boolean) {
  const id = 'review-correction';
  const at = new Date().toISOString();
  const thread = { id, status: 'done', title: 'Fix the greeting', project: 'site', created_at: at, updated_at: at };
  const run = (n: number) => ({ id: 'run-' + n, status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'site', task: thread.title },
    reply: `Greeting ${n}`, changes: [{ path: skipped ? 'README.md' : 'main.go', added: 1, deleted: 0 }],
    verification: { checks: [skipped ? { name: 'tests', outcome: 'not_completed', detail: 'Check skipped.' } : { name: 'tests', outcome: 'passed' }] },
    pull_request: { number: 3, url: 'https://github.com/example/site/pull/3', commit: String(n).repeat(40), can_merge: true, review: { state: 'waiting' } } });
  const jobs = [run(1)];
  await page.route('**/ui/api/v1/threads/' + id, route => route.fulfill({ json: { thread, jobs } }));
  await page.route('**/ui/api/v1/threads/' + id + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.route('**/ui/api/v1/threads/' + id + '/comments', route => {
    jobs[jobs.length - 1].pull_request.can_merge = false;
    const next = run(jobs.length + 1);
    jobs.push(next);
    return route.fulfill({ json: { entry: {}, started_job_id: next.id } });
  });
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
}
Then('I can review PR number 3 before approving', async ({ page }) => {
  const link = review(page).locator('.ticket-choice a[href="https://github.com/example/site/pull/3"]');
  await expect(link).toHaveText('Review PR #3');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
});

const changePath = '**/ui/api/v1/threads/review-correction';
const changed = (page: Page) => review(page).getByRole('region', { name: 'Changed' });
async function showUpdate(page: Page, phase: 'conflict' | 'updating' | 'checking' | 'behind' | 'failed' | 'ready', id: string, moved = false) {
  const at = new Date().toISOString();
  const running = phase === 'updating' || phase === 'conflict' || phase === 'checking';
  const delivery = moved ? { state: 'refused', reason: 'review_moved', provider: 'github', job_id: id + '-next', at, tries: 1 } : undefined;
  const thread = { id: 'review-correction', title: 'Map labels', project: 'site', delivery, status: running ? 'in_progress' : phase === 'failed' ? 'failed' : 'done', created_at: at, updated_at: at };
  const url = 'https://github.com/example/site/pull/3';
  const assets = [{ kind: 'pull_request', number: 3, url, state: 'open', at }];
  const result = { id, status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'site', task: thread.title }, reply: 'Kept both labels.',
    changes: [{ path: 'map.ts', added: 2, deleted: 1 }], verification: { checks: [{ name: 'tests', outcome: 'passed' }] },
    pull_request: { number: 3, url, commit: checkedCommit, can_merge: phase === 'ready', update: phase === 'behind' || phase === 'failed', review: { state: 'waiting' } } };
  const job = { ...result, delivery, id: id + '-next', agent: 'Pip', status: phase === 'failed' ? 'failed' : 'running', reply: undefined, verification: undefined, changes: undefined, pull_request: undefined,
    steps: [{ code: phase === 'checking' ? 'checking' : 'updating', conflict: phase === 'conflict' ? 'map.ts' : undefined, at }] };
  await page.route(changePath, route => route.fulfill({ json: { thread, assets, jobs: running || phase === 'failed' ? [result, job] : [result] } }));
}
When('the project changes the same file', async ({ page }) => {
  await page.route(changePath + '/comments', async route => {
    await showUpdate(page, 'conflict', 'run-1');
    await route.fulfill({ json: { entry: {}, started_job_id: 'run-1-next' } });
  });
});
Then('Changed says Pip is resolving a conflict in map.ts', ({ page }) => expect(changed(page)).toContainText('Pip is resolving a conflict in map.ts'));
When('the agent keeps both labels', async ({ page }) => { await showUpdate(page, 'ready', 'run-2'); await page.reload(); });
Then('the conflict notice is gone', ({ page }) => expect(changed(page)).not.toContainText('conflict'));
When('I open a review that needs the latest project files', async ({ page }) => {
  await showUpdate(page, 'behind', 'run-1');
  await page.route(changePath + '/jobs', async route => {
    await showUpdate(page, 'updating', 'run-1');
    await route.fulfill({ json: { job: { id: 'run-2' } } });
  });
  await page.route(changePath + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(() => { location.hash = '#request/review-correction'; });
});
Then('I can update instead of approving', async ({ page }) => {
  await expect(review(page).getByRole('button', { name: 'Update', exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
});
When('I choose Update on the ticket', async ({ page }) => { await review(page).getByRole('button', { name: 'Update', exact: true }).click(); });
Then('Changed says {word} instead of offering approval', async ({ page }, status: string) => {
  await expect(changed(page)).toContainText(status);
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
});
When('the project checks start again', async ({ page }) => { await showUpdate(page, 'checking', 'run-1'); await page.reload(); });
When('the update fails a required check', async ({ page }) => { await showUpdate(page, 'failed', 'run-1'); await page.reload(); });
When('the project moves during publication', async ({ page }) => { await showUpdate(page, 'failed', 'run-1', true); await page.reload(); });
When('the new checks pass', async ({ page }) => { await showUpdate(page, 'ready', 'run-2'); await page.reload(); });
When('the project moves again as I approve', async ({ page }) => {
  await page.route(changePath + '/merge', async route => {
    await showUpdate(page, 'behind', 'run-2');
    await route.fulfill({ status: 409, json: { error: { code: 'behind', message: 'Project changed again.' } } });
  });
  await approve(page);
});

When('I open a ticket where the pull request changed after the checks', async ({ page }) => {
  const id = 'changed-pull';
  const at = new Date().toISOString();
  const thread = { id, status: 'done', title: 'Fix the greeting', project: 'site', created_at: at, updated_at: at };
  const pull_request = { number: 3, url: 'https://github.com/example/site/pull/3', commit: checkedCommit, head: 'd987654' + '0'.repeat(33), review: { state: 'waiting' } };
  const job = { id: 'run-1', created_at: at, updated_at: at, status: 'succeeded', specification: { repository: 'site', task: thread.title }, pull_request,
    changes: [{ path: 'main.go', added: 1, deleted: 0 }], verification: { checks: [{ name: 'tests', outcome: 'passed' }] } };
  await page.route('**/ui/api/v1/threads/' + id, route => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route('**/ui/api/v1/threads/' + id + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
});
When('I open the checks for this run', ({ page }) => review(page).getByRole('button', { name: /Project tests passed/ }).click());
Then('I can open the commit Factory checked', ({ page }) => expect(review(page).getByRole('link', { name: 'Factory checks: c123456' })).toHaveAttribute('href', 'https://github.com/example/site/commit/' + checkedCommit));
Then('I see the current commit instead of Approve', async ({ page }) => {
  await expect(review(page).getByText(/Pull request now at d987654/)).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
});

const approve = (page: Page) => review(page).getByRole('button', { name: 'Approve', exact: true }).click();
const isIn = (page: Page, project: string) => expect(review(page).getByRole('img', { name: `The changes are now in “${project}”.` })).toBeVisible();

Then('the change is in {string}', ({ page }, project: string) => isIn(page, project));
Then('the change is a separate copy for {string}', ({ page }, project: string) => expect(review(page).getByRole('img', { name: new RegExp(`(separate copy for|kept apart from) “${project}”`) })).toBeVisible());
Given('an approved change in {string}', async ({ page }, project: string) => {
  await openProject(page, project);
  await startTicket(page);
  await sheet(page, 'New ticket').getByLabel('Ticket title', { exact: true }).fill('Write three ideas');
  await sheet(page, 'New ticket').getByRole('button', { name: 'Start now', exact: true }).click();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible({ timeout: 45_000 });
  await approve(page);
  await isIn(page, project);
});
Then('the note {string} in the folder {string} says {string}', ({ factory }, note: string, folder: string, words: string) => expect(factory.fileOnComputer(folder, `${note}.md`)).toContain(words));
Then(/^the folder "([^"]*)" has no note "([^"]*)" (?:yet|any more)$/, ({ factory }, folder: string, note: string) => expect.poll(() => factory.fileOnComputer(folder, `${note}.md`)).toBe(''));
Then('the check says {string}', ({ page }, words: string) => expect(review(page).getByRole('button', { name: new RegExp(words) })).toBeVisible());
