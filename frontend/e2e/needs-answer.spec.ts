import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// The owner's board and request pages are driven by mocked thread responses so
// each state is deterministic. Sign-in still goes through the real fixture server,
// and any API call this spec does not mock falls through to it.
type JobState = { id: string; status: string; stopping: boolean; task?: string; waiting?: string; awaiting_answer?: { question: string } };
type ThreadState = { id: string; title: string; status: string; stopping: boolean; job: JobState; history: JobState[] };
type Seen = { followups: { thread: string; task: string }[] };

const baseTime = '2026-12-09T10:00:00Z';
const question = 'Keep the old grammar, or switch to the new one?';
const amber = 'rgb(116, 74, 14)';
const redTint = 'rgb(244, 220, 213)';
const neutralGrey = 'rgb(227, 218, 198)';
const waitingBlue = 'rgb(31, 63, 115)';
const primaryGreen = 'rgb(31, 63, 115)';
const stopRed = 'rgb(150, 48, 34)';

function freshThreads(): ThreadState[] {
  return [
    { id: 'ask-thread', title: 'Parser request', status: 'needs_answer', stopping: false, history: [], job: { id: 'ask-job', status: 'succeeded', stopping: false, awaiting_answer: { question } } },
    { id: 'stopping-thread', title: 'Stopping request', status: 'in_progress', stopping: true, history: [], job: { id: 'stopping-job', status: 'running', stopping: true } },
    { id: 'running-thread', title: 'Running request', status: 'in_progress', stopping: false, history: [], job: { id: 'running-job', status: 'running', stopping: false } },
    { id: 'queued-thread', title: 'Queued request', status: 'in_progress', stopping: false, history: [], job: { id: 'queued-job', status: 'queued', stopping: false, waiting: 'Waiting for a Worker with Claude Code ready' } },
    { id: 'done-thread', title: 'Finished request', status: 'done', stopping: false, history: [], job: { id: 'done-job', status: 'succeeded', stopping: false } },
  ];
}

function summary(row: ThreadState) {
  return { id: row.id, title: row.title, status: row.status, stopping: row.stopping, queued: row.job.status === 'queued', created_at: baseTime, updated_at: baseTime };
}

function jobJSON(job: JobState) {
  return { id: job.id, status: job.status, stopping: job.stopping, created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: job.task ?? 'Tidy the parser notes.' }, ...(job.awaiting_answer ? { awaiting_answer: job.awaiting_answer } : {}), ...(job.waiting ? { waiting: job.waiting } : {}) };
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
      return route.fulfill({ json: { thread: summary(row), jobs: [...row.history, row.job].map(jobJSON) } });
    }
    if (request.method() === 'POST' && followup) {
      const row = threads.find((item) => item.id === followup[1]);
      if (!row) return route.fallback();
      const body = JSON.parse(request.postData() || '{}') as { task: string };
      seen.followups.push({ thread: row.id, task: body.task });
      row.history = [...row.history, row.job];
      row.status = 'in_progress';
      row.job = { id: `${row.id}-follow`, status: 'queued', stopping: false, task: body.task };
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
  await expect(page.locator('[data-lane="attention"]')).toBeVisible();
}

async function openRequest(page: Page, threads: ThreadState[], seen: Seen, id: string, title: string) {
  await openBoard(page, threads, seen);
  await page.locator(`[data-thread-id="${id}"]`).click();
  await expect(page.getByRole('heading', { level: 2, name: title })).toBeVisible();
}

// Screenshots go to NEEDS_ANSWER_SHOTS when set (the container run sets it), otherwise to test-results.
// Request-page states are shot as the whole request detail, so the status line, job pill and follow-up area are all in the image.
async function capture(page: Page, label: string, name: string) {
  const folder = process.env.NEEDS_ANSWER_SHOTS ?? 'test-results/needs-answer-shots';
  await mkdir(folder, { recursive: true });
  await page.locator('.thread-review').scrollIntoViewIfNeeded();
  await page.locator('.thread-review').screenshot({ path: `${folder}/${name}-${label}.png`, animations: 'disabled' });
}

// The board is shot as the viewport, with lane animations finished so no column looks faded.
async function captureBoard(page: Page, label: string, name: string) {
  const folder = process.env.NEEDS_ANSWER_SHOTS ?? 'test-results/needs-answer-shots';
  await mkdir(folder, { recursive: true });
  await page.screenshot({ path: `${folder}/${name}-${label}.png`, animations: 'disabled' });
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

    test('a question sits first in Needs attention with an amber badge, and a jump line selects it', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openBoard(page, freshThreads(), seen);
      const attention = page.locator('[data-lane="attention"]');
      await expect(attention.locator('.ticket').first().locator('[data-thread-id]')).toHaveAttribute('data-thread-id', 'ask-thread');
      const badge = attention.locator('[data-thread-id="ask-thread"]').locator('xpath=..').locator('.ticket-state');
      await expect(badge).toHaveText('Needs your answer');
      await expect(badge).toHaveCSS('color', amber);
      await expect(attention.locator('.lane-caption')).toHaveText('Needs you: answer a question or check a problem.');
      await expect(page.locator('[data-lane="work"] .ticket-state', { hasText: 'Stopping' })).toHaveCSS('color', amber);
      await expect(page.locator('[data-lane="answer"]')).toHaveCount(0);
      const jump = page.getByRole('button', { name: '1 request needs your answer', exact: true });
      await expect(jump).toBeVisible();
      if (label === 'phone') expect((await jump.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      await captureBoard(page, label, 'board');
      if (label === 'desktop') {
        const oneLine = 30;
        const requestWord = attention.locator('.ticket').first().locator('.ticket-label > span').first();
        const badge = attention.locator('.ticket').first().locator('.ticket-state');
        expect((await requestWord.evaluate((el) => el.getClientRects().length))).toBe(1);
        expect((await badge.boundingBox())?.height ?? 0).toBeLessThan(oneLine);
        const when = attention.locator('.ticket').first().locator('.ticket-when');
        expect((await when.evaluate((el) => el.getClientRects().length))).toBe(1);
      }
      await noSideScroll(page, viewport.width);
      await jump.click();
      await expect(page.getByRole('heading', { level: 2, name: 'Parser request' })).toBeVisible();
    });

    test('the request page shows the question and sends the answer as a follow-up', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'ask-thread', 'Parser request');
      await expect(page.getByText('The agent asked you:')).toBeVisible();
      await expect(page.getByText(question, { exact: true })).toBeVisible();
      await expect(page.locator('.thread-job .status', { hasText: 'Needs your answer' })).toBeVisible();
      await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toHaveCount(0);
      await expect(page.getByRole('button', { name: /Ask Factory to check this work/ })).toHaveCount(0);
      const sendAnswer = page.getByRole('button', { name: 'Send answer', exact: true });
      await capture(page, label, 'answer-box-disabled');
      await page.getByLabel('Your answer', { exact: true }).fill('Switch to the new grammar.');
      await expect(sendAnswer).toHaveCSS('background-color', primaryGreen);
      await expect(sendAnswer).toHaveCSS('color', 'rgb(251, 248, 241)');
      const card = await page.locator('.answer-request').boundingBox();
      const field = await page.getByLabel('Your answer', { exact: true }).boundingBox();
      const send = await sendAnswer.boundingBox();
      expect(field?.width ?? 0).toBeGreaterThanOrEqual((card?.width ?? 0) - 40);
      expect(send?.width ?? 0).toBeGreaterThanOrEqual((card?.width ?? 0) - 40);
      await capture(page, label, 'answer-box');
      await noSideScroll(page, viewport.width);
      await page.getByRole('button', { name: 'Send answer', exact: true }).click();
      await expect.poll(() => seen.followups.length).toBe(1);
      expect(seen.followups[0]).toEqual({ thread: 'ask-thread', task: 'Switch to the new grammar.' });
      await expect(page.getByText('Answer sent. The agent is working on it.')).toBeVisible();
      await expect(page.getByRole('heading', { name: 'Answer sent', exact: true })).toBeVisible();
      await expect(page.getByText('You answered: Switch to the new grammar.')).toBeVisible();
      await expect(page.getByText('The agent asked you:')).toHaveCount(0);
      await expect(page.locator('.thread-job .status', { hasText: 'Needs your answer' })).toHaveCount(0);
      await capture(page, label, 'answer-sent');
    });

    test('a stopping request shows Stopping in amber, hides progress, and disables the follow-up fields', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'stopping-thread', 'Stopping request');
      const pill = page.locator('.thread-job .status.stopping');
      await expect(pill).toHaveText('Stopping');
      await expect(pill).toHaveCSS('color', amber);
      await expect(page.locator('p.status', { hasText: 'Request status' })).toContainText('Stopping');
      await expect(page.getByText('A Worker is working on this now')).toHaveCount(0);
      await expect(page.getByLabel('Follow-up project', { exact: true })).toBeDisabled();
      await expect(page.getByLabel('Follow-up task', { exact: true })).toBeDisabled();
      await expect(page.getByRole('button', { name: 'Send follow-up', exact: true })).toBeDisabled();
      await expect(page.getByText('You can send new instructions once the request has stopped.')).toBeVisible();
      await capture(page, label, 'stopping');
      await noSideScroll(page, viewport.width);
    });

    test('Stop this request is drawn in a red tint so it reads as more serious than Stop and send', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const stop = page.getByRole('button', { name: 'Stop this request', exact: true });
      await expect(stop).toHaveCSS('color', stopRed);
      await expect(stop).toHaveCSS('border-color', stopRed);
      await expect(stop).toHaveCSS('background-color', redTint);
      await expect(stop).toHaveCSS('font-weight', '800');
      const redirect = page.getByRole('button', { name: 'Stop and send new instructions' });
      expect((await redirect.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      expect(await redirect.evaluate((el) => el.scrollHeight <= el.clientHeight + 1)).toBe(true);
      await capture(page, label, 'stop-running');
    });

    test('a finished run uses the neutral grey pill, not amber', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'done-thread', 'Finished request');
      const pill = page.locator('.thread-job .status', { hasText: 'Finished' });
      await expect(pill).toHaveCSS('background-color', neutralGrey);
      await expect(pill).not.toHaveCSS('color', amber);
      await capture(page, label, 'finished-pill');
      await noSideScroll(page, viewport.width);
    });

    test('a follow-up draft typed before the request was queued is restored when the folded form opens', async ({ page }) => {
      const seen: Seen = { followups: [] };
      const threads = freshThreads();
      await openRequest(page, threads, seen, 'running-thread', 'Running request');
      await page.getByLabel('Follow-up task', { exact: true }).fill('Keep this draft for later.');
      const row = threads.find((item) => item.id === 'running-thread')!;
      row.status = 'in_progress';
      row.job = { id: 'running-job-queued', status: 'queued', stopping: false, waiting: 'Waiting for a Worker with Claude Code ready' };
      await page.getByRole('button', { name: 'Close request review', exact: true }).click();
      await page.locator('[data-thread-id="running-thread"]').click();
      await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toHaveCount(0);
      await page.getByRole('button', { name: 'Send more instructions', exact: true }).click();
      await expect(page.getByLabel('Follow-up task', { exact: true })).toHaveValue('Keep this draft for later.');
      await noSideScroll(page, viewport.width);
    });

    test('a queued request that is also stopping explains why there is no follow-up form', async ({ page }) => {
      const seen: Seen = { followups: [] };
      const threads = freshThreads();
      const row = threads.find((item) => item.id === 'queued-thread')!;
      row.stopping = true;
      row.job = { ...row.job, stopping: true };
      await openRequest(page, threads, seen, 'queued-thread', 'Queued request');
      await expect(page.getByText('You can send new instructions once the request has stopped.')).toBeVisible();
      await expect(page.getByRole('button', { name: 'Send more instructions', exact: true })).toHaveCount(0);
      await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toHaveCount(0);
      await noSideScroll(page, viewport.width);
    });

    test('a follow-up being typed keeps its text and caret across a re-render', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const field = page.getByLabel('Follow-up task', { exact: true });
      await field.fill('Half-written follow-up');
      await field.evaluate((el) => (el as HTMLTextAreaElement).setSelectionRange(5, 5));
      await page.getByRole('button', { name: 'Refresh', exact: true }).first().click();
      await expect(page.getByRole('button', { name: 'Refresh', exact: true }).first()).toBeEnabled();
      await expect(field).toHaveValue('Half-written follow-up');
      expect(await field.evaluate((el) => (el as HTMLTextAreaElement).selectionStart)).toBe(5);
      await noSideScroll(page, viewport.width);
    });

    test('a follow-up being typed keeps its text across a re-render when browser storage is blocked', async ({ page }) => {
      await page.addInitScript(() => {
        const blocked = () => { throw new Error('storage blocked'); };
        Object.defineProperty(window, 'sessionStorage', { get: blocked });
        Object.defineProperty(window, 'localStorage', { get: blocked });
      });
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const field = page.getByLabel('Follow-up task', { exact: true });
      await field.fill('Typed while storage is blocked');
      await page.getByRole('button', { name: 'Refresh', exact: true }).first().click();
      await expect(field).toHaveValue('Typed while storage is blocked');
      await noSideScroll(page, viewport.width);
    });

    test('a queued request reads Waiting to start, never Working, and stopping it says it will not start', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'queued-thread', 'Queued request');
      await expect(page.locator('p.status', { hasText: 'Request status' })).toContainText('Waiting to start');
      const queuedCard = page.locator('article', { has: page.locator('[data-thread-id="queued-thread"]') }).locator('.ticket-state');
      await expect(queuedCard).toHaveText('Waiting to start');
      await expect(queuedCard).toHaveCSS('color', waitingBlue);
      await expect(page.locator('.thread-job .status', { hasText: 'Waiting to start' })).toHaveCSS('color', waitingBlue);
      await expect(page.locator('p.status', { hasText: 'Request status' })).toHaveCSS('color', waitingBlue);
      await expect(page.locator('.thread-job .status', { hasText: 'Waiting to start' })).toHaveCSS('background-color', 'rgb(225, 231, 241)');
      await expect(page.locator('[role="status"]', { hasText: 'Waiting for a Worker' })).toHaveText('Waiting for a Worker with Claude Code ready to start this.');
      await expect(page.getByText('Waiting for a Worker to start this.')).toHaveCount(0);
      await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toHaveCount(0);
      await capture(page, label, 'queued-followup-folded');
      await page.getByRole('button', { name: 'Send more instructions', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Continue this request', exact: true })).toBeVisible();
      await expect(page.getByLabel('Follow-up task', { exact: true })).toBeVisible();
      await capture(page, label, 'queued-followup-open');
      await page.getByRole('button', { name: 'Stop this request', exact: true }).click();
      await expect(page.getByText('The request will not start. Nothing is deleted, and you can send new instructions afterwards.')).toBeVisible();
      await capture(page, label, 'stop-queued-confirm');
      await noSideScroll(page, viewport.width);
    });
  });
}
