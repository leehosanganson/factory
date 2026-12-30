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
Then('the check says {string}', ({ page }, words: string) => expect(review(page).locator('button.check-mark').and(page.getByRole('button', { name: new RegExp('^' + words + '(:|$)') }))).toBeVisible());
Then('the check {string} passed', async ({ page }, label: string) => {
  const check = review(page).locator('button.check-mark').filter({ has: page.getByText(label, { exact: true }) });
  await expect(check).toBeVisible();
  await expect(check).toHaveAttribute('data-check', 'passed');
});
Then('the reply {string} explains why checks were skipped without a verdict', async ({ page }, answer: string) => {
  const reply = review(page).locator('[data-kind="result"]').filter({ hasText: answer });
  await expect(reply.getByText(answer, { exact: true })).toBeVisible({ timeout: 45_000 });
  await expect(reply.getByText('No project files changed. Checks skipped.', { exact: true })).toBeVisible();
  await expect(reply.locator('.check-mark')).toHaveCount(0);
  await expect(reply.getByText('No files were changed.', { exact: true })).toHaveCount(0);
});
Then('the Board shows a failed check on {string}', async ({ page }, title: string) => {
  const card = page.locator('article.ticket').filter({ has: page.getByRole('button', { name: title, exact: true }) });
  await expect(card.getByRole('img', { name: 'A check failed' })).toBeVisible();
});
