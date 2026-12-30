import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// These checks use a synthetic finished request so each result state is fixed. The thread and job responses are the only mocked parts.
const threadID = 'result-review-thread';
const task = 'Add a greeting to hello.txt and remove the old note from README.md.';
const checkRequestTask = 'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
const checkButton = 'Check this work';
const changes = [
  { path: 'hello.txt', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+hello\n+from\n+Factory\n' },
  { path: 'README.md', added: 0, deleted: 1, preview: '@@ -2,2 +2,1 @@\n-old note\n keep this line\n' },
];

type JobOverrides = Record<string, unknown>;

async function openRequest(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number; outputPath: (name: string) => string }, overrides: JobOverrides, prior?: { check: string; verification: object }) {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const created = '2026-01-01T12:00:00Z';
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created, check: prior?.check };
  const job = {
    id: 'result-review-job', status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task }, reply: 'Synthetic reply for the result review.',
    download: true, changes, verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] },
    ...overrides,
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  const jobs = prior ? [
    { ...job, id: 'prior', reply: 'I changed the greeting.', changes, verification: prior.verification },
    { ...job, id: 'interrupted', status: 'failed', reply: '', failure_reason: 'The run timed out.', verification: { checks: [] } },
    job,
  ] : [job];
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  return page.locator('.job-changes');
}

test('an unchanged answer explains the skip once without a warning or verdict', async ({ page }, testInfo) => {
  const reason = 'No project files changed. Checks skipped.';
  await openRequest(page, testInfo, { download: false, changes: [], verification: { limitations: [reason] } });
  const ticket = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  await expect(ticket.getByText(reason, { exact: true })).toBeVisible();
  await expect(ticket.locator('.check-mark')).toHaveCount(0);
  await expect(ticket.getByText('No files were changed.', { exact: true })).toHaveCount(0);
  await expect(ticket.getByRole('button', { name: checkButton })).toHaveCount(0);
});

for (const prior of [
  { check: 'check_failed', verification: { checks: [{ name: 'tests', outcome: 'failed' }] }, verdict: '1 failed' },
  { check: 'not_checked', verification: { checks: [] }, verdict: 'Not checked' },
]) {
  test(`an unchanged reply after a failed explanation leaves ${prior.check} on the earlier change`, async ({ page }, testInfo) => {
    const reason = 'No project files changed. Checks skipped.';
    await openRequest(page, testInfo, { download: false, changes: [], verification: { limitations: [reason] } }, prior);
    const results = page.getByRole('dialog', { name: 'Ticket review' }).locator('[data-kind="result"]');
    await expect(results.filter({ hasText: 'I changed the greeting.' }).locator('.check-mark')).toContainText(prior.verdict);
    const answer = results.filter({ hasText: 'Synthetic reply' });
    await expect(answer.getByText(reason, { exact: true })).toBeVisible();
    await expect(answer.locator('.check-mark')).toHaveCount(0);
  });
}

test('a mixed result counts files and only draws the document', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, {});
  await expect(page.locator('.decision-block .file-total')).toHaveText('2 files');
  await expect(changesSection).not.toContainText('hello.txt');
  await expect(changesSection.getByRole('group', { name: 'Change to README.md' }).locator('del')).toContainText('old note');
});

test('a truncated change list says so and keeps the zip as the way to get the rest', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, { changes_truncated: true });
  const count = page.locator('.decision-block .file-total');
  await expect(count).toHaveText('2+ files');
  await count.click();
  await expect(page.locator('.result-files li')).toHaveText(['hello.txt', 'README.md']);
  await expect(page.locator('.result-files')).toContainText('More files not shown');
  const zip = page.locator('.decision-block').getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  await expect(zip).toBeVisible();
  await expect(changesSection.locator('.download-link')).toHaveCount(0);
});

test('the check button sends one follow-up with the fixed text and disables while sending', async ({ page }, testInfo) => {
  // Documents need no check, so this result has code in it.
  await openRequest(page, testInfo, { verification: { checks: [] }, changes: [...changes, { path: 'greet.go', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+package greet\n' }] });
  await expect(page.locator('.check-mark')).toHaveAttribute('data-check', 'unchecked');
  await expect(page.locator('.check-mark')).toContainText('Not checked');
  const followUp = page.getByPlaceholder('Add a comment');
  await followUp.fill('My own draft stays put');

  let posts = 0;
  let postedBody: { repository?: string; task?: string } = {};
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, async (route: Route) => {
    posts++;
    postedBody = route.request().postDataJSON() as { repository?: string; task?: string };
    await gate;
    await route.fulfill({ json: { job: { id: 'result-review-followup' }, replayed: false } });
  });

  const button = page.getByRole('button', { name: checkButton, exact: true });
  await expect(button).toHaveClass(/secondary/);
  await button.click();
  await expect(button).toBeDisabled();
  release();
  await expect(page.getByText('Follow-up sent.', { exact: true })).toBeVisible();
  expect(posts).toBe(1);
  expect(postedBody).toEqual({ repository: 'fixture', task: checkRequestTask });
  await expect(followUp).toHaveValue('My own draft stays put');
});

test('no check button when every check passed', async ({ page }, testInfo) => {
  await openRequest(page, testInfo, {});
  await expect(page.locator('.check-mark')).toHaveText('exact-content');
  await expect(page.locator('.check-mark')).toHaveAccessibleName('1 passed: exact-content passed');
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveCount(0);
});
