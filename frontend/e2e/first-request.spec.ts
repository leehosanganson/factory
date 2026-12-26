import { visitPage, visitSettings } from './navigation.js';
import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import { chooseProject } from './controls.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { keepsNoProjects, mockAISetup } from './ai-setup-mocks.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// Where the server cannot keep projects, and once the AI model is ready and the operator has no requests, Factory offers one ready-made request to the practice
// project local. The session's projects, readiness, notebooks, goals and requests are mocked; no model is called.
const offerName = 'Try Factory with a practice ticket';
const offerText = 'It runs in an empty practice project and changes nothing of yours.';
const securityText = 'Never include passwords or API keys.';
const projectLine = 'Project: Practice project (empty)';
const readyTask = 'Add a short welcome note to a new file called README.md.';
const editedTask = 'Add a short welcome note to a new file called README.md, signed by the team.';
const sendButton = 'Send a first ticket';
const sentLine = 'Sent. Factory will start shortly.';
const notReadyLine = 'Factory is starting up or busy. Nothing was sent. Try again.';
const created = '2026-12-14T09:00:00Z';
const shots = process.env.FIRST_REQUEST_SHOT_DIR;

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// mockRequests starts with the given requests and adds the one the page sends, as the server would. refusals answers
// that many sends with not_ready first. It records each send's body and Idempotency-Key.
async function mockRequests(page: Page, existing: object[] = [], refusals = 0) {
  const posted: { body: unknown; key: string | null }[] = [];
  const rows = [...existing];
  await keepsNoProjects(page);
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

async function signIn(page: Page, token: string) {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

const offer = (page: Page) => page.getByRole('region', { name: offerName, exact: true });
const taskField = (page: Page) => offer(page).getByLabel('Ticket', { exact: true });
const review = (page: Page) => page.getByRole('dialog', { name: 'Ticket review', exact: true });

test('the offer appears after the first passing model test, and the edited task is sent and opened', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { repositories: ['local'] });
  await page.route('**/ui/api/v1/projects/*/checks', (route: Route) => route.fulfill({ json: { preset: 'automatic' } }));
  const posted = await mockRequests(page);
  await signIn(page, token);
  await expect(page.getByRole('link', { name: 'Choose an AI model' })).toBeVisible();
  await expect(offer(page)).toHaveCount(0);

  await page.getByRole('link', { name: 'Choose an AI model', exact: true }).click();
  await expect(offer(page)).toHaveCount(0);
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  await expect(offer(page)).toBeVisible({ timeout: 15000 });
  await expect(offer(page).getByText('Your AI model is ready', { exact: true })).toBeVisible();
  await expect(offer(page).getByText(offerText, { exact: true })).toBeVisible();
  await expect(taskField(page)).toHaveAccessibleDescription(securityText);
  await expect(taskField(page)).toHaveValue(readyTask);
  await visitSettings(page, 'checks');
  // The check settings name the practice project the way the offer does, and read its current choice.
  const checks = page.locator('.project-checks-list li').first();
  await expect(checks.locator('.project-checks-name')).toHaveText('Practice project (empty)');
  await expect(checks.getByText('Currently: Automatic', { exact: true })).toBeVisible();
  await expect(checks.getByRole('button', { name: 'Change how Factory checks Practice project (empty)', exact: true })).toBeVisible();
  await visitSettings(page, 'ai-model');
  if (shots) {
    await checkScreen(page, 'offer-settings', { tap: false, scope: '.first-request', dir: shots, dark: true });
    await cropScreen(page, offer(page), 'offer-settings', { dir: shots, dark: true });
  }

  await taskField(page).fill(editedTask);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toEqual({ repository: 'local', task: editedTask });
  await expect(page).toHaveURL(/#request\/first-request-1$/);
  await expect(review(page).getByRole('heading', { name: editedTask, exact: true })).toBeFocused();
  await expect(page.locator('[data-announcer="polite"]')).toContainText(sentLine);
  await expect(review(page).locator('.ticket-facts .status-chip')).toHaveText('Queued');
  await expect(review(page).getByText('Factory could not load the goals', { exact: false })).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
  // Settings' cards are gone, not left behind on the Requests page.
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toHaveCount(0);
  // The request page names the practice project the way the picker and the offer do, never by its alias.
  await page.locator('.request-details > summary').click();
  const asked = review(page).locator('.request-details');
  await expect(asked.getByText(projectLine, { exact: true })).toBeVisible();
  await expect(asked.getByText('Project: local', { exact: true })).toHaveCount(0);
  // Details is a 44px tap target at desktop and phone widths.
  const moreDetails = review(page).locator('.technical-details > summary', { hasText: 'Details' }).first();
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    expect((await moreDetails.boundingBox())?.height ?? 0, `Details at ${width}px`).toBeGreaterThanOrEqual(44);
  }
  if (shots) {
    await checkScreen(page, 'after-send', { tap: false, scope: '.thread-review', dir: shots, dark: true });
    await cropScreen(page, review(page), 'after-send', { dir: shots, dark: true });
    await cropScreen(page, asked, 'what-you-asked-for', { dir: shots, dark: true });
    await cropScreen(page, moreDetails, 'more-details', { dir: shots, dark: true });
  }
  expect(posted).toHaveLength(1);
});

test('a draft card for the practice project names it in plain words', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local', 'fixture'] });
  await mockRequests(page);
  await signIn(page, token);
  await page.getByRole('button', { name: 'New ticket' }).click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await chooseProject(page, 'Practice project (empty)');
  await form.getByLabel('Ticket title', { exact: true }).fill('Draft for the practice project');
  await form.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  const card = page.locator('.draft-ticket').filter({ hasText: 'Draft for the practice project' });
  await expect(card.getByText(projectLine, { exact: true })).toBeVisible();
  await expect(card.getByText('Project: local', { exact: true })).toHaveCount(0);
  if (shots) await cropScreen(page, card, 'draft-card', { dir: shots, dark: true });
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`sign-in, first run and empty Requests pass axe in ${colorScheme} mode`, async ({ page }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const { url, token } = await fixture();
    await mockAISetup(page, { ready: true, repositories: ['local'] });
    await mockRequests(page);
    const check = async () => expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
    await page.goto(url);
    await expect(page.locator('#login-title')).toBeVisible();
    await check();
    await signIn(page, token);
    await expect(offer(page)).toBeVisible();
    await check();
    await mockAISetup(page, { ready: true, repositories: ['fixture'] });
    await reopen(page);
    await expect(page.locator('.empty-requests')).toBeVisible();
    await check();
  });
}

test('the empty Requests board shows the way a request goes before a new request', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['fixture'] });
  await mockRequests(page);
  await page.goto(url);
  await expect(page.getByLabel('Access token')).toBeVisible();
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const board = page.getByRole('region', { name: 'Your tickets' });
  await expect(page.getByRole('button', { name: 'Filter', exact: true })).toBeVisible();
  const empty = board.locator('.empty-requests');
  await expect(empty.getByRole('listitem')).toHaveCount(4);
  await expect(empty.getByRole('button')).toHaveCount(4);
  await expect(empty.getByRole('group', { name: 'Examples' }).getByRole('button')).toHaveCount(3);
  await expect(empty).toBeInViewport({ ratio: 1 });
  const start = empty.getByRole('button', { name: 'New ticket' });
  await expect(start).toBeEnabled();
  await start.click();
  await expect(page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Ticket title', { exact: true })).toBeFocused();
});

test('with a ready model and no requests, the Requests page offers the ready-made task and sends it as it is', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  const posted = await mockRequests(page);
  await signIn(page, token);
  await expect(offer(page)).toBeVisible();
  await expect(page.locator('.empty-requests')).toHaveCount(0);
  await expect(page.locator('.setup-summary .done')).toHaveText('AI model');
  // The step above says the model is ready, so the offer does not. The last step stays, with its buttons drawn as secondary.
  await expect(offer(page).getByText('Your AI model is ready')).toHaveCount(0);
  await expect(page.getByRole('link', { name: /^Add a project/ })).toBeVisible();
  if (shots) {
    await checkScreen(page, 'offer-requests', { tap: false, scope: '.first-request', dir: shots, dark: true });
    await cropScreen(page, offer(page), 'offer-requests', { dir: shots, dark: true });
  }
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toEqual({ repository: 'local', task: readyTask });
  await expect(review(page).getByRole('heading', { name: readyTask, exact: true })).toBeVisible();
  await expect(page.locator('[data-announcer="polite"]')).toContainText(sentLine);
  await expect(review(page).locator('.ticket-facts .status-chip')).toHaveText('Queued');
  await expect(offer(page)).toHaveCount(0);
});

test('a refused send says why, keeps the offer, and a retry reuses the same request key', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  const posted = await mockRequests(page, [], 1);
  await signIn(page, token);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect(offer(page).locator('[data-message="error"]')).toHaveText(notReadyLine);
  await expect(taskField(page)).toHaveValue(readyTask);
  await offer(page).getByRole('button', { name: sendButton, exact: true }).click();
  await expect(review(page).getByRole('heading', { name: readyTask, exact: true })).toBeVisible();
  expect(posted).toHaveLength(2);
  expect(posted[0].key).toBeTruthy();
  expect(posted[1].key).toBe(posted[0].key);
});

test('text typed in the practice request stays when the last setup step is done', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await mockRequests(page);
  await signIn(page, token);
  await taskField(page).fill(editedTask);
  await expect(page.getByRole('link', { name: 'Start notes', exact: true })).toBeVisible();
  // A project is added in another tab, and Factory reads the projects again when this one gets the focus.
  await mockAISetup(page, { ready: true, repositories: ['local', 'fixture'] });
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(page.locator('.setup-summary .done')).toHaveText(['AI model', 'Project']);
  await expect(taskField(page)).toHaveValue(editedTask);
});

test('an operator who already has a request is not offered a first request', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await mockRequests(page, [{ id: 'earlier-1', title: 'Fix the footer link', status: 'done', created_at: created, updated_at: created, mine: true, project: 'local' }]);
  await signIn(page, token);
  await expect(page.getByRole('button', { name: 'Fix the footer link', exact: true })).toBeVisible();
  await expect(offer(page)).toHaveCount(0);
  await visitSettings(page, 'ai-model');
  await expect(page.getByRole('heading', { name: 'AI model', exact: true })).toBeVisible();
  await expect(page.locator('.model-state')).toBeVisible();
  await expect(page.getByText(/^Factory's helper is offline/)).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
  await visitPage(page, 'Board');
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Teammates' })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toHaveCount(0);
});

test('saving a practice project request for reuse names the project in plain words', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  const thread = { id: 'earlier-2', title: 'Add a welcome note', status: 'done', created_at: created, updated_at: created, mine: true, project: 'local' };
  await mockRequests(page, [thread]);
  await page.route('**/ui/api/v1/threads/earlier-2', (route: Route) => route.fulfill({ json: { thread, jobs: [{ id: 'earlier-2-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'local', task: 'Add a welcome note' } }] } }));
  await signIn(page, token);
  await page.getByRole('button', { name: 'Add a welcome note', exact: true }).click();
  await page.locator('.request-details > summary').click();
  await expect(review(page).locator('.request-details').getByText(projectLine, { exact: true })).toBeVisible();
  await review(page).getByRole('button', { name: 'More actions', exact: true }).click();
  await review(page).getByRole('button', { name: 'Save for reuse', exact: true }).click();
  await expect(page.locator('#save-template-help')).toHaveText('Everyone on Practice project (empty) can use it.');
  // On the ticket's own page, closing the form puts focus back on the menu it came from.
  await page.getByRole('dialog', { name: 'Ticket review' }).getByRole('button', { name: 'Open full page' }).or(page.getByRole('link', { name: 'Open full page' })).click();
  const more = page.locator('.request-top').getByRole('button', { name: 'More actions', exact: true });
  await more.click();
  await page.getByRole('button', { name: 'Save for reuse', exact: true }).click();
  await page.getByRole('form', { name: 'Save for reuse' }).getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(more).toBeFocused();
});

test('without the practice project there is no offer', async ({ page }) => {
  const { token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['fixture'] });
  await mockRequests(page);
  await signIn(page, token);
  await expect(page.locator('#new-request')).toBeVisible();
  await expect(page.getByRole('button', { name: sendButton, exact: true })).toHaveCount(0);
  await visitSettings(page, 'ai-model');
  await expect(page.locator('.model-state')).toBeVisible();
  await expect(page.getByText(/^Factory's helper is offline/)).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
});

test('a teammate is never offered a first request', async ({ page }) => {
  const { submitterToken } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await mockRequests(page);
  await signIn(page, submitterToken);
  await expect(page.locator('#new-request')).toBeVisible();
  await expect(page.getByRole('button', { name: sendButton, exact: true })).toHaveCount(0);
  await expect(offer(page)).toHaveCount(0);
});
