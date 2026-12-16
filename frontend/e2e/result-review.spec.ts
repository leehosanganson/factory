import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// These checks use a synthetic finished request so each result state is fixed. The thread and job responses are the only mocked parts.
const threadID = 'result-review-thread';
const task = 'Add a greeting to hello.txt and remove the old note from README.md.';
const checkRequestTask = 'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
const checkButton = 'Ask Factory to check this work';
const changes = [
  { path: 'hello.txt', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+hello\n+from\n+Factory\n' },
  { path: 'README.md', added: 0, deleted: 1, preview: '@@ -2,2 +2,1 @@\n-old note\n keep this line\n' },
];

type JobOverrides = Record<string, unknown>;

async function openRequest(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; outputPath: (name: string) => string }, overrides: JobOverrides) {
  const runtimeFile = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  return page.locator('.job-changes');
}

test('the changes open with one plain sentence that says what changed', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, {});
  await expect(changesSection.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
  await expect(changesSection.locator('.change-summary')).toHaveText('Changed 2 files: added 3 lines to hello.txt, removed 1 line from README.md.');
  await expect(changesSection.getByText('Green lines (+) were added; red lines (−) were removed.', { exact: true })).toBeVisible();
});

test('each file change is readable inline without a download', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, {});
  const greeting = changesSection.getByRole('group', { name: 'Change to hello.txt' });
  await expect(greeting).toBeVisible();
  await expect(greeting.locator('.diff-added').first()).toContainText('hello');
  await expect(changesSection.getByRole('group', { name: 'Change to README.md' }).locator('.diff-deleted')).toContainText('old note');
});

test('a truncated change list says so and keeps the zip as the way to get the rest', async ({ page }, testInfo) => {
  const changesSection = await openRequest(page, testInfo, { changes_truncated: true });
  await expect(changesSection.locator('.change-summary')).toHaveText('Changed at least 2 files: added 3 lines to hello.txt, removed 1 line from README.md.');
  await expect(changesSection.getByText('The list is cut short: only the first 2 files are shown. Download the changed files (.zip) to get the rest.', { exact: true })).toBeVisible();
  const zip = page.locator('.decision-block').getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  await expect(zip).toBeVisible();
  await expect(changesSection.locator('.download-link')).toHaveCount(0);
});

test('the check button sends one follow-up with the fixed text and disables while sending', async ({ page }, testInfo) => {
  await openRequest(page, testInfo, { verification: { checks: [] } });
  await expect(page.locator('.check-headline')).toHaveText('Finished, but not checked: no tests or checks ran.');
  await expect(page.locator('.check-next')).toHaveText('What to do next: Read the changes under "What changed" below and confirm they do what you asked. If you are unsure, ask Factory to check this work.');
  await page.getByRole('button', { name: 'Send back', exact: true }).click();
  const followUp = page.getByLabel('Follow-up task', { exact: true });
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
  await expect(page.locator('.check-headline')).toHaveCount(0);
  await expect(page.locator('.safe-outcome', { hasText: 'How it was checked' })).toContainText('exact-content passed.');
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveCount(0);
  await expect(page.locator('.check-next')).toHaveCount(0);
});
