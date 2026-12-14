import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { mockAISetup } from './ai-setup-mocks.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// Once the AI model is ready and the operator has no requests, Factory offers one ready-made request to the practice
// project local. The session's projects, readiness, notebooks, goals and requests are mocked; no model is called.
const offerName = 'Try Factory with a practice task';
const offerText = 'Send this ready-made task to the empty practice project and watch Factory work on it. You can change the words first. Nothing of yours is changed.';
const projectLine = 'Project: Practice project (empty)';
const readyTask = 'Add a short welcome note to a new file called README.md.';
const editedTask = 'Add a short welcome note to a new file called README.md, signed by the team.';
const sendButton = 'Send a first request';
const sentLine = 'Sent. Factory will start shortly; progress shows here.';
const notReadyLine = 'Factory is starting up or busy. Nothing was sent. Try again.';
const created = '2026-12-14T09:00:00Z';
const shots = process.env.FIRST_REQUEST_SHOT_DIR;

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

// mockRequests starts with the given requests and adds the one the page sends, as the server would. refusals answers
// that many sends with not_ready first. It records each send's body and Idempotency-Key.
async function mockRequests(page: Page, existing: object[] = [], refusals = 0) {
  const posted: { body: unknown; key: string | null }[] = [];
  const rows = [...existing];
  await page.route('**/ui/api/v1/folder/notebooks', (route: Route) => route.fulfill({ json: { notebooks: [] } }));
  await page.route('**/ui/api/v1/goals**', (route: Route) => route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback());
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: rows, has_more: false } }));
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    const body = route.request().postDataJSON() as { task: string };
    posted.push({ body, key: await route.request().headerValue('idempotency-key') });
    if (posted.length <= refusals) return route.fulfill({ status: 503, json: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } });
    const thread = { id: 'first-request-1', title: body.task, status: 'in_progress', queued: true, created_at: created, updated_at: created, mine: true, project: 'local' };
    rows.unshift(thread);
    await page.route('**/ui/api/v1/threads/first-request-1', (detail: Route) => detail.fulfill({ json: { thread, jobs: [{ id: 'first-request-job', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'local', task: body.task } }] } }));
    return route.fulfill({ status: 201, json: { thread, job: { id: 'first-request-job', status: 'queued', created_at: created, updated_at: created } } });
  });
  return posted;
}

async function signIn(page: Page, token: string, heading = 'Requests') {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: heading, exact: true })).toBeVisible();
}

const offer = (page: Page) => page.getByRole('region', { name: offerName, exact: true });
const taskField = (page: Page) => offer(page).getByLabel('Task', { exact: true });
const review = (page: Page) => page.getByRole('region', { name: 'Request review', exact: true });

test('the offer appears after the first passing model test, and the edited task is sent and opened', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { repositories: ['local'] });
  const posted = await mockRequests(page);
  await signIn(page, token);
  await expect(page.getByRole('heading', { name: 'Next step: choose an AI model' })).toBeVisible();
  await expect(offer(page)).toHaveCount(0);

  await page.getByRole('link', { name: 'Open AI model settings', exact: true }).click();
  await expect(offer(page)).toHaveCount(0);
  await page.getByRole('button', { name: 'Save, test and use this model', exact: true }).click();
  await expect(offer(page)).toBeVisible({ timeout: 15000 });
  await expect(offer(page).getByText('Your AI model is ready', { exact: true })).toBeVisible();
  await expect(offer(page).getByText(offerText, { exact: true })).toBeVisible();
  await expect(offer(page).getByText(projectLine, { exact: true })).toBeVisible();
  await expect(taskField(page)).toHaveValue(readyTask);
  if (shots) {
    await checkScreen(page, 'offer-settings', { tap: false, scope: '.first-request', dir: shots, dark: true });
    await cropScreen(page, offer(page), 'offer-settings', { dir: shots, dark: true });
  }

  await taskField(page).fill(editedTask);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toEqual({ repository: 'local', task: editedTask });
  await expect(page).toHaveURL(/#workbench$/);
  await expect(review(page).getByRole('heading', { name: editedTask, exact: true })).toBeFocused();
  await expect(review(page).getByRole('status').filter({ hasText: sentLine })).toHaveText(sentLine);
  await expect(review(page).getByText('Factory could not load the goals', { exact: false })).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
  // Settings' cards are gone, not left behind on the Requests page.
  await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toHaveCount(0);
  if (shots) {
    await checkScreen(page, 'after-send', { tap: false, scope: '.thread-review', dir: shots, dark: true });
    await cropScreen(page, review(page), 'after-send', { dir: shots, dark: true });
  }
  expect(posted).toHaveLength(1);
});

test('with a ready model and no requests, the Requests page offers the ready-made task and sends it as it is', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  const posted = await mockRequests(page);
  await signIn(page, token);
  await expect(offer(page)).toBeVisible();
  // The start choice below stays, with its cards drawn as secondary.
  await expect(page.getByRole('link', { name: /^Change a software project/ })).toBeVisible();
  if (shots) {
    await checkScreen(page, 'offer-requests', { tap: false, scope: '.first-request', dir: shots, dark: true });
    await cropScreen(page, offer(page), 'offer-requests', { dir: shots, dark: true });
  }
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toEqual({ repository: 'local', task: readyTask });
  await expect(review(page).getByRole('heading', { name: readyTask, exact: true })).toBeVisible();
  await expect(review(page).getByRole('status').filter({ hasText: sentLine })).toHaveText(sentLine);
  await expect(offer(page)).toHaveCount(0);
});

test('a refused send says why, keeps the offer, and a retry reuses the same request key', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  const posted = await mockRequests(page, [], 1);
  await signIn(page, token);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect(offer(page).getByRole('alert')).toHaveText(notReadyLine);
  await expect(taskField(page)).toHaveValue(readyTask);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect(review(page).getByRole('heading', { name: readyTask, exact: true })).toBeVisible();
  expect(posted).toHaveLength(2);
  expect(posted[0].key).toBeTruthy();
  expect(posted[1].key).toBe(posted[0].key);
});

test('an operator who already has a request is not offered a first request', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await mockRequests(page, [{ id: 'earlier-1', title: 'Fix the footer link', status: 'done', created_at: created, updated_at: created, mine: true, project: 'local' }]);
  await signIn(page, token);
  await expect(page.getByRole('button', { name: 'Fix the footer link', exact: true })).toBeVisible();
  await expect(offer(page)).toHaveCount(0);
  await page.getByRole('banner').getByRole('link', { name: 'Settings', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
  await expect(page.getByText(/^Factory's helper: connected\./)).toBeVisible();
  await expect(offer(page)).toHaveCount(0);
  await page.getByRole('banner').getByRole('link', { name: 'Requests', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Teammate accounts' })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toHaveCount(0);
});

test('without the practice project there is no offer', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['fixture'] });
  await mockRequests(page);
  await signIn(page, token);
  await expect(page.getByRole('region', { name: 'Drafts' })).toBeVisible();
  await expect(page.getByRole('button', { name: sendButton, exact: true })).toHaveCount(0);
  await page.getByRole('banner').getByRole('link', { name: 'Settings', exact: true }).click();
  await expect(page.getByText(/^Factory's helper: connected\./)).toBeVisible();
  await expect(offer(page)).toHaveCount(0);
});

test('a teammate is never offered a first request', async ({ page }) => {
  const { submitterToken } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await mockRequests(page);
  await signIn(page, submitterToken, 'Inbox');
  await expect(page.getByRole('region', { name: 'Drafts' })).toBeVisible();
  await expect(page.getByRole('button', { name: sendButton, exact: true })).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
});
