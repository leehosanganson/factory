import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Exercise the decision block with mocked threads and real sign-in.
const created = '2026-01-01T12:00:00Z';
const threadID = 'finished-order-thread';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
const firstPage = '**/ui/api/v1/threads?limit=50';
const detailPage = `**/ui/api/v1/threads/${threadID}`;

type Job = Record<string, unknown>;
type Role = 'submitter' | 'operator';

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// openThread mocks one request with the given jobs and opens it from the board. The goals list is mocked so the
// request page does not show a load error; the operator's GitHub and project-link reads are mocked too.
async function openThread(page: Page, fixture: Runtime, jobs: Job[], status = 'done', role: Role = 'submitter', extra: Record<string, unknown> = {}) {
  const thread = { id: threadID, title: 'Fix the footer', status, created_at: created, updated_at: created, ...extra };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(detailPage, (route) => route.fulfill({ json: { thread, jobs } }));
  await page.route('**/ui/api/v1/goals**', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback());
  if (role === 'operator') {
    await page.route('**/ui/api/v1/github', (route) => route.fulfill({ json: { available: true, connected: false, projects: [] } }));
    await page.route('**/ui/api/v1/git/projects', (route) => route.fulfill({ json: { available: true, projects: [] } }));
  }
  await page.goto(fixture.url);
  const token = page.getByLabel('Access token', { exact: true });
  const requests = page.getByRole('heading', { name: 'Board', exact: true });
  await expect(token.or(requests)).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(role === 'operator' ? fixture.token : fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

for (const [failure, reason, next] of [
  ['no_changes', 'The agent finished without changing any files, so there is no pull request.', 'Add details in a comment and send it back.'],
  ['timeout', 'The run reached its time limit.', ''],
  ['unknown', 'Factory does not know why this run failed.', 'The admin can find more in the log of Factory’s helper on the server.'],
]) {
  test(`failed run: owner sees ${failure} on the card and in the ticket`, async ({ page }) => {
    const reply = 'The links already work.';
    const entry = { id: 'links:result', job_id: 'links', kind: 'result', body: reply, author_kind: 'agent', created_at: created };
    await page.route(detailPage + '/entries?*', route => route.fulfill({ json: { entries: [entry], has_more: false } }));
    await openThread(page, await runtime(), [attempt('links', { status: 'failed', changes: [], reply })], 'done', 'submitter', { outcome: 'failed', failure, failure_reason: reason });
    await expect(page.locator('.decision-block .outcome-sentence')).toHaveText(reason);
    await expect(page.locator('.thread-job .check-next')).toHaveText(next ? [next] : []);
    await expect(page.getByRole('button', { name: 'Start again', exact: true })).toHaveCount(failure === 'no_changes' ? 0 : 1);
    const result = page.locator('[data-kind=result]');
    await expect(result).toContainText('Reply from a failed run');
    await expect(result).toContainText(reply);
    await page.keyboard.press('Escape');
    await expect(page.locator('article:has([data-thread-id="finished-order-thread"]) .ticket-reason')).toHaveText(reason);
  });
}

test('a failed run with a reason states each check once', async ({ page }) => {
  const fixture = await runtime();
  const limitations = ['Agent-reported completion is not an independent correctness verdict.'];
  const reason = 'A check failed.';
  await openThread(page, fixture, [attempt('checks', { status: 'failed', changes: [], failure_reason: reason, verification: { checks: [{ name: 'tests', outcome: 'failed' }], limitations } })], 'done', 'submitter', { outcome: 'failed', failure: 'checks', failure_reason: reason });
  await expect(page.locator('.decision-block .outcome-sentence')).toHaveText(reason);
  const job = page.locator('.thread-job');
  await expect(job).toContainText('Project tests failed.');
  await expect(job.locator('.check-mark')).toHaveText('1 failed');
  const empty = await page.context().newPage();
  const none = 'The agent finished without changing any files, so there is no pull request.';
  await openThread(empty, fixture, [attempt('none', { status: 'failed', changes: [], failure_reason: none, verification: { checks: [], limitations } })], 'done', 'submitter', { outcome: 'failed', failure: 'no_changes', failure_reason: none });
  await expect(empty.locator('.decision-block .outcome-sentence')).toHaveText(none);
  const admin = await page.context().newPage();
  await admin.context().clearCookies();
  await openThread(admin, fixture, [attempt('none', { status: 'failed', changes: [], failure_reason: none })], 'done', 'operator', { outcome: 'failed', failure: 'no_changes', failure_reason: none });
  await expect(admin.locator('.thread-job .check-next')).toHaveText('Add details in a comment and send it back, or close the ticket.');
  await expect(empty.locator('.thread-job .check-mark')).toHaveCount(0);
});

const passedCheck = { checks: [{ name: 'check-01', outcome: 'passed' }] };

const attempt = (id: string, extra: Record<string, unknown>): Job => ({
  id, created_at: created, updated_at: created, changes, specification: { repository: 'site', task: 'Fix the footer' }, ...extra,
});

test('the owner sees delivered and waiting notes but no delivery label for the task', async ({ page }) => {
  const note = { kind: 'comment', author_kind: 'person', author: 'May', created_at: created };
  const entries = [
    { ...note, id: '1', body: 'Keep this.', delivery: 'delivered', delivered_job_id: 'job' },
    { ...note, id: '2', body: 'Change it.', delivery: 'none', job_id: 'job' },
    { ...note, id: '3', body: 'One more thing.', delivery: 'next_run' },
  ];
  await page.route(detailPage + '/entries?*', route => route.fulfill({ json: { entries, has_more: false } }));
  await openThread(page, await runtime(), [attempt('job', { status: 'running' })], 'in_progress', 'submitter', { agent: 'pi', owner_mine: true });
  // Each is a mark beside the note's time, with its words as the name.
  const marks = page.locator('.delivery-mark');
  await expect(marks).toHaveCount(2);
  await expect(marks.last()).toHaveAccessibleName('Seen by the agent');
  await expect(marks.first()).toHaveAccessibleName('The agent will see this on its next run');
  await expect(page.locator('.discussion-delivery')).toHaveCount(0);
});

// top returns where a visible element sits on the page, so the test reads the layout the owner sees top-down.
async function top(locator: Locator): Promise<number> {
  const box = await locator.boundingBox();
  if (!box) throw new Error('element is not laid out');
  return box.y;
}

test('a finished request puts the comment box before the reply, preview, download and details', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('finished-once', {
    status: 'succeeded',
    download: true,
    reply: 'Updated the footer links.',
    verification: passedCheck,
  })]);
  const result = page.locator('.thread-result');
  await expect(result.locator('.status')).toHaveText('Ready to review');
  const decision = result.locator('.decision-block');
  await expect(decision.locator('.outcome-sentence')).toHaveCount(0);
  const download = decision.getByRole('link', { name: 'Download the changed files (.zip)' });
  await expect(download).toHaveAttribute('href', '/ui/api/v1/jobs/finished-once/download');
  const asked = result.locator('.submitted-specification');
  await expect(asked.locator('summary')).toHaveText('Instructions');
  await expect(asked.locator('.specification-text')).toBeHidden();
  const details = result.locator('.request-details');
  await expect(decision.locator('.check-mark')).toHaveText('Project check 1');
  await expect(decision.locator('.file-total')).toHaveText('1 file');
  const run = result.locator('.ticket-discussion [data-kind=result]');
  await expect(run.locator('.discussion-byline')).toHaveCount(1);
  const order = [result.locator('.comment-composer'), run.locator('.task-reply'), run.locator('.html-preview-row'), download, details];
  for (const item of order) await expect(item).toBeVisible();
  // Each part starts at or below the end of the one before it.
  for (let i = 1; i < order.length; i++) {
    const above = (await order[i - 1].boundingBox())!;
    expect(await top(order[i])).toBeGreaterThanOrEqual(above.y + above.height - 1);
  }
  expect(await details.evaluate(el => el.nextElementSibling)).toBeNull();
  await details.locator('> summary').click();
  await asked.locator('summary').click();
  await expect(asked.locator('.specification-text')).toHaveText('Fix the footer');
});

test('a download without a change list leaves no empty heading', async ({ page }) => {
  await openThread(page, await runtime(), [attempt('zip-only', { status: 'succeeded', download: true, changes: [] })]);
  await expect(page.locator('.decision-block .download-link')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'What changed' })).toHaveCount(0);
});

test('Download stands out from Send back in light and dark themes', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('colors', { status: 'succeeded', download: true, reply: 'Done.', verification: passedCheck, changes: [{ path: 'footer.css', added: 1, deleted: 1 }] })]);
  const download = page.getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  const send = page.getByRole('button', { name: 'Send back', exact: true });
  const paint = (locator: Locator) => locator.evaluate((element) => {
    const style = getComputedStyle(element);
    return { color: style.color, background: style.backgroundColor };
  });
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    const main = await paint(download);
    expect(main.background).not.toBe((await paint(send)).background);
    expect(main.background, `${scheme} label contrast`).not.toBe(main.color);
  }
  await page.emulateMedia({ colorScheme: 'light' });
});

test('a single finished attempt shows its status only once, in the request status line', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('single', { status: 'succeeded', download: true, reply: 'Done.', verification: passedCheck })]);
  await expect(page.locator('.thread-job')).toHaveCount(1);
  await expect(page.locator('.thread-job .status')).toHaveCount(0);
  await expect(page.locator('.thread-result .status')).toHaveCount(1);
  await expect(page.locator('.thread-result .status')).toHaveText('Ready to review');
});

test('failure shows its safe reason and stopped work offers a restart', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('failed-once', { status: 'failed', reply: 'The build broke.' })], 'need_attention', 'submitter', { failure_reason: 'The check failed.' });
  await expect(page.locator('.thread-result .status')).toHaveText('Run failed');
  await expect(page.locator('.decision-block .outcome-sentence')).toHaveText('The check failed.');
  await expect(page.locator('.decision-block').getByRole('button', { name: 'Start again' })).toBeVisible();
  await expect(page.locator('[data-kind=result]')).toContainText('The build broke.');
  await expect(page.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
  const canceled = await page.context().newPage();
  await openThread(canceled, fixture, [attempt('canceled-once', { status: 'canceled', reply: 'Stopped by the owner.' })], 'need_attention');
  await expect(canceled.locator('.thread-result .status')).toHaveText('Stopped');
  await expect(canceled.locator('.decision-block .outcome-sentence')).toHaveCount(0);
  await expect(canceled.locator('.decision-block').getByRole('button', { name: 'Start again' })).toBeVisible();
});

// A failed Job's evidence is what the Worker records: the agent-not-verdict limitation and any check it could not finish.
const failedEvidence = { checks: [{ name: 'check-01', outcome: 'not_completed' }], limitations: ['Agent-reported completion is not an independent correctness verdict.'] };

test('a failed request says it was not finished or checked and gives one next step', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('failed-evidence', { status: 'failed', reply: 'The build broke.', verification: failedEvidence })], 'need_attention');
  const job = page.locator('.thread-job');
  await expect(job.locator('.check-mark')).toHaveText('Project check 1 did not finish');
  await expect(job.locator('.check-results')).toContainText('Project check 1 did not finish');
  await expect(job).not.toContainText('The agent says it finished');
  await expect(job.locator('.check-next')).toHaveCount(0);
  await expect(job.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
});

test('a failed request whose check ran and failed does not also say it was not checked', async ({ page }) => {
  const fixture = await runtime();
  const evidence = { checks: [{ name: 'unit-tests', outcome: 'failed' }], limitations: ['Agent-reported completion is not an independent correctness verdict.'] };
  await openThread(page, fixture, [attempt('failed-check', { status: 'failed', reply: 'The tests broke.', verification: evidence })], 'need_attention');
  const job = page.locator('.thread-job');
  await expect(job.locator('.check-mark')).toHaveText('1 failed');
  await expect(job).not.toContainText(/not checked/i);
  await expect(job).toContainText('unit-tests failed');
  await expect(job.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
});

// A sandboxed Worker records this limitation when its sandbox or model gateway, not the agent, failed the job.
test('a failed request says when the sandbox, not the agent, caused the failure', async ({ page }) => {
  const fixture = await runtime();
  const evidence = { checks: [], limitations: ['Agent-reported completion is not an independent correctness verdict.', 'The sandbox or model gateway on the Worker failed, not the agent.'] };
  await openThread(page, fixture, [attempt('sandbox-down', { status: 'failed', verification: evidence })], 'need_attention');
  const job = page.locator('.thread-job');
  await expect(job.locator('.check-mark')).toHaveText('Not checked');
  await expect(job).toContainText('The agent did not cause this. The sandbox Factory runs agents in, or its link to the AI service, was not working.');
  await expect(job).not.toContainText('The sandbox or model gateway on the Worker failed');
  await expect(job.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
});

test('a failed request without recorded evidence still gives the next step, and a stopped one says it was stopped', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('failed-bare', { status: 'failed' })], 'need_attention');
  await expect(page.locator('.thread-job .check-next')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
  const stopped = await page.context().newPage();
  await openThread(stopped, fixture, [attempt('canceled-evidence', { status: 'canceled', verification: { checks: [{ name: 'tests', outcome: 'canceled' }], limitations: ['Agent-reported completion is not an independent correctness verdict.'] } })], 'need_attention');
  await expect(stopped.locator('.thread-job .check-mark')).toHaveText('Project tests were canceled');
  await expect(stopped.locator('.thread-job .check-next')).toHaveCount(0);
  await expect(stopped.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
});

test('only the latest failed attempt gets a next step, and a closed request points to a new request', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [
    attempt('failed-first', { status: 'failed', failure_reason: 'The run reached its time limit.', verification: failedEvidence }),
    attempt('failed-second', { status: 'failed', verification: failedEvidence }),
  ], 'need_attention');
  await page.locator('.request-details > summary').click();
  await page.getByText('Earlier attempts', { exact: true }).click();
  await expect(page.locator('.thread-job').last()).toContainText('The run reached its time limit.');
  await expect(page.locator('.thread-job').last().locator('.check-next')).toHaveCount(0);
  await expect(page.locator('.thread-job').last().getByRole('button', { name: 'Start again', exact: true })).toHaveCount(0);
  await expect(page.locator('.thread-job').first().getByRole('button', { name: 'Start again', exact: true })).toHaveCount(1);
  const closed = await page.context().newPage();
  await openThread(closed, fixture, [attempt('failed-closed', { status: 'failed', verification: failedEvidence })], 'need_attention', 'submitter', { completed_at: created });
  await expect(closed.locator('.thread-job .check-next')).toHaveText('This ticket is closed, so start a new ticket to try again.');
  await expect(closed.getByRole('button', { name: 'Start again', exact: true })).toHaveCount(0);
});

// Start again sends the stopped attempt's own task through the same follow-up call as Send back.
for (const [status, label] of [['failed', 'failed'], ['canceled', 'stopped']] as const) {
  test(`Start again on a ${label} request sends the same task again as a follow-up`, async ({ page }) => {
    const fixture = await runtime();
    await openThread(page, fixture, [attempt(`start-again-${status}`, { status, reply: 'Partway through.', verification: failedEvidence })], 'need_attention');
    const bodies: unknown[] = [];
    let release!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, async (route) => {
      bodies.push(route.request().postDataJSON());
      await gate;
      await route.fulfill({ json: { job: { id: `start-again-${status}-next` }, replayed: false } });
    });
    const followUp = page.getByPlaceholder(status === 'failed' ? 'Send back to the agent' : 'Add a comment');
    await followUp.fill('My own draft stays put');
    const button = page.getByRole('button', { name: 'Start again', exact: true });
    await button.click();
    await expect(button).toBeDisabled();
    release();
    await expect(page.getByText('Follow-up sent.', { exact: true })).toBeVisible();
    expect(bodies).toEqual([{ repository: 'site', task: 'Fix the footer' }]);
    await expect(followUp).toHaveValue('My own draft stays put');
    await expect(page.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
  });
}

test('Start again on a failed follow-up repeats that follow-up, not the first request', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [
    attempt('repeat-first', { status: 'succeeded', verification: passedCheck }),
    attempt('repeat-second', { status: 'failed', specification: { repository: 'site', task: 'Also fix the header' } }),
  ], 'need_attention');
  let body: unknown;
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, (route) => {
    body = route.request().postDataJSON();
    return route.fulfill({ json: { job: { id: 'repeat-third' }, replayed: false } });
  });
  await page.getByRole('button', { name: 'Start again', exact: true }).click();
  await expect(page.getByText('Follow-up sent.', { exact: true })).toBeVisible();
  expect(body).toEqual({ repository: 'site', task: 'Also fix the header' });
});

test('Start again says plainly when the request could not be sent, and can be tried again', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('start-again-error', { status: 'failed' })], 'need_attention');
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, (route) => route.fulfill({ status: 503, json: { error: { code: 'queue_full', message: 'Factory is busy right now.' } } }));
  const button = page.getByRole('button', { name: 'Start again', exact: true });
  await button.click();
  await expect(page.locator('.start-again [data-message="error"]')).toHaveText('Factory could not send the ticket again. Try again, or use Send back.');
  await expect(button).toBeEnabled();
});

test('a multi-attempt request still shows each attempt status', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [
    attempt('first-attempt', { status: 'succeeded', download: true, reply: 'First pass.', verification: passedCheck }),
    attempt('second-attempt', { status: 'failed', reply: 'Second pass did not finish.' }),
  ], 'need_attention');
  const jobs = page.locator('.thread-job');
  await expect(jobs).toHaveCount(2);
  await expect(page.locator('.request-context .status')).toHaveText('Run failed');
  const replies = page.locator('[data-kind=result]');
  await expect(replies).toHaveText([/Second pass did not finish./, /First pass./]);
  await expect(replies.first()).toBeVisible();
  await expect(replies.last()).toBeVisible();
  await expect(replies.locator('.discussion-byline')).toHaveCount(2);
  await expect(jobs.last()).toBeHidden();
  await page.locator('.request-details > summary').click();
  await page.getByText('Earlier attempts', { exact: true }).click();
  await expect(jobs.last()).not.toContainText('First pass.');
  await expect(jobs.last().locator('.status')).toHaveText('Done');
  await expect(jobs.last()).toBeVisible();
});

// The screenshot spec is opt-in so normal runs write no files. Set FINISHED_REQUEST_SHOT_DIR to a directory to write them.
const screenshotDir = process.env.FINISHED_REQUEST_SHOT_DIR;

// shot captures the whole request review, including Send back and Close ticket, at phone and desktop widths in light and dark colors.
async function shot(page: Page, name: string) {
  if (!screenshotDir) throw new Error('FINISHED_REQUEST_SHOT_DIR is not set');
  await mkdir(screenshotDir, { recursive: true });
  const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  for (const [label, viewport] of [['1280', { width: 1280, height: 900 }], ['390', { width: 390, height: 844 }]] as const) {
    await page.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await review.screenshot({ path: join(screenshotDir, `${name}-${label}-${scheme}.png`) });
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: 1280, height: 900 });
}

test('screenshots of a finished request without GitHub and a failed request', async ({ page }) => {
  test.skip(!screenshotDir, 'set FINISHED_REQUEST_SHOT_DIR to write the finished-request screenshots');
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('shot-finished', { status: 'succeeded', download: true, reply: 'Updated the footer links.', verification: passedCheck })], 'done', 'operator');
  await shot(page, 'finished-no-github');
  const second = await page.context().newPage();
  await openThread(second, fixture, [attempt('shot-failed', { status: 'failed', reply: 'The build broke.', verification: failedEvidence })], 'need_attention', 'operator');
  await shot(second, 'failed');
});

// A website owner without GitHub gets plain steps for putting the zip on the live site; other projects do not.
test('a finished website change offers steps to put it on the website, and other projects do not', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('website-steps', { status: 'succeeded', download: true, reply: 'Updated the footer links.', verification: { checks: [{ name: 'website', outcome: 'passed' }] } })]);
  const result = page.locator('.thread-result');
  const download = result.getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  const toggle = result.getByText('How to put this on your website', { exact: true });
  await expect(toggle).toBeVisible();
  expect(await top(toggle)).toBeLessThan(await top(download));
  expect((await toggle.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  const steps = result.locator('.website-steps li');
  await expect(steps.first()).toBeHidden();
  await toggle.click();
  await expect(steps).toHaveText([
    'Download the changed files and open the zip.',
    "Open your web host's file manager, or the app you use to upload your site.",
    "Upload each file from the zip's files folder to the same place on your site. It replaces the old file.",
    'If READ-ME.txt in the zip lists files to delete, delete them on your site too.',
    'Open your website and check the changed pages.',
  ]);
  const shots = process.env.WEBSITE_STEPS_SHOTS;
  if (shots) {
    await mkdir(shots, { recursive: true });
    for (const width of [1280, 390]) {
      for (const scheme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: scheme });
        await toggle.scrollIntoViewIfNeeded();
        await page.mouse.move(0, 0);
        await result.locator('.job-changes').screenshot({ path: join(shots, `website-steps-${width}-${scheme}.png`) });
      }
    }
  }
});

test('a finished change on a project that is not a website shows no website steps', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('not-website', { status: 'succeeded', download: true, reply: 'Done.', verification: passedCheck })]);
  await expect(page.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toBeVisible();
  await expect(page.locator('.website-steps')).toHaveCount(0);
});

// A failed or stopped request's changes are unfinished and were not checked, so they sit behind a closed disclosure under a caution.
const unfinishedCaution = "Don't use these changes yet. They are unfinished.";

for (const [status, label] of [['failed', 'failed'], ['canceled', 'stopped']] as const) {
  test(`a ${label} request shows the unfinished caution and hides its changes behind a closed disclosure`, async ({ page }) => {
    const fixture = await runtime();
    await openThread(page, fixture, [attempt(`${status}-changes`, { status, download: true, reply: 'Partway through.', verification: failedEvidence })], 'need_attention');
    const job = page.locator('.thread-job');
    const caution = job.locator('.unfinished-caution');
    await expect(caution).toHaveText(unfinishedCaution);
    const disclosure = job.getByText('Show the unfinished changes', { exact: true });
    await expect(disclosure).toBeVisible();
    expect((await disclosure.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    await expect(job.locator('.unfinished-changes')).not.toHaveAttribute('open', '');
    const download = job.getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
    await expect(download).toBeVisible();
    await expect(job.getByText('Unfinished', { exact: true })).toBeVisible();
    await expect(job.locator('.html-preview-row')).toBeHidden();
    await expect(caution).toBeHidden();
    await disclosure.click();
    await expect(caution).toBeVisible();
    await expect(job.getByRole('button', { name: 'Start again', exact: true })).toBeVisible();
    await expect(job.locator('.unfinished-changes')).toHaveAttribute('open', '');
    await expect(job.locator('.html-preview-row')).toContainText('footer.html');
    await expect(download).toBeVisible();
    await expect(download).toHaveAttribute('href', `/ui/api/v1/jobs/${status}-changes/download`);
    expect(await top(caution)).toBeLessThan(await top(download));
  });
}

test('an unfinished request in the projects folder offers no save line or Approve', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('folder-failed', { status: 'failed', download: true, reply: 'Partway through.', verification: failedEvidence, folder_result: { project: 'site', branch: 'factory/folder-f', applied: false, undone: false } })], 'need_attention', 'operator');
  const job = page.locator('.thread-job');
  await expect(job.locator('.unfinished-caution')).toHaveText(unfinishedCaution);
  await expect(job.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await expect(job.locator('.folder-result')).toHaveCount(0);
});

test('an unfinished request whose folder result was applied offers Undo but not Approve', async ({ page }) => {
  const fixture = await runtime();
  await page.route('**/ui/api/v1/folder/projects/site/undo', (route) => route.fulfill({ status: 202, json: { id: 'act-undo', status: 'queued', message: '' } }));
  await page.route('**/ui/api/v1/folder/actions/act-undo', (route) => route.fulfill({ json: { id: 'act-undo', status: 'done', message: 'Undone.' } }));
  await openThread(page, fixture, [attempt('folder-applied', { status: 'failed', reply: 'Partway through.', verification: failedEvidence, folder_result: { project: 'site', branch: 'factory/folder-a', applied: true, undone: false } })], 'need_attention', 'operator');
  const job = page.locator('.thread-job');
  await expect(job.getByRole('img', { name: 'The changes are now in “site”.', exact: true })).toBeVisible();
  await expect(job.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  const undo = job.getByRole('button', { name: 'Undo', exact: true });
  await expect(undo).toBeEnabled();
  const undoRequest = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/ui/api/v1/folder/projects/site/undo'));
  await undo.click();
  await undoRequest;
  await expect(page.locator('.action-toast').getByText('Undone.', { exact: true })).toBeVisible();
});

test('a finished request shows its changes and download without the caution or disclosure', async ({ page }) => {
  const fixture = await runtime();
  await openThread(page, fixture, [attempt('finished-unchanged', { status: 'succeeded', download: true, reply: 'Done.', verification: passedCheck })]);
  const job = page.locator('.thread-job');
  await expect(job.locator('.unfinished-caution')).toHaveCount(0);
  await expect(job.locator('.unfinished-changes')).toHaveCount(0);
  await expect(job.locator('.html-preview-row')).toContainText('footer.html');
  await expect(job.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toBeVisible();
});

// The unfinished-work screenshots are written to the worktree's .local folder unless FAILED_CAUTION_SHOT_DIR names another one.
const cautionShotDir = process.env.FAILED_CAUTION_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'failed-caution-shots');

test('screenshots of an unfinished request collapsed and expanded, and a finished request', async ({ page }) => {
  await mkdir(cautionShotDir, { recursive: true });
  const fixture = await runtime();
  const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  const widths = [['1280', { width: 1280, height: 900 }], ['390', { width: 390, height: 844 }]] as const;
  await openThread(page, fixture, [attempt('caution-failed', { status: 'failed', download: true, reply: 'The build broke.', verification: failedEvidence })], 'need_attention', 'operator');
  const disclosure = page.getByText('Show the unfinished changes', { exact: true });
  for (const [width, viewport] of widths) {
    await page.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await review.screenshot({ animations: 'disabled', path: join(cautionShotDir, `failed-collapsed-${width}-${scheme}.png`) });
      await disclosure.click();
      await review.screenshot({ animations: 'disabled', path: join(cautionShotDir, `failed-expanded-${width}-${scheme}.png`) });
      await disclosure.click();
    }
  }
  const finished = await page.context().newPage();
  await openThread(finished, fixture, [attempt('caution-finished', { status: 'succeeded', download: true, reply: 'Updated the footer links.', verification: passedCheck })], 'done', 'operator');
  const finishedReview = finished.getByRole('dialog', { name: 'Ticket review', exact: true });
  for (const [width, viewport] of widths) {
    await finished.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await finished.emulateMedia({ colorScheme: scheme });
      await finishedReview.screenshot({ animations: 'disabled', path: join(cautionShotDir, `finished-unchanged-${width}-${scheme}.png`) });
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: 1280, height: 900 });
});
