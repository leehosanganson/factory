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

async function openRequest(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number; outputPath: (name: string) => string }, overrides: JobOverrides) {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const created = '2026-01-01T12:00:00Z';
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = {
    id: 'result-review-job', status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task }, reply: 'Synthetic reply for the result review.',
    download: true, changes, verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] },
    ...overrides,
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  return page.locator('.job-changes');
}

test('each file is one row with the lines added and removed', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, {});
  await expect(changesSection.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
  const rows = changesSection.locator('.changed-files summary');
  await expect(rows).toHaveText(['hello.txt +3', 'README.md −1']);
  await expect(rows.first().locator('.change-bar > [data-side="added"]')).toHaveCount(3);
  await expect(rows.first().locator('.change-bar > [data-side="deleted"]')).toHaveCount(0);
  await expect(rows.last().locator('.change-bar > [data-side="deleted"]')).toHaveCount(1);
});

test('each file change is readable inline without a download', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, {});
  const greeting = changesSection.getByRole('group', { name: 'Change to hello.txt' });
  await expect(greeting).toBeVisible();
  await expect(greeting.locator('.diff-added').first()).toContainText('hello');
  await expect(greeting.locator('.diff-number')).toHaveText(['1', '2', '3']);
  await expect(changesSection.getByRole('group', { name: 'Change to README.md' }).locator('del')).toContainText('old note');
});

test('a truncated change list says so and keeps the zip as the way to get the rest', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, { changes_truncated: true });
  await expect(changesSection.getByText('The list is cut short: only the first 2 files are shown. Download the changed files (.zip) to get the rest.', { exact: true })).toBeVisible();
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
  await expect(page.getByText('Follow-up sent. It appears below.', { exact: true })).toBeVisible();
  expect(posts).toBe(1);
  expect(postedBody).toEqual({ repository: 'fixture', task: checkRequestTask });
  await expect(followUp).toHaveValue('My own draft stays put');
});

test('no check button when every check passed', async ({ page }, testInfo) => {
  await openRequest(page, testInfo, {});
  await expect(page.locator('.check-mark')).toHaveText('Passed');
  await expect(page.locator('.check-mark').getByRole('img', { name: 'exact-content passed', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveCount(0);
});
