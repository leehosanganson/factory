import { openBoardFilters } from './navigation.js';
import { minimumButtonSize } from './controls.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { colour } from './colours.js';

// The owner's board and request pages are driven by mocked thread responses so
// each state is deterministic. Sign-in still goes through the real fixture server,
// and any API call this spec does not mock falls through to it.
type JobState = { id: string; status: string; stopping: boolean; task?: string; waiting?: string; awaiting_answer?: { question: string } };
type ThreadState = { id: string; title: string; status: string; stopping: boolean; job: JobState; history: JobState[] };
type Seen = { followups: { thread: string; task: string }[] };

const baseTime = '2026-12-09T10:00:00Z';
const question = 'Keep the old grammar, or switch to the new one?';

function freshThreads(): ThreadState[] {
  return [
    { id: 'ask-thread', title: 'Parser request', status: 'needs_answer', stopping: false, history: [], job: { id: 'ask-job', status: 'succeeded', stopping: false, awaiting_answer: { question } } },
    { id: 'stopping-thread', title: 'Stopping request', status: 'in_progress', stopping: true, history: [], job: { id: 'stopping-job', status: 'running', stopping: true } },
    { id: 'running-thread', title: 'Running request', status: 'in_progress', stopping: false, history: [], job: { id: 'running-job', status: 'running', stopping: false } },
    { id: 'queued-thread', title: 'Queued request', status: 'in_progress', stopping: false, history: [], job: { id: 'queued-job', status: 'queued', stopping: false } },
    { id: 'done-thread', title: 'Finished request', status: 'done', stopping: false, history: [], job: { id: 'done-job', status: 'succeeded', stopping: false } },
  ];
}

function summary(row: ThreadState) {
  return { id: row.id, title: row.title, status: row.status, mine: true, stopping: row.stopping, queued: row.job.status === 'queued', created_at: baseTime, updated_at: baseTime };
}

function jobJSON(job: JobState) {
  return { id: job.id, status: job.status, stopping: job.stopping, can_stop: true, created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: job.task ?? 'Tidy the parser notes.' }, ...(job.awaiting_answer ? { awaiting_answer: job.awaiting_answer } : {}), ...(job.waiting ? { waiting: job.waiting } : {}) };
}

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function mockAPI(page: Page, threads: ThreadState[], seen: Seen) {
  await page.route('**/ui/api/v1/**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const detail = /^\/ui\/api\/v1\/threads\/([^/]+)$/.exec(path);
    if (path.endsWith('/entries')) {
      const row = threads.find(t => path.endsWith('/' + t.id + '/entries'))!;
      const entries = [...row.history, row.job].map(job => ({ id: job.id, job_id: job.id, author: job.awaiting_answer ? 'Codex' : 'Alice', author_kind: job.awaiting_answer ? 'agent' : 'person', kind: job.awaiting_answer ? 'question' : 'comment', body: job.awaiting_answer?.question || job.task, created_at: baseTime }));
      return route.fulfill({ json: { entries, has_more: false } });
    }
    const followup = /^\/ui\/api\/v1\/threads\/([^/]+)\/comments$/.exec(path);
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
      const body = { task: request.postDataJSON().body };
      seen.followups.push({ thread: row.id, task: body.task });
      row.history = [...row.history, row.job];
      row.status = 'in_progress';
      row.job = { id: `${row.id}-follow`, status: 'queued', stopping: false, task: body.task };
      return route.fulfill({ json: { started_job_id: row.job.id } });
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

    test('a question sits first in Needs you with an amber badge and a jump chip only when filtered away', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openBoard(page, freshThreads(), seen);
      const attention = page.locator('[data-lane="attention"]');
      await expect(attention.locator('.ticket').first().locator('[data-thread-id]')).toHaveAttribute('data-thread-id', 'ask-thread');
      // The amber lane says Needs you once; its cards do not repeat it.
      await expect(attention.locator('[data-thread-id="ask-thread"]').locator('xpath=..').locator('.ticket-state')).toHaveCount(0);
      await expect(attention.locator('.lane-heading')).toHaveAttribute('data-tone', 'warn');
      await expect(attention.getByRole('heading')).toHaveText('Needs you');
      const stopped = page.locator('[data-lane="stopped"]');
      await expect(stopped.locator('[data-thread-id="stopping-thread"]')).toBeVisible();
      await expect(stopped.locator('.lane-heading')).toHaveAttribute('data-tone', 'neutral');
      await expect(stopped.locator('.ticket-state')).toHaveCount(0);
      await expect(page.locator('[data-lane="work"] .ticket-state')).toHaveText('Queued');
      await expect(page.locator('[data-lane="work"] .ticket-state', { hasText: 'Working' })).toHaveCount(0);
      await expect(page.locator('[data-lane="answer"]')).toHaveCount(0);
      const jump = page.getByRole('button', { name: '1 ticket needs you', exact: true });
      await expect(jump).toHaveCount(0);
      await captureBoard(page, label, 'board');
      if (label === 'desktop') {
        const requestWord = attention.locator('.ticket').first().locator('.ticket-label > span').first();
        expect((await requestWord.evaluate((el) => el.getClientRects().length))).toBe(1);
        const when = attention.locator('.ticket').first().locator('.ticket-when');
        expect((await when.evaluate((el) => el.getClientRects().length))).toBe(1);
      }
      await noSideScroll(page, viewport.width);
      await openBoardFilters(page);
      await page.getByLabel('Search tickets').fill('Running');
      await expect(jump).toBeVisible();
      expect((await jump.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(await minimumButtonSize(page));
      await jump.click();
      await expect(page.getByRole('heading', { level: 2, name: 'Parser request' })).toBeVisible();
    });

    test('the request page shows the question and sends the answer as a follow-up', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'ask-thread', 'Parser request');
      const decision = page.locator('.thread-result');
      await expect(decision.locator('.outcome-sentence')).toHaveCount(0);
      await expect(decision.getByLabel('Your answer')).toBeVisible();
      await expect(decision.getByRole('button', { name: 'Answer', exact: true })).toBeDisabled();
      await expect(page.locator('.submitted-specification .specification-text')).toBeHidden();
      // The question leads, and its answer field is right under it.
      const asked = page.locator('.discussion-question');
      await expect(asked).toContainText(question);
      await expect(page.getByText(question, { exact: true })).toHaveCount(1);
      expect(await asked.evaluate((element) => element.nextElementSibling?.matches('.comment-composer'))).toBe(true);
      await expect(page.locator('.thread-result .ticket-facts .status-chip', { hasText: 'Needs you' })).toBeVisible();
      await expect(page.getByRole('textbox', { name: 'Follow-up task', exact: true })).toHaveCount(0);
      await expect(page.getByRole('button', { name: /Check this work/ })).toHaveCount(0);
      const sendAnswer = page.getByRole('button', { name: 'Answer', exact: true });
      await capture(page, label, 'answer-box-disabled');
      await page.getByLabel('Your answer', { exact: true }).fill('Switch to the new grammar.');
      await expect(sendAnswer).toHaveCSS('background-color', await colour(page, 'action'));
      await expect(sendAnswer).toHaveCSS('color', 'rgb(255, 255, 255)');
      const card = await page.locator('.comment-composer').boundingBox();
      const field = await page.getByLabel('Your answer', { exact: true }).boundingBox();
      const send = await sendAnswer.boundingBox();
      expect(field!.width + send!.width).toBeLessThanOrEqual(card!.width);
      expect(send!.height).toBeGreaterThanOrEqual(await minimumButtonSize(page));
      await capture(page, label, 'answer-box');
      await noSideScroll(page, viewport.width);
      await page.getByLabel('Your answer').press('Control+Enter');
      await expect.poll(() => seen.followups.length).toBe(1);
      expect(seen.followups[0]).toEqual({ thread: 'ask-thread', task: 'Switch to the new grammar.' });
      await expect(page.getByText('Answer sent. The agent is working on it.')).toBeVisible();
      // The field moves below the comments, and the typing person stays in it.
      await expect(page.getByLabel('Add a comment', { exact: true })).toBeFocused();
      await page.locator('.request-details > summary').click();
      await page.getByText('Earlier attempts', { exact: true }).click();
      await expect(page.locator('[data-kind=question]')).toBeVisible();
      await expect(page.locator('[data-kind=comment]').getByText('Switch to the new grammar.')).toBeVisible();
      await expect(page.locator('.discussion-question')).toHaveCount(0);
      await expect(page.locator('.thread-result .ticket-facts .status-chip', { hasText: 'Needs you' })).toHaveCount(0);
      await capture(page, label, 'answer-sent');
    });

    test('a stopping request shows Stopped, hides progress, and disables the Send back button', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'stopping-thread', 'Stopping request');
      const pill = page.locator('.thread-result .ticket-facts .status-chip');
      await expect(pill).toHaveText('Stopped');
      await expect(pill).toHaveCSS('color', await colour(page, 'ink-soft'));
      await expect(page.getByText('Working on it.')).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
      await expect(page.getByText('You can add more once the agent has stopped.')).toBeVisible();
      await capture(page, label, 'stopping');
      await noSideScroll(page, viewport.width);
    });

    test('running work leads with Stop and keeps redirection separate', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const decision = page.locator('.decision-block');
      const sheet = page.locator('.thread-result');
      await expect(sheet.locator('.status')).toHaveText('Working');
      await expect(sheet.getByText(/working/i)).toHaveCount(1);
      await expect(sheet.locator('.ticket-discussion ~ details:not([open])').getByText('Details', { exact: true })).toBeVisible();
      const stop = decision.getByRole('button', { name: 'Stop', exact: true });
      // Check the resting style, not the hover style left by the click that opened the request.
      await page.mouse.move(0, 0);
      await expect(stop).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await expect(stop).toHaveCSS('border-width', '0px');
      await expect(stop).toHaveCSS('color', await colour(page, 'bad'));
      await expect(stop).not.toHaveCSS('background-color', await colour(page, 'action'));
      await expect(page.locator('.submitted-specification .specification-text')).toBeHidden();
      const redirect = page.getByRole('button', { name: 'Stop and send new instructions' });
      expect(Math.round((await redirect.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(await minimumButtonSize(page));
      expect(await redirect.evaluate((el) => el.scrollHeight <= el.clientHeight + 1)).toBe(true);
      await capture(page, label, 'stop-running');
    });

    test('a finished run reads Ready to review in violet on a plain chip, not amber', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'done-thread', 'Finished request');
      const pill = page.locator('.thread-result .ticket-facts .status-chip');
      await expect(pill).toHaveText('Ready to review');
      await expect(pill).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await expect(pill).toHaveCSS('color', await colour(page, 'review'));
      await capture(page, label, 'finished-pill');
      await noSideScroll(page, viewport.width);
    });

    test('a follow-up draft typed before the request was queued is restored when the folded form opens', async ({ page }) => {
      const seen: Seen = { followups: [] };
      const threads = freshThreads();
      await openRequest(page, threads, seen, 'running-thread', 'Running request');
      await page.getByPlaceholder('Add a comment').fill('Keep this draft for later.');
      const row = threads.find((item) => item.id === 'running-thread')!;
      row.status = 'in_progress';
      row.job = { id: 'running-job-queued', status: 'queued', stopping: false };
      await page.getByRole('button', { name: 'Close', exact: true }).click();
      await page.locator('[data-thread-id="running-thread"]').click();
      await expect(page.getByRole('textbox', { name: 'Follow-up task', exact: true })).toHaveCount(0);
      await expect(page.getByPlaceholder('Add a comment')).toHaveValue('Keep this draft for later.');
      await noSideScroll(page, viewport.width);
    });

    test('a queued request that is also stopping explains why there is no follow-up form', async ({ page }) => {
      const seen: Seen = { followups: [] };
      const threads = freshThreads();
      const row = threads.find((item) => item.id === 'queued-thread')!;
      row.stopping = true;
      row.job = { ...row.job, stopping: true };
      await openRequest(page, threads, seen, 'queued-thread', 'Queued request');
      await expect(page.getByText('You can add more once the agent has stopped.')).toBeVisible();
      await expect(page.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
      await expect(page.getByRole('textbox', { name: 'Follow-up task', exact: true })).toHaveCount(0);
      await noSideScroll(page, viewport.width);
    });

    test('a follow-up being typed keeps its text and caret across a re-render', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'running-thread', 'Running request');
      const field = page.getByPlaceholder('Add a comment');
      await field.fill('Half-written follow-up');
      await field.evaluate((el) => (el as HTMLTextAreaElement).setSelectionRange(5, 5));
      await page.getByRole('button', { name: 'Refresh', exact: true }).first().evaluate((el) => (el as HTMLButtonElement).click());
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
      const field = page.getByPlaceholder('Add a comment');
      await field.fill('Typed while storage is blocked');
      await page.getByRole('button', { name: 'Refresh', exact: true }).first().evaluate((el) => (el as HTMLButtonElement).click());
      await expect(field).toHaveValue('Typed while storage is blocked');
      await noSideScroll(page, viewport.width);
    });

    test('a queued request says when its agent is not available', async ({ page }) => {
      const waiting = 'Claude Code is not available right now. This starts when it is back.';
      const threads = freshThreads();
      threads.find((row) => row.id === 'queued-thread')!.job.waiting = waiting;
      await openRequest(page, threads, { followups: [] }, 'queued-thread', 'Queued request');
      await expect(page.locator('.thread-result').getByText(waiting)).toBeVisible();
      await expect(page.getByText('Factory will pick this up shortly')).toHaveCount(0);
      await capture(page, label, 'queued-agent-unavailable');
    });

    test('an answer the server refuses keeps its text and says why', async ({ page }) => {
      await openRequest(page, freshThreads(), { followups: [] }, 'ask-thread', 'Parser request');
      const message = 'No agent is available right now. Nothing was sent. Try again in a minute.';
      await page.route('**/ui/api/v1/threads/ask-thread/comments', (route) => route.fulfill({ status: 503, json: { error: { code: 'agent_unavailable', message } } }));
      const field = page.locator('#thread-comment');
      await field.fill('Keep the old grammar.');
      await page.getByRole('button', { name: 'Answer', exact: true }).click();
      await expect(page.locator('[data-message="error"]').filter({ hasText: message })).toBeVisible();
      await expect(field).toHaveValue('Keep the old grammar.');
    });

    test('a queued request reads Queued, never Working, and stopping it says it will not start', async ({ page }) => {
      const seen: Seen = { followups: [] };
      await openRequest(page, freshThreads(), seen, 'queued-thread', 'Queued request');
      await expect(page.locator('.thread-result .ticket-facts .status-chip')).toHaveText('Queued');
      const queuedCard = page.locator('article', { has: page.locator('[data-thread-id="queued-thread"]') }).locator('.ticket-state');
      await expect(queuedCard).toHaveText('Queued');
      await expect(queuedCard).toHaveCSS('color', await colour(page, 'muted'));
      await expect(page.locator('.thread-result .ticket-facts .status-chip')).toHaveCSS('color', await colour(page, 'muted'));
      await expect(page.locator('.decision-block [data-message="note"]')).toHaveCount(0);
      await expect(page.getByRole('textbox', { name: 'Follow-up task', exact: true })).toHaveCount(0);
      await capture(page, label, 'queued-followup-folded');
      await expect(page.getByPlaceholder('Add a comment')).toBeVisible();
      await capture(page, label, 'queued-followup-open');
      await page.getByRole('button', { name: 'Stop', exact: true }).click();
      await expect(page.getByText('The ticket will not start. Nothing is deleted, and you can send new instructions afterwards.')).toBeVisible();
      await capture(page, label, 'stop-queued-confirm');
      await noSideScroll(page, viewport.width);
    });
  });
}
