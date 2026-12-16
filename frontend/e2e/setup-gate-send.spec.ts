import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { mockAISetup } from './ai-setup-mocks.js';

// A send from the notebook hand-off or from Tasks while AI model setup is not finished. The send is disabled with the
// plain reason, the operator finishes setup in place, and the typed text is kept and sent. Readiness is mocked; no model is called.
const reason = 'AI model setup is not finished, so this request cannot be sent yet.';
const finish = 'Finish AI model setup here';
const notReady = { status: 503, json: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } };
const created = '2026-12-10T09:00:00Z';
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.';
const handTask = 'List the questions the builder should answer before work starts.';
const requestTask = 'Check the opening hours on the contact page.';

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const pageInfo = () => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created });

async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

// mockSends records each admission the page makes. The hand-off starts a Thread; Tasks posts a job.
async function mockSends(page: Page, posted: { body: unknown }[], refusal?: { status: number; json: unknown }) {
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON() });
    if (refusal) return route.fulfill(refusal);
    return route.fulfill({ status: 201, json: { thread: { id: 'gate-thread-1' }, job: { id: 'gate-job-1', status: 'queued', created_at: created, updated_at: created } } });
  });
  await page.route('**/ui/api/v1/jobs', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON() });
    if (refusal) return route.fulfill(refusal);
    return route.fulfill({ status: 201, json: { job: { id: 'gate-job-2', status: 'queued', created_at: created, updated_at: created } } });
  });
}

async function signIn(page: Page, url: string, token: string) {
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

async function openHandOff(page: Page, url: string, token: string) {
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await signIn(page, url, token);
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true, level: 2 })).toBeVisible();
}

async function openTasks(page: Page, url: string, token: string) {
  await signIn(page, url, token);
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('heading', { name: 'Send a request', exact: true })).toBeVisible();
}

test('setup blocks Assign but allows saving a draft', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page);
  await signIn(page, url, token);
  await page.getByRole('button', { name: 'New request' }).click();
  const dialog = page.getByRole('dialog', { name: 'New request' });
  await dialog.getByLabel('Task').fill(requestTask);
  const assign = dialog.getByRole('button', { name: 'Assign', exact: true });
  await expect(assign).toBeDisabled();
  await expect(assign).toHaveAccessibleDescription(reason);
  await dialog.getByRole('button', { name: 'Save as draft' }).click();
  await expect(page.getByText('Drafts (1)', { exact: true })).toBeVisible();
  await expect(page.locator('.draft-ticket')).toBeHidden();
  await expect(page.getByRole('button', { name: 'Finish AI model setup here', exact: true })).toBeVisible();
  await page.locator('.drafts-tray summary').click();
  await expect(page.locator('.draft-ticket')).toContainText(requestTask);
});

test('an operator finishes setup under a notebook hand-off, and the typed text is sent', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page);
  const posted: { body: unknown }[] = [];
  await mockSends(page, posted);
  await openHandOff(page, url, token);
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  await form.getByLabel('What should the agent do?').fill(handTask);
  const send = form.getByRole('button', { name: 'Send to the agent', exact: true });
  await expect(send).toBeDisabled();
  await expect(send).toHaveAccessibleDescription(new RegExp(reason));
  await expect(page.locator('#hand-off-setup-reason')).toHaveText(reason);

  await page.getByRole('button', { name: finish, exact: true }).click();
  await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
  await expect(page.getByLabel('What should the agent do?')).toHaveValue(handTask);
  expect(posted).toHaveLength(0);

  await page.getByRole('region', { name: 'AI model settings', exact: true }).getByRole('button', { name: 'Save, test and use this model' }).click();
  await expect(send).toBeEnabled({ timeout: 15000 });
  await expect(page.locator('#hand-off-setup-reason')).toHaveCount(0);
  await send.click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toMatchObject({ repository: 'house-plan', task: handTask });
});

test('a notebook hand-off that the server refuses as not ready says so in plain words and keeps the text', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true });
  const posted: { body: unknown }[] = [];
  await mockSends(page, posted, notReady);
  await openHandOff(page, url, token);
  await page.getByLabel('What should the agent do?').fill(handTask);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect(page.getByRole('alert')).toHaveText('Factory is starting up or busy. Nothing was sent, and your text is kept.');
  await expect(page.getByRole('alert')).not.toContainText('not_ready');
  await expect(page.getByLabel('What should the agent do?')).toHaveValue(handTask);
});

test('a not-ready refusal that comes from unfinished AI model setup shows the reason and the setup in place', async ({ page }) => {
  const { url, token } = await fixture();
  const setup = await mockAISetup(page, { ready: true });
  await mockSends(page, [], notReady);
  await openHandOff(page, url, token);
  await page.getByLabel('What should the agent do?').fill(handTask);
  setup.makeNotReady();
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect(page.getByText(reason)).toBeVisible();
  await expect(page.getByRole('button', { name: finish, exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send to the agent', exact: true })).toBeDisabled();
  await expect(page.getByLabel('What should the agent do?')).toHaveValue(handTask);
});

test('ready AI model setup shows no reason and no setup control on a notebook hand-off', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true });
  await openHandOff(page, url, token);
  await page.getByLabel('What should the agent do?').fill(handTask);
  await expect(page.getByRole('button', { name: 'Send to the agent', exact: true })).toBeEnabled();
  await expect(page.getByText(reason)).toHaveCount(0);
  await expect(page.getByRole('button', { name: finish, exact: true })).toHaveCount(0);
});

test('an operator finishes setup from Tasks, and the typed request is sent', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page);
  const posted: { body: unknown }[] = [];
  await mockSends(page, posted);
  await openTasks(page, url, token);
  await page.locator('#repository').selectOption('fixture');
  await page.locator('#task').fill(requestTask);
  const send = page.getByRole('button', { name: 'Send request', exact: true });
  await expect(send).toBeDisabled();
  await expect(send).toHaveAccessibleDescription(/AI model setup is not finished, so this request cannot be sent yet/);

  await page.getByRole('button', { name: finish, exact: true }).click();
  await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
  await expect(page.locator('#task')).toHaveValue(requestTask);

  await page.getByRole('region', { name: 'AI model settings', exact: true }).getByRole('button', { name: 'Save, test and use this model' }).click();
  await expect(send).toBeEnabled({ timeout: 15000 });
  await expect(page.getByRole('button', { name: finish, exact: true })).toHaveCount(0);
  await send.click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0].body).toMatchObject({ repository: 'fixture', task: requestTask });
});

test('a Tasks request that the server refuses as not ready says nothing was sent and keeps the text', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true });
  const posted: { body: unknown }[] = [];
  await mockSends(page, posted, notReady);
  await openTasks(page, url, token);
  await page.locator('#repository').selectOption('fixture');
  await page.locator('#task').fill(requestTask);
  await page.getByRole('button', { name: 'Send request', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Nothing was sent. Try again.' })).toBeVisible();
  await expect(page.locator('#task')).toHaveValue(requestTask);
});

// Screenshots of the blocked send states at 1280 and 390, in light and dark. Saved only when SETUP_GATE_SHOTS names a folder.
const shotFolder = process.env.SETUP_GATE_SHOTS;
test.describe('setup gate screenshots', () => {
  test.skip(!shotFolder, 'screenshots are saved only when SETUP_GATE_SHOTS names a folder');
  for (const scheme of ['light', 'dark'] as const) {
    for (const width of [1280, 390]) {
      test(`setup gate states ${scheme} at ${width}`, async ({ page }) => {
        const { url, token } = await fixture();
        mkdirSync(shotFolder!, { recursive: true });
        await page.emulateMedia({ colorScheme: scheme });
        await page.setViewportSize({ width, height: 1000 });
        await mockAISetup(page);
        await mockSends(page, []);

        await openHandOff(page, url, token);
        await page.getByLabel('What should the agent do?').fill(handTask);
        await expect(page.getByRole('button', { name: 'Send to the agent', exact: true })).toBeDisabled();
        await page.locator('section.hand-off').screenshot({ path: `${shotFolder}/notebook-not-ready-${scheme}-${width}.png` });
        await page.getByRole('button', { name: finish, exact: true }).click();
        await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
        await page.locator('section.hand-off').screenshot({ path: `${shotFolder}/notebook-setup-open-${scheme}-${width}.png` });
      });

      test(`setup gate Tasks send ${scheme} at ${width}`, async ({ page }) => {
        const { url, token } = await fixture();
        mkdirSync(shotFolder!, { recursive: true });
        await page.emulateMedia({ colorScheme: scheme });
        await page.setViewportSize({ width, height: 1000 });
        await mockAISetup(page);
        await mockSends(page, []);
        await openTasks(page, url, token);
        await page.locator('#repository').selectOption('fixture');
        await page.locator('#task').fill(requestTask);
        await expect(page.getByRole('button', { name: 'Send request', exact: true })).toBeDisabled();
        await page.locator('section.admission').screenshot({ path: `${shotFolder}/tasks-not-ready-${scheme}-${width}.png` });
        await page.getByRole('button', { name: finish, exact: true }).click();
        await expect(page.getByRole('region', { name: 'AI model settings', exact: true })).toBeVisible();
        await page.locator('section.admission').screenshot({ path: `${shotFolder}/tasks-setup-open-${scheme}-${width}.png` });
      });
    }
  }
});
