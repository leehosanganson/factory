import { expect, type Page } from '@playwright/test';
import { Given, openPage, openProject, openSettings, review, sheet, startTicket, Then, When } from './shared.js';

Given('a computer with the folder {string} that Factory does not follow yet', ({ factory }, name: string) => factory.addPlainFolder(name));
When('I set up the folder {string} in the settings', async ({ page }, name: string) => {
  await openSettings(page, 'Code');
  await page.getByRole('link', { name: /^Folder on your server/ }).click();
  await page.getByRole('button', { name: `Set up ${name} to track changes`, exact: true }).click();
  await expect(page.getByRole('heading', { name: `Check ${name} before its first ticket` })).toBeVisible();
});

When('I open a correction after the agent moved from Birch to Alder', ({ page }) => openMovedReview(page));
When('I open an unassigned correction after Birch reported no files', ({ page }) => openMovedReview(page, 'no_files'));
When('I open a correction after Birch regained project access', ({ page }) => openMovedReview(page, 'workspace'));

async function openMovedReview(page: Page, failure?: 'no_files' | 'workspace') {
  const id = 'moved-review';
  const at = new Date().toISOString();
  const thread = { id, mine: true, status: 'in_progress', title: 'Fix the greeting', project: 'site', created_at: at, updated_at: at };
  const run = { created_at: at, updated_at: at, specification: { repository: 'site', task: thread.title } };
  const jobs = [{ ...run, id: 'first', status: 'succeeded', computer: 'Birch', pull_request: { number: 3, url: 'https://github.com/example/site/pull/3', commit: 'a'.repeat(40) } },
    ...(failure ? [{ ...run, id: 'failed', status: 'failed', computer: 'Birch', failure }] : []),
    { ...run, id: 'next', status: 'running', computer: failure === 'workspace' ? 'Birch' : 'Alder' }];
  await page.route('**/ui/api/v1/threads/' + id, route => route.fulfill({ json: { thread, jobs } }));
  await page.route('**/ui/api/v1/threads/' + id + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
}
Then('I see the agent working on {word} with the original pull request', async ({ page }, computer: string) => {
  await expect(page.getByText(`On ${computer}`, { exact: true })).toBeVisible();
  await expect(page.locator('.fresh-start a')).toHaveAttribute('href', 'https://github.com/example/site/pull/3');
  await expect(page.getByRole('button', { name: 'Start afresh' })).toHaveCount(0);
});

When('I open a correction after Birch could not use its ticket folder on a ticket with two projects', async ({ page }) => {
  const id = 'damaged-ticket';
  const at = new Date().toISOString();
  const thread = { id, mine: true, status: 'in_progress', title: 'Keep the map in view', project: 'site', created_at: at, updated_at: at };
  const run = { created_at: at, updated_at: at, specification: { repository: 'site', task: thread.title } };
  const fresh = { job: 'retry', source: 'Birch', destination: 'Birch', revision: 0 };
  let started = false;
  await page.route('**/ui/api/v1/threads/' + id + '/fresh', route => {
    expect(route.request().postDataJSON()).toEqual(fresh);
    started = true;
    return route.fulfill({ status: 204 });
  });
  await page.route('**/ui/api/v1/threads/' + id, route => route.fulfill({ json: { thread: { ...thread, queued: !started }, jobs: [
    { ...run, id: 'earlier', status: 'succeeded', specification: { repository: 'other', task: 'Check the map.' } },
    { ...run, id: 'failed', status: 'failed', failure: 'ticket_identity', computer: 'Birch' },
    { ...run, id: fresh.job, ...(started ? { status: 'running', computer: 'Birch' } : { status: 'queued', fresh }) },
  ] } }));
  await page.route('**/ui/api/v1/threads/' + id + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
});
When('I confirm a fresh start on Birch', async ({ page }) => {
  await page.getByRole('button', { name: 'Start afresh' }).click();
  await expect(page.getByText(/On Birch,.*Changes only on Birch/)).toBeVisible();
  const started = page.waitForResponse(response => response.url().endsWith('/damaged-ticket/fresh') && response.status() === 204);
  await page.getByRole('dialog', { name: 'Start afresh?' }).getByRole('button', { name: 'Start afresh' }).click();
  await started;
});
Then('the correction starts on Birch without another confirmation', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Start afresh' })).toHaveCount(0);
});

When('I open a returned ticket with two corrections waiting for Birch', async ({ page }) => {
  const id = 'moved-ticket';
  const at = new Date().toISOString();
  const thread = { id, mine: true, queued: true, status: 'in_progress', title: 'Keep the map in view', project: 'site', created_at: at, updated_at: at };
  const fresh = { job: 'correction', source: 'Birch', destination: 'Alder', revision: 2 };
  const first = { fresh, id: fresh.job, created_at: at, updated_at: at, status: 'queued', waiting: 'Waiting for files on Birch', specification: { repository: 'site', task: 'Keep it above the list.' } };
  const second = { id: 'later', created_at: at, updated_at: at, status: 'queued', specification: { repository: 'site', task: 'Add a marker.' } };
  await page.route('**/ui/api/v1/threads/' + id, route => route.fulfill({ json: { thread, jobs: [first, second] } }));
  await page.route('**/ui/api/v1/threads/' + id + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(id => { location.hash = '#request/' + id; }, id);
});
Then('I see which files stay on Birch before restarting on Alder', async ({ page }) => {
  await page.getByRole('button', { name: 'Start afresh' }).click();
  await expect(page.getByText(/On Alder,.*Changes only on Birch/)).toBeVisible();
});
When('I cancel the fresh start', ({ page }) => page.getByRole('button', { name: 'Cancel', exact: true }).click());
Then('the ticket is still waiting for Birch', ({ page }) => expect(page.getByText('Waiting for files on Birch')).toBeVisible());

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
async function showUpdate(page: Page, phase: 'updating' | 'checking' | 'behind' | 'failed' | 'ready' | 'current' | 'stopped' | 'skipped', id: string, moved = false) {
  const at = new Date().toISOString();
  const running = phase === 'updating' || phase === 'checking';
  const delivery = moved ? { state: 'refused', reason: 'review_moved', provider: 'github', job_id: id + '-next', at, tries: 1 } : undefined;
  const thread = { id: 'review-correction', title: 'Map labels', project: 'site', delivery, status: running ? 'in_progress' : phase === 'failed' ? 'failed' : 'done', outcome: phase === 'stopped' ? 'stopped' : undefined, created_at: at, updated_at: at };
  const url = 'https://github.com/example/site/pull/3';
  const assets = [{ kind: 'pull_request', number: 3, url, state: 'open', at }];
  const result = { id, status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'site', task: thread.title }, reply: 'Kept both labels.',
    changes: [{ path: 'map.ts', added: 2, deleted: 1 }], verification: { checks: [{ name: 'tests', outcome: 'passed' }] },
    pull_request: { number: 3, url, commit: checkedCommit, can_merge: phase === 'ready' || phase === 'skipped' || phase === 'current' || phase === 'stopped', update: phase === 'behind' || phase === 'failed', review: { state: 'waiting', behind: phase === 'stopped' } } };
  const job = { ...result, delivery, id: id + '-next', agent: 'Pip', status: phase === 'failed' ? 'failed' : 'running', reply: undefined, verification: undefined, changes: undefined, pull_request: undefined,
    steps: [{ code: phase === 'checking' ? 'checking' : 'updating', at }] };
  const jobs = phase === 'current' ? [result, { ...job, status: 'succeeded', reply: 'The ticket already includes the latest project changes.' }]
    : phase === 'stopped' ? [result, { ...job, status: 'canceled', steps: [] }]
    : running || phase === 'failed' ? [result, job] : [result];
  if (phase === 'skipped') {
    const step = { kind: 'build', job_id: 'run-1', builder: 'Pip', checker: '@skip', agent: 'Pip', round: 1, state: 'succeeded' };
    Object.assign(thread, { step_turn: 'nobody', state: 'review', steps: [step, { ...step, kind: 'check', agent: '@skip', job_id: 'check' }], review: { job_id: id, latest_id: id } });
    jobs.unshift({ ...result, id: 'run-1', pull_request: { ...result.pull_request, can_merge: false, commit: 'a'.repeat(40) } });
  }
  await page.route(changePath, route => route.fulfill({ json: { thread, assets, jobs } }));
}
When('I open a published update after skipping Check', async ({ page }) => {
  await showUpdate(page, 'skipped', 'run-2');
  await page.route(changePath + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(() => { location.hash = '#request/review-correction'; });
});
Then('Check is still skipped and I can approve the update', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket.getByRole('list', { name: 'Ticket steps' })).toContainText('Skipped');
  await expect(ticket.getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(ticket.getByRole('button', { name: 'Check again' })).toHaveCount(0);
});
When('I open a stopped correction with overlapping changes', async ({ page }) => {
  await showUpdate(page, 'stopped', 'run-1');
  await page.route(changePath + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(() => { location.hash = '#request/review-correction'; });
});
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
When('the Worker reports the ticket is already current', async ({ page }) => { await showUpdate(page, 'current', 'run-1'); await page.reload(); });
Then('approval still targets the earlier pull request', async ({ page }) => {
  const decision = review(page).getByRole('region', { name: 'Decision' });
  await expect(decision.getByRole('link', { name: 'Review changes, pull request #3' })).toHaveAttribute('href', 'https://github.com/example/site/pull/3');
  await expect(decision.getByRole('button', { name: 'Approve earlier result', exact: true })).toBeVisible();
  await expect(decision.getByRole('button', { name: 'Update', exact: true })).toHaveCount(0);
});
When('the new checks pass', async ({ page }) => { await showUpdate(page, 'ready', 'run-2'); await page.reload(); });
When('the project moves again as I approve', async ({ page }) => {
  await page.route(changePath + '/merge', async route => {
    await showUpdate(page, 'behind', 'run-2');
    await route.fulfill({ status: 409, json: { error: { code: 'behind', message: 'Project changed again.' } } });
  });
  await approve(page);
});

const correctionPath = '**/ui/api/v1/threads/confirm-push';
When('I open a ticket while Factory checks the correction on {string}', ({ page }, host: string) => openCorrection(page, host, false));
When('I open a ticket where {string} denied the description update', ({ page }, host: string) => openCorrection(page, host, true));
async function openCorrection(page: Page, host: string, denied: boolean) {
  const at = new Date().toISOString();
  const thread = { id: 'confirm-push', mine: true, status: 'done', title: 'Fix the greeting', project: 'site', created_at: at, updated_at: at };
  const delivery = { job_id: 'run-2', ...(denied
    ? { state: 'refused', can_retry: true, reason: 'description_permission', message: 'The commit arrived, but the description was not updated. Access was denied. Check permissions.' }
    : { state: 'sending', checking: true }), provider: host.toLowerCase(), tries: 1, at, computer: { online: true } };
  const job = { id: delivery.job_id, created_at: at, updated_at: at, reply: 'Changed the greeting.', specification: { repository: 'site', task: thread.title }, verification: { checks: [{ name: 'tests', outcome: 'passed' }] } };
  const pull_request = { number: 3, url: host === 'GitHub' ? 'https://github.com/example/site/pull/3' : 'https://gitlab.com/example/site/-/merge_requests/3', commit: checkedCommit, review: { state: 'waiting' } };
  if (!denied) await page.route(correctionPath, route => route.fulfill({ json: { thread, jobs: [{ ...job, status: 'succeeded', pull_request }] } }));
  await page.route(correctionPath, route => route.fulfill({ json: { thread: { ...thread, outcome: 'failed', delivery }, jobs: [{ ...job, status: 'failed', delivery }] } }), denied ? {} : { times: 1 });
  await page.route(correctionPath + '/entries**', route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.evaluate(() => { location.hash = '#request/confirm-push'; });
}
Then('I see why the text did not change even though the commit arrived', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket.getByText('The commit arrived, but the description was not updated. Access was denied. Check permissions.').first()).toBeVisible();
  await expect(ticket.getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
  await expect(ticket.getByText(/Checking Git|Ready to review/)).toHaveCount(0);
});
Then('I see {string} being checked without a failure or a decision', async ({ page }, host: string) => {
  const ticket = review(page);
  await expect(ticket.getByText('Checking ' + host, { exact: true })).toBeVisible();
  expect(await ticket.innerText()).not.toMatch(/failed|Needs you|May be on/i);
  await expect(ticket.getByRole('button', { name: /^(Check GitHub|Check GitLab|Try again|Approve)$/ })).toHaveCount(0);
});
When('the service confirms the correction', async ({ page }) => {
  await expect(review(page).getByText('Checking GitHub').or(review(page).getByText('Checking GitLab'))).toHaveCount(0);
});
Then('the correction is ready for review', ({ page }) => expect(review(page).getByText('Ready to review', { exact: true }).first()).toBeVisible());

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

When('I open the code list in Assets', async ({ page }) => {
  await openPage(page, 'Assets');
  await page.getByRole('group', { name: 'Kind', exact: true }).getByRole('button', { name: 'Code', exact: true }).click();
});
Then('the time on {string} matches the time when I open it', async ({ page }, name: string) => {
  const link = page.getByRole('link', { name, exact: true });
  const row = page.getByRole('list', { name: 'Assets' }).getByRole('listitem').filter({ has: link });
  const time = row.locator('time');
  await expect(time).toBeVisible();
  const stamp = await time.getAttribute('datetime');
  await row.getByRole('link').click();
  const opened = page.locator('.project-page .updated-line time');
  await expect(opened).toHaveText(/^Updated /);
  expect(Date.parse((await opened.getAttribute('datetime'))!)).toBe(Date.parse(stamp!));
});
When('I commit a change in {string} while the page stays open', async ({ page, factory }, name: string) => {
  const opened = page.locator('.project-page .updated-line time');
  const before = Date.parse((await opened.getAttribute('datetime'))!);
  await expect.poll(() => Date.now() - before).toBeGreaterThan(1000);
  const stamp = factory.commitCode(name);
  expect(Date.parse(stamp)).toBeGreaterThan(before);
  await opened.evaluate((element, stamp) => element.setAttribute('data-expected', stamp), stamp);
});
Then('I see the new commit time without reloading', async ({ page }) => {
  const opened = page.locator('.project-page .updated-line time[data-expected]');
  const stamp = await opened.getAttribute('data-expected');
  await expect.poll(async () => Date.parse((await opened.getAttribute('datetime'))!), { timeout: 70_000 }).toBe(Date.parse(stamp!));
});
