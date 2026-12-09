import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// The owner's board and request pages are driven by mocked thread responses so
// each state is deterministic. Sign-in still goes through the real fixture server,
// and any API call this spec does not mock falls through to it.
type JobState = { id: string; status: string; stopping: boolean; awaiting_answer?: { question: string } };
type ThreadState = { id: string; title: string; status: string; stopping: boolean; job: JobState };
type Seen = { followups: { thread: string; task: string }[] };

const baseTime = '2026-12-09T10:00:00Z';
const question = 'Keep the old grammar, or switch to the new one?';

function freshThreads(): ThreadState[] {
  return [
    { id: 'ask-thread', title: 'Parser request', status: 'needs_answer', stopping: false, job: { id: 'ask-job', status: 'succeeded', stopping: false, awaiting_answer: { question } } },
    { id: 'stopping-thread', title: 'Stopping request', status: 'in_progress', stopping: true, job: { id: 'stopping-job', status: 'running', stopping: true } },
    { id: 'running-thread', title: 'Running request', status: 'in_progress', stopping: false, job: { id: 'running-job', status: 'running', stopping: false } },
    { id: 'queued-thread', title: 'Queued request', status: 'in_progress', stopping: false, job: { id: 'queued-job', status: 'queued', stopping: false } },
  ];
}

function summary(row: ThreadState) {
  return { id: row.id, title: row.title, status: row.status, stopping: row.stopping, created_at: baseTime, updated_at: baseTime };
}

function jobJSON(job: JobState) {
  return { id: job.id, status: job.status, stopping: job.stopping, created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: 'Tidy the parser notes.' }, ...(job.awaiting_answer ? { awaiting_answer: job.awaiting_answer } : {}) };
}

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function mockAPI(page: Page, threads: ThreadState[], seen: Seen) {
  await page.route('**/ui/api/v1/**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const detail = /^\/ui\/api\/v1\/threads\/([^/]+)$/.exec(path);
    const followup = /^\/ui\/api\/v1\/threads\/([^/]+)\/jobs$/.exec(path);
    if (request.method() === 'GET' && path === '/ui/api/v1/threads') {
      return route.fulfill({ json: { threads: threads.map(summary), has_more: false } });
    }
    if (request.method() === 'GET' && detail) {
      const row = threads.find((item) => item.id === detail[1]);
      if (!row) return route.fallback();
      return route.fulfill({ json: { thread: summary(row), jobs: [jobJSON(row.job)] } });
    }
    if (request.method() === 'POST' && followup) {
      const row = threads.find((item) => item.id === followup[1]);
      if (!row) return route.fallback();
      const body = JSON.parse(request.postData() || '{}') as { task: string };
      seen.followups.push({ thread: row.id, task: body.task });
      row.status = 'in_progress';
      row.job = { id: `${row.id}-follow`, status: 'queued', stopping: false };
      return route.fulfill({ status: 202, json: { thread: summary(row), job: { id: row.job.id, status: 'queued', created_at: baseTime, updated_at: baseTime }, replayed: false } });
    }
    return route.fallback();
  });
}

async function openBoard(page: Page, threads: ThreadState[], seen: Seen) {
  const runtime = await fixture();
  await mockAPI(page, threads, seen);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-lane="answer"]')).toBeVisible();
}

async function openRequest(page: Page, threads: ThreadState[], seen: Seen, id: string, title: string) {
  await openBoard(page, threads, seen);
  await page.locator(`[data-thread-id="${id}"]`).click();
  await expect(page.getByRole('heading', { level: 2, name: title })).toBeVisible();
}

// Screenshots go to NEEDS_ANSWER_SHOTS when set (the container run sets it), otherwise to test-results.
async function capture(page: Page, label: string, name: string) {
  const folder = process.env.NEEDS_ANSWER_SHOTS ?? 'test-results/needs-answer-shots';
  await mkdir(folder, { recursive: true });
  await page.screenshot({ path: `${folder}/${name}-${label}.png`, fullPage: true });
}

async function noSideScroll(page: Page, width: number) {
  const scroll = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(scroll).toBeLessThanOrEqual(width);
}

const viewports = [
  ['desktop', { width: 1280, height: 900 }],
  ['phone', { width: 390, height: 844 }],
] as const;

for (const [label, viewport] of viewports) {
  test.describe(label, () => {
    test.use({ viewport });

    test('the board puts a question in Needs your answer and shows Stopping on a stopping card', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openBoard(page, freshThreads(), seen);
      await expect(page.locator('[data-lane="answer"] .ticket-state')).toHaveText('Needs your answer');
      await expect(page.locator('[data-lane="answer"] [data-thread-id="ask-thread"]')).toBeVisible();
      await expect(page.locator('[data-lane="work"] .ticket-state', { hasText: 'Stopping' })).toBeVisible();
      await capture(page, label, 'board');
      await noSideScroll(page, viewport.width);
    });

    test('the request page shows the question and sends the answer as a follow-up', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'ask-thread', 'Parser request');
      await expect(page.getByText('The agent asked you:')).toBeVisible();
      await expect(page.getByText(question, { exact: true })).toBeVisible();
      await capture(page, label, 'answer-box');
      await noSideScroll(page, viewport.width);
      await page.getByLabel('Your answer', { exact: true }).fill('Switch to the new grammar.');
      await page.getByRole('button', { name: 'Send answer', exact: true }).click();
      await expect.poll(() => seen.followups.length).toBe(1);
      expect(seen.followups[0]).toEqual({ thread: 'ask-thread', task: 'Switch to the new grammar.' });
      await expect(page.getByText('The agent asked you:')).toHaveCount(0);
      await capture(page, label, 'answer-sent');
    });

    test('a stopping request shows Stopping on the pill and disables the follow-up form', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'stopping-thread', 'Stopping request');
      await expect(page.locator('.thread-job .status.stopping')).toHaveText('Stopping');
      await expect(page.locator('p.status', { hasText: 'Request status' })).toContainText('Stopping');
      await expect(page.getByRole('button', { name: 'Send follow-up', exact: true })).toBeDisabled();
      await capture(page, label, 'stopping');
      await noSideScroll(page, viewport.width);
    });

    test('Stop this request is drawn in red so it reads as more serious than Stop and send', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const stop = page.getByRole('button', { name: 'Stop this request', exact: true });
      await expect(stop).toHaveCSS('color', 'rgb(166, 47, 50)');
      await expect(stop).toHaveCSS('border-color', 'rgb(166, 47, 50)');
      await capture(page, label, 'stop-running');
    });

    test('stopping a queued request says it will not start', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'queued-thread', 'Queued request');
      await page.getByRole('button', { name: 'Stop this request', exact: true }).click();
      await expect(page.getByText('The request will not start. Nothing is deleted, and you can send new instructions afterwards.')).toBeVisible();
      await capture(page, label, 'stop-queued-confirm');
      await noSideScroll(page, viewport.width);
    });
  });
}
