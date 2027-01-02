import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';
import { expectNoBannedNotebookWords } from './notebook-wording.js';
import { noteChange, noteReview, receipt, type NoteChange } from './note-result.js';

// The review of an agent's result in notes, against a mock that answers as the server does and keeps the decision.
const jobID = 'review-job-1';
const created = '2026-12-10T09:00:00Z';
const task = 'Add the builder questions and the kitchen sink to the plan.';
const reviewHash = `#notebook/house-plan/result/${jobID}`;
const askThread = 'review-thread';
const askJobID = 'review-job-2';
const askShots = resolve(process.cwd(), '..', '.local', 'ask-changes-shots');
const askShotsOn = Boolean(process.env.ASK_CHANGES_SHOTS);
const askInstruction = 'Compare these two mortgages again with a 25-year term.';
const askSent = 'Sent. When the new result is ready, find it on the Board.';
const finishedWords = "This ticket is finished, so it can't take more changes. Start a new ticket from the note.";
const reviewHandOff = { notebook: 'house-plan', job_id: jobID, thread_id: askThread, status: 'succeeded', changes_waiting: true, request: task };
const reviewShots = resolve(process.cwd(), '..', '.local', 'notebooks-f1');
const notebookLimitation = 'Factory did not run checks because this is a notebook.';
const keptNotice = 'Notes saved';
const goneMessage = 'This result is no longer saved. It may have been discarded.';
const loadFailure = "Factory couldn't load this review. Try again.";

type Refusal = { status: number; code: string; message: string };
type Mock = {
  trust?: { agent: string; run?: { service_label: string; isolation: string }; checks_skipped: boolean };
  result?: ReturnType<typeof receipt>;
  // open keeps the ticket open after Confirm, as when something else on it waits.
  open?: boolean;
  calls: string[];
  decide?: Refusal;
  load?: Refusal;
  delayMs?: number;
  pages: NoteChange[];
  // handOffs is the hand-off list the review reads to find its Thread. ask refuses a follow-up request; asks records each one.
  handOffs?: object[];
  working?: Refusal;
  ask?: Refusal;
  asks: { key: string; body: unknown }[];
};

// freshMock is a result with a new, a changed and a removed note.
const freshMock = (): Mock => ({ calls: [], asks: [], pages: [
  noteChange('Questions for the builder', null, '# Questions for the builder\n\n- Who is the builder?\n- [ ] Agree who decides'),
  noteChange('Renovation plan', 'The kitchen needs new cabinets.', 'The kitchen needs new cabinets and a sink.'),
  noteChange('Old notes', 'Measure the hallway.\nCheck the boiler.', null),
] });
const planMock = (before: string, after: string): Mock => ({ ...freshMock(), pages: [noteChange('Renovation plan', before, after)] });

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

const pixel = Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64');

// serveNotebook answers the notebook list and the one result's routes.
async function serveNotebook(route: Route, mock: Mock) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts.length === 0) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (parts[0] === 'working') {
    if (mock.working) return route.fulfill({ status: mock.working.status, json: { error: { code: mock.working.code, message: mock.working.message } } });
    return route.fulfill({ json: { hand_offs: mock.handOffs ?? [], more: false } });
  }
  if (parts[0] !== 'house-plan' || parts[1] !== 'results' || parts[2] !== jobID) {
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This result is not in this notebook.' } } });
  }
  const action = parts[3] ?? '';
  if (action === 'pictures') return route.fulfill({ body: pixel, contentType: 'image/gif' });
  mock.calls.push(action || 'review');
  const refusal = action ? mock.decide : mock.load;
  // A slow answer keeps the action in progress, so a second click can land while it is busy.
  if (action && mock.delayMs) await new Promise((resolve) => setTimeout(resolve, mock.delayMs));
  // A load with no code answers with the raw message as plain text, which is not an error body the page can read.
  if (refusal && !refusal.code) return route.fulfill({ status: refusal.status, contentType: 'text/plain', body: refusal.message });
  if (refusal) return route.fulfill({ status: refusal.status, json: { error: { code: refusal.code, message: refusal.message } } });
  if (action) return route.fulfill({ json: mock.result = receipt(route) });
  return route.fulfill({ json: noteReview(mock.pages, { ...mock.trust, kept: !!mock.result?.kept, result: mock.result }) });
}

// serveAsk records each follow-up sent on the Thread, with its Idempotency-Key, and refuses it while mock.ask is set.
async function serveAsk(route: Route, mock: Mock) {
  const request = route.request();
  mock.asks.push({ key: request.headers()['idempotency-key'] ?? '', body: request.postDataJSON() });
  if (mock.ask) return route.fulfill({ status: mock.ask.status, json: { error: { code: mock.ask.code, message: mock.ask.message } } });
  return route.fulfill({ status: 201, json: { thread: { id: askThread }, job: { id: askJobID, status: 'queued' } } });
}

const confirm = (page: Page) => page.getByRole('button', { name: 'Confirm', exact: true });

// openResult signs in and opens the result's own review page.
async function openResult(page: Page, mock: Mock) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate((hash) => { window.location.hash = hash; }, reviewHash);
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: /^Loading/ })).toHaveCount(0);
}

// The request holding the notebook job, as the Worker records it: no checks, the notebook limitation and one new page.
const notebookJob = {
  id: jobID,
  status: 'succeeded',
  created_at: created,
  updated_at: created,
  specification: { repository: 'house-plan', task },
  reply: 'Added a page of questions and a sink note.',
  download: false,
  changes: [{ path: 'pages/questions.md', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+# Questions for the builder\n' }],
  verification: { checks: [], limitations: [notebookLimitation] },
  folder_result: { project: 'house-plan', branch: `factory/${jobID.slice(0, 8)}`, applied: false, undone: false },
};

// openThread signs in with the given token and opens the request holding the job.
async function openThread(page: Page, token: string, mock: Mock, job: object = notebookJob) {
  const runtime = await fixture();
  const thread = { id: askThread, title: task, status: 'done', created_at: created, updated_at: created,
    get completed_at() { return mock.result?.kept && !mock.open ? created : undefined; },
  };
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${thread.id}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route(`**/ui/api/v1/threads/${thread.id}/complete`, (route) => { mock.open = false; return route.fulfill({ json: { thread, jobs: [job] } }); });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Your tickets' })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${thread.id}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

test('a picture in changed text is the one each version has', async ({ page }) => {
  await openResult(page, planMock('![Pine](Shelf.gif)', '![Oak](Shelf.gif)'));
  await expect(page.locator('.review-block:not(.review-after)').getByAltText('Pine')).toHaveAttribute('src', /\/pictures\/before\/Shelf\.gif/);
  await expect(page.locator('.review-after').getByAltText('Oak')).toHaveAttribute('src', /\/pictures\/after\/Shelf\.gif/);
});

test('a link with no words shows its address', async ({ page }) => {
  await openResult(page, planMock('See the costs.', 'See [](budget.md) and [](notes.txt).'));
  const after = page.locator('.review-after');
  await expect(after.getByRole('link', { name: 'budget.md' })).toBeVisible();
  await expect(after).toContainText('and notes.txt.');
});

test('a change in the middle of a page keeps its dividers', async ({ page }) => {
  await openResult(page, planMock('Start\n\nEnd', 'Start\n\nless\n\n---\n\nmore\n\nEnd'));
  const after = page.locator('.review-after');
  await expect(after).toContainText('more');
  await expect(after.locator('hr')).toHaveCount(1);
});

test('a page link in a result opens that page of the notebook', async ({ page }) => {
  const budget = { file: 'budget.md', title: 'Budget', hash: 'a'.repeat(64), size: 9, updated_at: created };
  await openResult(page, planMock('The kitchen costs money.', 'The kitchen costs are in [the budget](budget.md).'));
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/pages')) return route.fulfill({ json: { pages: [budget], truncated: false, skipped: [] } });
    if (path.endsWith('/pages/budget.md')) return route.fulfill({ json: { page: budget, content: '# Budget\n' } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
  });
  await page.getByRole('list', { name: 'Changed notes', exact: true }).getByRole('link', { name: 'the budget' }).click();
  await expect(page).toHaveURL(/#notebook\/house-plan\/budget\.md$/);
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
});

test('the review shows new, changed and removed notes as readable text', async ({ page }) => {
  await openResult(page, freshMock());
  const list = page.getByRole('list', { name: 'Changed notes', exact: true });
  const note = (title: string) => list.locator(':scope > li').filter({ has: page.getByRole('heading', { name: title, exact: true }) });
  await expect(list.getByText('3 changes', { exact: true })).toBeVisible();
  const added = note('Questions for the builder');
  await expect(added.locator('.review-after')).toContainText('After');
  await expect(added).toContainText('Who is the builder?');
  await expect(added).not.toContainText('- Who is the builder?');
  await expect(added.getByRole('listitem').filter({ hasText: 'Agree who decides' }).getByRole('img', { name: 'Not done', exact: true })).toBeVisible();
  await expect(added).not.toContainText('[ ]');
  // The words that changed are marked for the eye and named for a screen reader.
  const changed = note('Renovation plan');
  await expect(changed.locator('ins')).toContainText('Added: ');
  await expect(changed.locator('ins')).toContainText('and a sink');
  const removed = note('Old notes');
  await expect(removed.locator('.review-block')).toContainText('Before');
  await expect(removed).toContainText('Check the boiler.');
  await expect(removed.getByRole('button')).toHaveText(['Remove', 'Keep note']);
  await expect(page.locator('.review code, .review pre')).toHaveCount(0);
  await checkScreen(page, 'review', { dir: reviewShots });
});

test('Confirm saves the result at once and says so', async ({ page }) => {
  const mock = freshMock();
  await openResult(page, mock);
  await confirm(page).click();
  const notice = page.locator('[data-message="note"]').filter({ hasText: keptNotice });
  await expect(notice).toBeVisible();
  await expect(notice).toBeFocused();
  expect(mock.calls).toEqual(['review', 'decide']);
  expect(mock.result!.decisions.map(({ id, pick }) => [id, pick])).toEqual(mock.pages.map(({ id }) => [id, 'keep']));
  await expect(confirm(page)).toHaveCount(0);
  await expect(page.locator('.review').getByRole('button')).toHaveCount(0);
  await checkScreen(page, 'kept', { dir: reviewShots });
});

test('a result that is no longer saved says so in plain words', async ({ page }) => {
  await openResult(page, { ...freshMock(), load: { status: 404, code: 'not_found', message: 'Not found.' } });
  await expect(page.getByText(goneMessage, { exact: true })).toBeVisible();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  await expect(confirm(page)).toHaveCount(0);
});

test('Confirm finishes the ticket, also on its card', async ({ page }) => {
  // Stop the five-second poll. The action itself must update both views.
  await page.clock.install({ time: new Date(created) });
  await page.clock.pauseAt(new Date(Date.parse(created) + 60000));
  await openThread(page, (await fixture()).submitterToken, freshMock());
  const review = page.locator('.thread-result');
  const status = review.locator('.status-chip').first();
  await expect(status).toContainText('Ready to review');
  await confirm(page).click();
  await expect(status).toContainText('Done');
  await expect(page.locator(`[data-lane="done"] [data-thread-id="${askThread}"]`)).toHaveCount(1);
});

test('a ticket that stays open after Confirm offers Complete', async ({ page }) => {
  await openThread(page, (await fixture()).submitterToken, { ...freshMock(), open: true });
  const review = page.locator('.thread-result');
  const complete = review.getByRole('button', { name: 'Complete', exact: true });
  await expect(confirm(page)).toBeVisible();
  await expect(complete).toHaveCount(0);
  await confirm(page).click();
  await complete.click();
  await expect(review.locator('.status-chip').first()).toContainText('Done');
  await expect(complete).toHaveCount(0);
});

test('a submitter can review their own hand-off and choose what to keep', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  await openThread(page, runtime.submitterToken, mock);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(confirm(page)).toBeVisible();
  await expect(review.getByRole('button', { name: 'Drop', exact: true })).toHaveCount(2);
  await checkScreen(page, 'submitter-view', { tap: false, scope: '.thread-result', dir: reviewShots });
});

test('an operator sees the review on the request, and can open it on its own page', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  await openThread(page, runtime.token, mock);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(review.getByRole('list', { name: 'Changed notes', exact: true }).locator('.review-page')).toHaveCount(3);
  await expect(review.getByRole('heading', { name: 'What changed', exact: true })).toHaveCount(0);
  await expect(review.getByText('Details', { exact: true })).toHaveCount(1);
  await expect(review.getByRole('heading', { name: 'How it was checked', exact: true })).toHaveCount(0);
  await review.getByRole('link', { name: 'Open this review on its own page', exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`#notebook/house-plan/result/${jobID}$`));
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  await expectNoBannedNotebookWords(page);
});

for (const applied of [false, true]) {
  test(`a code project job shows its folder result with ${applied ? 'Undo once applied' : 'Approve before it is applied'}, and no notebook review`, async ({ page }) => {
    const mock = freshMock();
    const runtime = await fixture();
    const codeJob = {
      id: 'code-job-1',
      status: 'succeeded',
      created_at: created,
      updated_at: created,
      specification: { repository: 'site', task: 'Fix the contact form.' },
      reply: 'Fixed the contact form.',
      download: false,
      changes: [{ path: 'src/contact.js', added: 2, deleted: 1, preview: '@@ -1 +1,2 @@\n-old\n+new\n+more\n' }],
      verification: { checks: [], limitations: [] },
      folder_result: { project: 'site', branch: 'factory/code-job', can_approve: !applied, applied, undone: false },
    };
    await openThread(page, runtime.token, mock, codeJob);
    const thread = page.locator('.thread-result');
    await expect(thread.getByRole('img', { name: applied ? 'The changes are now in “site”.' : 'The changes are kept apart from “site” until someone approves them.', exact: true })).toBeVisible();
    await expect(thread.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(applied ? 0 : 1);
    await expect(thread.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(applied ? 1 : 0);
    await expect(thread.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toHaveCount(0);
    expect(mock.calls).toEqual([]);
  });
}

test('Confirm refused because the notebook is full shows the server message and keeps nothing', async ({ page }) => {
  const mock = freshMock();
  mock.decide = { status: 409, code: 'notebook_full', message: 'This notebook is full (200 pages).' };
  await openResult(page, mock);
  await confirm(page).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('This notebook is full (200 pages).');
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toHaveCount(0);
});

test('a review that fails to load says so and retries when asked', async ({ page }) => {
  const mock = freshMock();
  mock.load = { status: 503, code: '', message: 'service unavailable' };
  await openResult(page, mock);
  await expect(page.locator('[data-message="error"]')).toHaveText(loadFailure);
  mock.load = undefined;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(confirm(page)).toBeVisible();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
});

test('an answer the page cannot read shows the plain load failure, not a raw error', async ({ page }) => {
  const mock = freshMock();
  mock.load = { status: 500, code: '', message: '<html>internal error</html>' };
  await openResult(page, mock);
  await expect(page.locator('[data-message="error"]')).toHaveText(loadFailure);
  await expect(page.getByText('internal error')).toHaveCount(0);
});

test('a double click on Confirm sends one request', async ({ page }) => {
  const mock = freshMock();
  mock.delayMs = 400;
  await openResult(page, mock);
  await confirm(page).dblclick();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  expect(mock.calls.filter((call) => call === 'decide')).toHaveLength(1);
});

// askRoutes answers the follow-up route of the review's Thread for one page.
async function askRoutes(page: Page, mock: Mock) {
  await page.route(`**/ui/api/v1/threads/${askThread}/jobs`, (route) => serveAsk(route, mock));
}

const sandboxed = { agent: 'Claude Code', run: { service_label: 'Anthropic', isolation: 'sandbox' }, checks_skipped: true };

test('review names the agent and service and explains the skipped checks', async ({ page }) => {
  await openResult(page, { ...freshMock(), trust: sandboxed });
  const line = page.locator('.review .trust-line');
  await expect(line.getByRole('img', { name: 'Claude Code' })).toBeVisible();
  await expect(line).toContainText('Anthropic');
  await expect(line.getByRole('img', { name: 'Sandboxed on your server', exact: true })).toBeVisible();
  await expect(page.locator('.review .check-mark')).toHaveText('No automatic checks');
  await expect(page.locator('.review')).not.toContainText(/passed/i);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    // Buttons fade between theme colours; check contrast only once the fade has finished.
    await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
  }
});

test('older reviews omit unknown run details', async ({ page }) => {
  await openResult(page, { ...freshMock(), trust: { agent: 'Pi', checks_skipped: true } });
  const line = page.locator('.review .trust-line');
  await expect(line.getByRole('img', { name: 'Pi' })).toBeVisible();
  await expect(line).not.toContainText(/without a sandbox|Anthropic/i);
  await expect(page.locator('.review .run-place')).toHaveCount(0);
});

test('review decisions fit on the first phone screen before the end of the changes', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = freshMock();
  // Keep the review longer than one screen even with compact spacing.
  mock.pages.splice(1, 0, ...['plumber', 'builder', 'painter', 'tiler', 'roofer', 'joiner', 'glazier', 'surveyor', 'plasterer']
    .map((trade) => noteChange(`Questions for the ${trade}`, null, mock.pages[0].proposed)));
  mock.handOffs = [reviewHandOff];
  mock.trust = sandboxed;
  await openResult(page, mock);
  await expect(page.locator('.trust-line')).toBeInViewport({ ratio: 1 });
  for (const name of ['Confirm', 'Review options']) {
    await expect(page.getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 });
  }
  await expect(page.locator('.review-page').first().getByRole('heading').first()).toBeInViewport({ ratio: 1 });
  await expect(page.locator('.review-page').last()).not.toBeInViewport();
  await expect(page.locator('.phone-bar')).toBeHidden();
  await expect(page.locator('.selection-action')).toBeHidden();
  expect((await page.locator('.review-actions').boundingBox())!.height).toBeLessThanOrEqual(68);
});

test('the sticky bar leaves the last change and the form visible on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await openResult(page, mock);
  const bar = page.locator('.review-actions');
  const ask = bar.getByRole('button', { name: 'Review options' });
  await expect(ask).toBeVisible();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  const last = page.locator('.review-page').last();
  await expect(last).toBeInViewport({ ratio: 1 });
  const top = (await bar.boundingBox())!.y;
  for (const content of [last, last.locator('.review-block')]) {
    const box = (await content.boundingBox())!;
    expect(box.y + box.height).toBeLessThanOrEqual(top);
  }
  await ask.click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const form = page.getByRole('form', { name: 'Change this' });
  await expect(form).toBeInViewport({ ratio: 1 });
  const actions = (await bar.boundingBox())!;
  expect(actions.y + actions.height).toBeLessThanOrEqual((await form.boundingBox())!.y);
});

test('an operator can send back on an open result, and the change goes to the same Thread', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  const ask = page.getByRole('button', { name: 'Change this', exact: true });
  await expect(ask).toBeVisible();
  await expect(confirm(page)).toBeVisible();
  await ask.click();
  const field = page.getByLabel('What should change?', { exact: true });
  await expect(field).toBeFocused();
  await field.fill(askInstruction);
  await checkScreen(page, 'ask-open', { shoot: askShotsOn, dir: askShots });
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await expect(page.getByLabel('What should change?', { exact: true })).toHaveCount(0);
  await expect(confirm(page)).toBeVisible();
  expect(mock.asks).toHaveLength(1);
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
  expect(mock.asks[0].key).not.toBe('');
  await checkScreen(page, 'ask-sent', { shoot: askShotsOn, dir: askShots });
});

test('Cancel closes the change form and returns focus to Change this', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.getByLabel('What should change?', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toBeFocused();
  expect(mock.asks).toHaveLength(0);
});

test('a refused change keeps its text, and an identical retry reuses the same Idempotency-Key', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  mock.ask = { status: 503, code: 'queue_full', message: 'Job queue is full.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const field = page.getByLabel('What should change?', { exact: true });
  await field.fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Job queue is full.' })).toBeVisible();
  await expect(field).toHaveValue(askInstruction);
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
  delete mock.ask;
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks).toHaveLength(2);
  expect(mock.asks[1].key).toBe(mock.asks[0].key);
  expect(mock.asks[1].body).toEqual(mock.asks[0].body);
});

test('a result that is kept no longer offers Change this', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await confirm(page).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  expect(mock.asks).toHaveLength(0);
});

test('the review on a request offers Change this to the operator', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  await askRoutes(page, mock);
  await openThread(page, runtime.token, mock);
  const review = page.locator('.thread-result');
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await review.locator('.review-actions').getByRole('button', { name: 'Change this', exact: true }).click();
  await review.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await review.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(review.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
});

test('a submitter can send back on their own request review', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  const runtime = await fixture();
  await askRoutes(page, mock);
  await openThread(page, runtime.submitterToken, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.locator('.thread-result .review-actions').getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
});

test('a follow-up refused because the request is finished says so in plain words and keeps the text', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  mock.ask = { status: 409, code: 'thread_closed', message: 'Thread is already completed.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const field = page.getByLabel('What should change?', { exact: true });
  await field.fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: finishedWords })).toBeVisible();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Thread' })).toHaveCount(0);
  await expect(field).toHaveValue(askInstruction);
  expect(mock.asks).toHaveLength(1);
});

test('Confirm after a sent change shows no Sent line, and reopening the form clears it', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await confirm(page).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
  await expect(page.getByText(askSent, { exact: false })).toHaveCount(0);
});

test('reopening Change this after a sent change clears the Sent line', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await expect(page.getByLabel('What should change?', { exact: true })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
});

test('a result with no matching hand-off in the hand-off list offers no Change this, and Confirm still works', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [{ ...reviewHandOff, job_id: 'other-job-9' }];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  await expect(confirm(page)).toBeVisible();
  expect(mock.asks).toHaveLength(0);
});

test('a failed hand-off lookup offers no Change this, and the review still loads', async ({ page }) => {
  const mock = freshMock();
  mock.working = { status: 503, code: 'working_unavailable', message: 'Could not read what is being worked on. Try again.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  await expect(confirm(page)).toBeVisible();
  expect(mock.asks).toHaveLength(0);
});
