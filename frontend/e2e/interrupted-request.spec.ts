import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// After a restart, a request that was running is interrupted: the server still records it as running and marks
// it interrupted. The page says so plainly and offers the same next steps as a stopped request. The threads are
// mocked; the sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const threadID = 'interrupted-thread';
const restartWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

const interrupted = { id: 'interrupted-job', status: 'running', interrupted: true, created_at: created, updated_at: created, recorded_progress: { stage: 'implement', state: 'started' }, specification: { repository: 'site', task: 'Fix the footer' } };

async function openThread(page: Page, jobs: Record<string, unknown>[], readOnly = false) {
  const fixture = await runtime();
  const thread = { id: threadID, title: 'Fix the footer', status: jobs.at(-1)?.interrupted ? 'need_attention' : 'in_progress', created_at: created, updated_at: created };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs, ...(readOnly ? { read_only: true } : {}) } }));
  await page.route('**/ui/api/v1/goals**', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback());
  await page.goto(fixture.url);
  const token = page.getByLabel('Access token', { exact: true });
  await expect(token.or(page.getByRole('heading', { name: 'Requests', exact: true }))).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

test('an interrupted request says Factory restarted, shows no work in progress, and offers Start again', async ({ page }) => {
  await openThread(page, [{ ...interrupted, changes: [{ path: 'footer.html', added: 1, deleted: 0 }] }]);
  const job = page.locator('.thread-job');
  await expect(job.locator('.changed-files')).toBeVisible();
  await expect(job.locator('.unfinished-changes')).toHaveCount(0);
  await expect(page.locator('.request-context .status')).toHaveText('Did not finish');
  await expect(job.getByText(restartWords, { exact: true })).toBeVisible();
  await expect(page.getByText(/Factory is working on this now/)).toHaveCount(0);
  await expect(page.getByRole('button', { name: /Stop/ })).toHaveCount(0);
  await expect(job.locator('.check-next')).toHaveText('Start again to retry, or send back with new instructions.');
  await expect(page.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();

  let body: unknown;
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, (route) => {
    body = route.request().postDataJSON();
    return route.fulfill({ json: { job: { id: 'interrupted-next' }, replayed: false } });
  });
  await job.getByRole('button', { name: 'Start again', exact: true }).click();
  await expect(page.getByText('Follow-up sent. It appears below.', { exact: true })).toBeVisible();
  expect(body).toEqual({ repository: 'site', task: 'Fix the footer' });
});

test('an interrupted attempt before a newer one keeps its restart words but offers no Start again', async ({ page }) => {
  await openThread(page, [interrupted, { ...interrupted, id: 'next-job', interrupted: undefined, recorded_progress: undefined }]);
  const jobs = page.locator('.thread-job');
  await page.getByText('Earlier attempts', { exact: true }).click();
  await expect(jobs.last().getByText(restartWords, { exact: true })).toBeVisible();
  await expect(jobs.last().getByRole('button', { name: 'Start again', exact: true })).toHaveCount(0);
  await expect(page.locator('.request-context .status')).toHaveText('In progress');
  await expect(jobs.first().locator('.outcome-sentence')).toHaveText('Working on it.');
  await expect(page.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(1);
});

test('a teammate sees the restart words with no Working line and no buttons', async ({ page }) => {
  await openThread(page, [interrupted], true);
  const job = page.locator('.thread-job');
  await expect(job.locator('.status')).toHaveText('Did not finish');
  await expect(job.getByText(restartWords, { exact: true })).toBeVisible();
  await expect(page.getByText(/Factory is working on this now/)).toHaveCount(0);
  await expect(page.locator('.thread-job button')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send back', exact: true })).toHaveCount(0);
});
