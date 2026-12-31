import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { visitPage } from './navigation.js';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
import { checkScreen, cropScreen } from './notebook-screens.js';
import { expectNoBannedNotebookWords } from './notebook-wording.js';

// The hand-off form on a notebook page, and a notebook job's request review, against mocked routes.
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.';
const task = 'List the questions the builder should answer before work starts.';
const leaveText = 'Your unsaved text stays in this tab until you save or discard it.';
const discardText = 'The text you typed here is removed.';
const handPrivacy = 'Your ticket and your notes are sent to the AI service.';
const notebookLimitation = 'Factory did not run checks because this is a notebook.';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

// serveFolder answers the notebook list and page routes the hand-off screen uses.
async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
  // The finished notebook job's result: one new page, with no regions to show.
  if (path === '/house-plan/results/notebook-job-1' || path === '/house-plan/results/hand-job-1') {
    return route.fulfill({ json: { kept: false, pages: [{ path: 'pages/notebook-j-questions.md', title: 'Questions for the builder', status: 'added', regions: [{ before_start: 1, before_end: 0, after_start: 1, after_end: 4, before: '', after: '# Questions\n\n- Who is the builder?' }] }], truncated: false } });
  }
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

type Posted = { body: { repository: string; task: string }; key: string };

// The admission the hand-off makes is recorded. The job is queued at first, then reports finished on the next check.
async function mockJobs(page: Page, posted: Posted[]) {
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] ?? '' });
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({
    json: { id: 'hand-job-1', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } },
  }));
}

async function openPage(page: Page, token?: string) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token ?? runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

test('a teammate can open Notebooks, edit and save a page, then hand it to an agent', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, (await fixture()).submitterToken);
  const content = pageText + ' Measure first.';
  let saved;
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages/plan.md', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    saved = route.request().postDataJSON();
    return route.fulfill({ json: { page: { ...pageInfo(), hash: sha(content), size: Buffer.byteLength(content) } } });
  });

  await page.getByLabel('Page text').fill(content.replace(/^# Renovation plan\n+/, ''));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved.' })).toBeVisible();
  expect(saved).toEqual({ content, base_hash: sha(pageText) });
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByLabel('Describe the work').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted.map(({ body }) => body)).toEqual([{ repository: 'house-plan', task }]);
});

test('a named mention needs confirmation and removes only the sent line', async ({ page }) => {
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async route => {
      const response = await route.fetch();
      const agents = [{ name: 'pi', label: 'Pi', ready: true }, { name: 'anthropic', label: 'Claude', ready: true, service_label: 'Anthropic' }];
      await route.fulfill({ response, json: { ...await response.json(), agents } });
    });
  }
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page);
  const area = page.getByLabel('Page text');
  await expect(area).toBeFocused();
  await expect(page.getByRole('button', { name: 'Edit page' })).toHaveCount(0);
  const draft = 'Notes\n@Claude Add questions\nKeep this too';
  await area.fill(draft);
  await area.press('ArrowUp');
  await area.press('End');
  await area.press('Enter');
  const prompt = page.getByPlaceholder('Describe the work');
  await expect(prompt).toBeFocused();
  await expect(prompt).toHaveValue('Add questions');
  await expect(page.locator('#hand-off-help')).toContainText('sent to Anthropic');
  await expectPageValue(area, draft);
  expect(posted).toHaveLength(0);
  await prompt.press('Enter');
  await expectPageValue(area, 'Notes\nKeep this too');
  expect(posted.map(post => post.body)).toEqual([{ repository: 'house-plan', task: 'Add questions', agent: 'anthropic' }]);
  await expect(page.locator('.review-after')).toContainText('Who is the builder?', { timeout: 10_000 });
});

test('a keyboard selection in the editor sends its original line and quote', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page);
  const area = page.getByLabel('Page text');
  await area.press('Control+a');
  await page.getByRole('button', { name: 'Assign this to an agent' }).click();
  await page.getByLabel('Describe the change').fill('Explain');
  await page.getByRole('button', { name: 'Send to the agent' }).click();
  await expect.poll(() => posted[0]?.body.task).toContain('Source lines: 3-3');
  expect(posted[0].body.task).toContain('> The kitchen needs new cabinets.');
});

async function openHandOff(page: Page) {
  await cropScreen(page, page.locator('.page-tools'), 'hand-to-agent', { dark: true });
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true, level: 2 })).toBeVisible();
}

for (const multiple of [false, true]) {
  test(multiple ? 'hand-off sends the selected agent' : 'hand-off names the only agent', async ({ page }) => {
    const agents = [{ name: 'codex', label: 'Codex', ready: true, service_label: 'OpenAI' }];
    if (multiple) agents.push({ name: 'pi', label: 'Pi', ready: true, service_label: 'Anthropic' });
    for (const path of ['**/ui/session', '**/ui/login']) {
      await page.route(path, async route => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...await response.json(), agents } });
      });
    }
    const posted: Posted[] = [];
    await mockJobs(page, posted);
    await openPage(page);
    await openHandOff(page);
    const form = page.getByRole('form', { name: 'Assign to an agent' });
    if (multiple) {
      const picker = form.getByRole('button', { name: /^Assign to:/ });
      const pick = async (name: string) => { await picker.click(); await page.getByRole('menuitemradio', { name, exact: true }).click(); };
      await expect(picker).toHaveAccessibleName('Assign to: Any agent');
      await expect(form.locator('#hand-off-help')).toContainText('sent to the AI service');
      await pick('Pi');
      await expect(form.locator('#hand-off-help')).toContainText('sent to Anthropic');
      await pick('Codex');
      await expect(form.locator('#hand-off-help')).toContainText('sent to OpenAI');
    } else {
      // The one agent is a face and a name, not a control. Screen readers also hear what it is.
      await expect(form.locator('.hand-agent')).toContainText('Assign to: ');
      await expect(form.getByText('Codex')).toBeVisible();
      await expect(form.getByRole('button', { name: /^Assign to:/ })).toHaveCount(0);
    }
    await expect(form.locator('.agent-face')).toHaveAttribute('title', 'Codex');
    await form.getByLabel('Describe the work').fill(task);
    await form.getByRole('button', { name: 'Send to the agent' }).click();
    await expect.poll(() => posted[0]?.body).toEqual({ repository: 'house-plan', task, ...(multiple ? { agent: 'codex' } : {}) });
  });
}

test('the request and Send fit on the first phone screen', async ({ page }) => {
  await openPage(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await openHandOff(page);
  await expect(page.getByLabel('Describe the work')).toBeInViewport({ ratio: 1 });
  await expect(page.getByRole('button', { name: 'Send to the agent', exact: true })).toBeInViewport({ ratio: 1 });
  // The page stays readable below the request, so the person still sees what they are asking about.
  const panel = await page.locator('.hand-off').boundingBox();
  // The title stays above the request, next to its buttons.
  const title = await page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 }).boundingBox();
  expect(title!.y + title!.height).toBeLessThanOrEqual(panel!.y);
  const text = page.getByLabel('Page text');
  await expectPageValue(text, /kitchen/);
  await expect(text).toBeInViewport();
  const area = await text.boundingBox();
  expect(area!.y).toBeGreaterThanOrEqual(panel!.y + panel!.height);
});

test('on a wide screen the request opens below the title bar and the page text stays below it', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openPage(page);
  const title = page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 });
  const before = await title.boundingBox();
  await openHandOff(page);
  // openHandOff takes screenshots, which leaves the window at a phone's size.
  await page.setViewportSize({ width: 1280, height: 900 });
  expect((await title.boundingBox())!.height).toBe(before!.height);
  const panel = await page.locator('.hand-off').boundingBox();
  expect(panel!.y).toBeGreaterThanOrEqual(before!.y + before!.height);
  const area = await page.getByLabel('Page text').boundingBox();
  expect(area!.y).toBeGreaterThanOrEqual(panel!.y + panel!.height);
});

test('the hand-off names the configured AI service', async ({ page }) => {
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      const agents = [{ name: 'codex', label: 'Codex', ready: true, service_label: 'OpenAI' }];
      await route.fulfill({ response, json: { ...await response.json(), agents } });
    });
  }
  await openPage(page);
  await openHandOff(page);
  await expect(page.locator('#hand-off-help')).toContainText('sent to OpenAI');
});

test('the hand-off form explains what the agent may read and what is sent, and sends one job to this notebook', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page);
  await openHandOff(page);
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  await expect(form.getByLabel('Describe the work')).toBeVisible();
  const help = page.locator('#hand-off-help');
  await expect(help).toHaveText(handPrivacy);
  expect((await form.textContent())?.match(/the AI service/g)).toHaveLength(1);
  await checkScreen(page, 'hand-off-form');
  const send = form.getByRole('button', { name: 'Send to the agent', exact: true });
  await expect(send).toBeDisabled();
  await form.getByLabel('Describe the work').fill(task);
  await send.click();
  await expect.poll(() => posted).toHaveLength(1);
  expect(posted[0].body).toEqual({ repository: 'house-plan', task });
  expect(posted[0].key).toMatch(/^[0-9a-f-]{36}$/);
  const status = page.getByRole('region', { name: 'Sent to the agent', exact: true });
  await expect(status).toContainText('Queued');
  await expect(page.locator('.page-agent.live')).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Describe the work' })).toHaveCount(0);
  // The job is checked again while it is queued, so the finished state appears without a reload.
  await expect(status).toContainText('Ready to review', { timeout: 10_000 });
  await expect(status.getByRole('link')).toHaveAttribute('href', '#threads-title');
  await expectNoBannedNotebookWords(page);
});

const compareInstruction = 'Compare the options in these notes against what matters in the question. Put the result in a Markdown table with one row per option and a Source column that links where each fact came from. Then add a short recommendation under the table, and say what you could not check.';
const compareShotDir = resolve(process.cwd(), '..', '.local', 'compare-options-shots');

test('the Compare options quick start fills an empty hand-off box, and sends nothing', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page);
  await openHandOff(page);
  await page.getByRole('button', { name: 'Ticket options', exact: true }).click();
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  const box = form.getByLabel('Describe the work');
  await expect(box).toHaveAttribute('placeholder', 'Describe the work');
  await expect(form.getByRole('button', { name: /question/i })).toHaveCount(0);
  await form.getByRole('button', { name: 'Compare options', exact: true }).click();
  await expect(box).toHaveValue(compareInstruction);
  await expect(box).toBeFocused();
  await expect(form.getByRole('button', { name: 'Compare options', exact: true })).toBeDisabled();
  expect(posted).toHaveLength(0);
});

test('the Compare options quick start is disabled while the hand-off box has text, and keeps that text', async ({ page }) => {
  await mockJobs(page, []);
  await openPage(page);
  await openHandOff(page);
  await page.getByRole('button', { name: 'Ticket options', exact: true }).click();
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  const box = form.getByLabel('Describe the work');
  await box.fill(task);
  const quick = form.getByRole('button', { name: 'Compare options', exact: true });
  await expect(quick).toBeDisabled();
  await expect(quick).toHaveAccessibleDescription('Clear the box first to use this.');
  await expect(box).toHaveValue(task);
});

test('the Compare options quick start fits at 390 and 1280, in light and dark', async ({ page }) => {
  await mockJobs(page, []);
  await openPage(page);
  await openHandOff(page);
  await page.getByRole('button', { name: 'Ticket options', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Compare options', exact: true })).toBeVisible();
  await checkScreen(page, 'compare-options-hand-off', { dark: true, dir: compareShotDir });
});

test('unsent hand-off text asks before leaving the page, and Cancel asks before discarding it', async ({ page }) => {
  await mockJobs(page, []);
  await openPage(page);
  await openHandOff(page);
  await page.getByLabel('Describe the work').fill('A question not yet sent.');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  const discard = page.getByRole('dialog', { name: 'Discard your text?', exact: true });
  await expect(discard).toContainText(discardText);
  await expect(discard.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
  await discard.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(discard).toHaveCount(0);
  await expect(page.getByLabel('Describe the work')).toHaveValue('A question not yet sent.');
  // Escape in the hand-off asks the same question; Escape again closes only that confirm.
  await page.getByLabel('Describe the work').press('Escape');
  await expect(discard).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(discard).toHaveCount(0);
  await expect(page.getByLabel('Describe the work')).toBeFocused();
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText(leaveText);
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(leave).toHaveCount(0);
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
});

test('a failed hand-off says so in plain words and keeps the text', async ({ page }) => {
  await page.route('**/ui/api/v1/threads', (route) => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Factory is not ready to start work yet.' } } }));
  await openPage(page);
  await openHandOff(page);
  await page.getByLabel('Describe the work').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Factory is not ready to start work yet.');
  await expect(page.getByLabel('Describe the work')).toHaveValue(task);
});

// notebookJob is a finished job on a notebook, as the Worker records it: no checks, the notebook limitation, and
// one changed page. It has no pull request, because a notebook is not a code project.
const notebookJob = {
  id: 'notebook-job-1',
  status: 'succeeded',
  created_at: created,
  updated_at: created,
  specification: { repository: 'house-plan', task },
  reply: 'Added a page of questions for the builder.',
  download: false,
  changes: [{ path: 'pages/notebook-j-questions.md', added: 4, deleted: 0, preview: '@@ -0,0 +1,4 @@\n+# Questions\n+\n+- Who is the builder?\n+' }],
  verification: { checks: [], limitations: [notebookLimitation] },
  // The Worker publishes a folder result for every folder job, notebooks included.
  folder_result: { project: 'house-plan', branch: 'factory/ab12cd34', applied: false, undone: false },
};

// openNotebookJob opens the request that holds the notebook job, signed in with the given token.
async function openNotebookJob(page: Page, token: string, job: object = notebookJob, status = 'done') {
  const thread = { id: 'notebook-thread', status, created_at: created, updated_at: created };
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${thread.id}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Your tickets' })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${thread.id}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

// expectNoCodeWording checks that a notebook job's review shows no code-project result or check wording.
async function expectNoCodeWording(review: Locator) {
  await expect(review.getByText('no tests or checks ran')).toHaveCount(0);
  await expect(review.getByText('No pull request was opened')).toHaveCount(0);
  await expect(review.getByText('What to do next')).toHaveCount(0);
  await expect(review.getByText(notebookLimitation)).toHaveCount(0);
  await expect(review.getByRole('button', { name: 'Check this work', exact: true })).toHaveCount(0);
  await expect(review.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await expect(review.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(0);
  await expect(review.locator('.folder-result')).toHaveCount(0);
}

test('a notebook job shows the review wording and hides the code-check and pull request notes', async ({ page }) => {
  await openNotebookJob(page, (await fixture()).submitterToken);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(review.getByRole('button', { name: 'Approve these changes', exact: true })).toBeVisible();
  await review.locator('.request-details > summary').click();
  await expect(review.getByText('Notes: house-plan', { exact: true })).toBeVisible();
  await expect(review.getByRole('heading', { name: 'What changed', exact: true })).toHaveCount(0);
  await expect(review.locator('.check-mark')).toHaveCount(0);
  await expectNoCodeWording(review);
  await expectNoBannedNotebookWords(page, '.thread-result');
  await checkScreen(page, 'notebook-job', { tap: false, scope: '.thread-result' });
});

test('an operator sees a notebook job as a notebook while it runs, with no folder result or code wording', async ({ page }) => {
  const runningJob = { ...notebookJob, status: 'running', verification: undefined, changes: undefined, reply: undefined };
  await openNotebookJob(page, (await fixture()).token, runningJob, 'in_progress');
  const review = page.locator('.thread-result');
  await review.locator('.request-details > summary').click();
  await expect(review.getByText('Notes: house-plan', { exact: true })).toBeVisible();
  await expectNoCodeWording(review);
  await expectNoBannedNotebookWords(page, '.thread-result');
});

test('an operator sees the notebook review wording on a finished notebook job', async ({ page }) => {
  await openNotebookJob(page, (await fixture()).token);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(review.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li')).toHaveCount(1);
  await expect(review.getByRole('heading', { name: 'What changed', exact: true })).toHaveCount(0);
  await review.locator('.request-details > summary').click();
  await expect(review.getByText('Notes: house-plan', { exact: true })).toBeVisible();
  await expectNoCodeWording(review);
  await expectNoBannedNotebookWords(page, '.thread-result');
});

test('a notebook job keeps Details with its job ID, so a failed job can still be traced', async ({ page }) => {
  await openNotebookJob(page, (await fixture()).token);
  const review = page.locator('.thread-result');
  await expect(review.locator('details.technical-details summary', { hasText: 'Details' })).toBeVisible();
  await expect(review.locator('details.technical-details .job-id')).toHaveText(`ID ${notebookJob.id}`);
});

test('a retried hand-off sends the same idempotency key, so a lost reply cannot queue a second job', async ({ page }) => {
  const posted: Posted[] = [];
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] ?? '' });
    if (posted.length === 1) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Factory is not ready to start work yet.' } } });
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({ json: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created } }));
  await openPage(page);
  await openHandOff(page);
  await page.getByLabel('Describe the work').fill(task);
  const send = page.getByRole('button', { name: 'Send to the agent', exact: true });
  await send.click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Factory is not ready to start work yet.');
  await send.click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted).toHaveLength(2);
  expect(posted[1].key).toBe(posted[0].key);
  expect(posted[0].key).toMatch(/^[0-9a-f-]{36}$/);
});

// A finished hand-off takes more instructions in the same Thread. The follow-up is queued on its own job, and the
// form goes away while that job is queued, so no second send can be made against an unsettled hand-off.
test('a finished hand-off takes more instructions in the same thread, and the follow-up is checked again', async ({ page }) => {
  const follow: Posted[] = [];
  const more = 'Add a page with the builder questions.';
  let followJob = 'queued';
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({
    json: { id: 'hand-job-1', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } },
  }));
  await page.route('**/ui/api/v1/threads/hand-thread-1/jobs', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    follow.push({ body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] ?? '' });
    return route.fulfill({ status: 202, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-2', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task: more } }, replayed: false } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-2', (route) => route.fulfill({
    json: { id: 'hand-job-2', status: followJob, created_at: created, updated_at: created, specification: { repository: 'house-plan', task: more } },
  }));
  await openPage(page);
  await openHandOff(page);
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  await form.getByLabel('Describe the work').fill(task);
  await form.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  const status = page.getByRole('region', { name: 'Sent to the agent', exact: true });
  await expect(status).toContainText('Ready to review', { timeout: 10_000 });
  await status.locator('summary').click();
  const more_form = status.getByRole('form', { name: 'Send more instructions on this hand-off', exact: true });
  await expect(more_form).toBeVisible();
  await checkScreen(page, 'follow-up-form', { tap: false, dark: true });
  await cropScreen(page, more_form, 'follow-up-form', { dark: true });
  await more_form.getByLabel('Describe the change').fill(more);
  await more_form.getByRole('button', { name: 'Send more instructions', exact: true }).click();
  await expect.poll(() => follow).toHaveLength(1);
  expect(follow[0].body).toEqual({ repository: 'house-plan', task: more });
  expect(follow[0].key).toMatch(/^[0-9a-f-]{36}$/);
  await expect(status).toContainText('Queued');
  await expect(status.getByRole('form', { name: 'Send more instructions on this hand-off', exact: true })).toHaveCount(0);
  followJob = 'succeeded';
  await expect(status).toContainText('Ready to review', { timeout: 10_000 });
  await status.locator('summary').click();
  await expect(status.getByRole('form', { name: 'Send more instructions on this hand-off', exact: true })).toBeVisible();
});
