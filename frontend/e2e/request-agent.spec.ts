import { chooseOption, nativeField } from './controls.js';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The agent choice is shown only when two or more agents are configured. The
// agent list comes from the real session response; the request calls are mocked so
// each state is deterministic.
const agents = [
  { name: 'claude', label: 'Claude Code', ready: false },
  { name: 'codex', label: 'Codex', ready: true },
];
const baseTime = '2026-12-09T10:00:00Z';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// E2E_TOUR set to a folder saves a screenshot of each state for review.
async function shot(page: Page, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await page.screenshot({ path: `${folder}/${name}.png`, fullPage: true });
}

type Submitted = { body: Record<string, unknown> | null };

async function openDashboard(page: Page, sessionAgents: typeof agents, submitted: Submitted) {
  const runtime = await fixture();
  // Sign-in reads its session from the login response, so both reads carry the agent list.
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, agents: sessionAgents, execution_ready: sessionAgents.some(agent => agent.ready) } });
    });
  }
  await page.route('**/ui/api/v1/jobs**', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { jobs: [], has_more: false } });
    submitted.body = JSON.parse(route.request().postData() || '{}');
    return route.fulfill({ status: 202, json: { job: { id: 'agent-job', status: 'queued', created_at: baseTime, updated_at: baseTime }, replayed: false } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('heading', { name: 'Send a request' })).toBeVisible();
}

test('Start sends the chosen available agent from the request dialog', async ({ page }) => {
  await openDashboard(page, agents, { body: null });
  await visitPage(page, 'Requests');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: 'New request' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog', { name: 'New request' });
  const picker = dialog.getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: Any agent');
  await dialog.getByLabel('Task', { exact: true }).fill('Review the navigation.');
  const pick = async (name: string) => { await picker.click(); await page.getByRole('menuitemradio', { name, exact: true }).click(); };
  await pick('Claude Code (not ready)');
  const assign = dialog.getByRole('button', { name: 'Start', exact: true });
  await expect(assign).toBeDisabled();
  await expect(assign).toHaveAccessibleDescription(/agent is not ready/);
  await pick('Codex');
  await expect(picker.locator('.agent-face')).toHaveText('CX');
  expect(await dialog.evaluate((element) => [element.clientWidth, element.scrollWidth])).toEqual([390, 390]);
  const sent = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
  await assign.click();
  expect((await sent).postDataJSON()).toEqual({ repository: 'fixture', task: 'Review the navigation.', agent: 'codex' });
  await expect(dialog).toBeHidden();
});

test('the agent choice appears with two agents and sends the picked agent', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  const select = page.getByLabel('Assign to', { exact: true }).first();
  await expect(select).toBeVisible();
  await expect(nativeField(select)).toHaveValue('');
  await expect(nativeField(select).locator('option').nth(0)).toHaveText('Any available agent');
  await expect(nativeField(select).locator('option', { hasText: 'Claude Code (not ready)' })).toHaveCount(1);
  await expect(nativeField(select).locator('option', { hasText: 'Codex (not ready)' })).toHaveCount(0);
  await shot(page, 'agent-select-desktop');
  await chooseOption(select, 'codex');
  await page.getByLabel('Task', { exact: true }).first().fill('Tidy the notes.');
  await page.getByRole('button', { name: 'Send request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toMatchObject({ task: 'Tidy the notes.', agent: 'codex' });
});

test('an automatic request sends no agent field', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  await page.getByLabel('Task', { exact: true }).first().fill('Use whichever agent is free.');
  await page.getByRole('button', { name: 'Send request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).not.toHaveProperty('agent');
});

test('a single agent configuration shows no agent choice', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, [agents[1]], submitted);
  await expect(page.getByLabel('Assign to', { exact: true })).toHaveCount(0);
  await expect(page.locator('.agent-single')).toContainText('Codex');
  await shot(page, 'agent-single-desktop');
  await visitPage(page, 'Requests');
  await page.getByRole('button', { name: 'New request' }).and(page.locator('#new-request')).click();
  // The only agent is picked at first, and Any agent is left out of the list.
  const picker = page.getByRole('dialog').getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  await expect(picker.locator('.agent-face')).toHaveText('CX');
  await picker.click();
  await expect(page.getByRole('menuitemradio', { name: 'Any agent' })).toHaveCount(0);
});

test('without agents the request dialog has no recipient or picker', async ({ page }) => {
  await openDashboard(page, [], { body: null });
  await visitPage(page, 'Requests');
  await page.getByRole('button', { name: 'New request' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Task', { exact: true })).toBeVisible();
  await expect(dialog.locator('.agent-single, .agent-picker')).toHaveCount(0);
  await expect(dialog.getByRole('button', { name: 'Start', exact: true })).toHaveAccessibleDescription(/AI model setup is not finished/);
});

// The request page is driven by mocked thread responses so each job-card state is deterministic.
const agentThreadID = 'agent-thread';

type ThreadJob = Record<string, unknown>;

function finishedJob(overrides: ThreadJob): ThreadJob {
  return { id: 'agent-job-done', status: 'succeeded', created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: 'Tidy the fixture notes.' }, ...overrides };
}

async function openAgentThread(page: Page, jobs: ThreadJob[], submitted: Submitted, sessionAgents = agents) {
  const runtime = await fixture();
  // Sign-in reads its session from the login response, so both reads carry the agent list.
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page closed or navigated while this read was in flight, so nothing waits for it.
      await route.fulfill({ response, json: { ...body, agents: sessionAgents } });
    });
  }
  const thread = { id: agentThreadID, status: 'in_progress', created_at: baseTime, updated_at: baseTime, title: 'Agent fixture request', mine: true };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${agentThreadID}`, (route) => route.fulfill({ json: { thread, jobs } }));
  await page.route(`**/ui/api/v1/threads/${agentThreadID}/comments`, (route: Route) => {
    submitted.body = JSON.parse(route.request().postData() || '{}');
    return route.fulfill({ status: 202, json: { thread, job: { id: 'agent-followup', status: 'queued', created_at: baseTime, updated_at: baseTime }, replayed: false } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator(`[data-thread-id="${agentThreadID}"]`).click();
  await expect(page.getByRole('heading', { level: 2, name: 'Agent fixture request' })).toBeVisible();
}

test('a finished request says which agent did the work', async ({ page }) => {
  await openAgentThread(page, [finishedJob({ agent: 'Codex', agent_name: 'codex', requested_agent: 'codex' })], { body: null });
  await expect(page.locator('.agent-byline')).toHaveCount(1);
  const byline = page.locator('.trust-line .agent-byline');
  await expect(byline).toContainText('Done by');
  await expect(byline).toContainText('Codex');
  await expect(byline.locator('.agent-face')).toHaveText('CX');
  await shot(page, 'job-done-by-desktop');
  await page.getByRole('link', { name: 'Open full page' }).click();
  await expect(page.getByRole('region', { name: 'Request review' }).locator('.trust-line .agent-byline')).toContainText(/Done by.*Codex/);
});

for (const [name, fields] of [['failed', { status: 'failed' }], ['stopped', { status: 'canceled' }], ['waiting for an answer', { awaiting_answer: { question: 'Which notes?' } }]] as const) {
  test(`a run that is ${name} says who ran it, never that it is done`, async ({ page }) => {
    await openAgentThread(page, [finishedJob({ agent: 'Codex', agent_name: 'codex', requested_agent: 'codex', ...fields })], { body: null });
    await expect(page.locator('.trust-line .agent-byline')).toContainText(/Run by.*Codex/);
    await expect(page.locator('.trust-line')).not.toContainText('Done by');
  });
}

test('one configured agent is not attributed to redacted or teammate requests', async ({ page }) => {
  const row = { status: 'done', created_at: baseTime, updated_at: baseTime };
  const threads = [{ ...row, id: 'redacted', title: "A colleague's request" }, { ...row, id: 'other', mine: false, title: 'Another request' }];
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads } }));
  await page.route('**/ui/api/v1/threads/redacted', route => route.fulfill({ json: { thread: threads[0], jobs: [{ ...row, id: 'job', status: 'succeeded' }] } }));
  await openDashboard(page, [agents[1]], { body: null });
  await visitPage(page, 'Requests');
  await expect(page.locator('.ticket-progress')).toHaveCount(2);
  await expect(page.locator('.ticket-progress .ticket-agent')).toHaveCount(0);
  await page.locator('[data-thread-id="redacted"]').click();
  await expect(page.locator('.request-context .status')).toBeVisible();
  await expect(page.locator('.agent-byline')).toHaveCount(0);
});

test('a working request names the only agent on the card and in review', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openAgentThread(page, [finishedJob({ status: 'running' })], { body: null }, [agents[1]]);
  await expect(page.getByRole('link', { name: 'Open full page' })).toBeVisible();
  const chip = page.locator('.ticket-progress .ticket-agent');
  await expect(chip).toHaveAccessibleName('Codex');
  await expect(chip.locator('.agent-face')).toBeVisible();
  const name = chip.locator('.agent-name');
  if (await name.isVisible()) {
    await expect(name).toHaveText('Codex');
    const { height, lineHeight } = await name.evaluate(el => ({ height: el.getBoundingClientRect().height, lineHeight: parseFloat(getComputedStyle(el).lineHeight) }));
    expect(height).toBeLessThanOrEqual(lineHeight + 2);
  }
  await expect(page.locator('.request-context .agent-byline')).toContainText('Codex');
  await expect(page.getByText('is working on this')).toHaveCount(0);
});

test('a queued request says it is waiting to start', async ({ page }) => {
  const queued = { id: 'agent-job-waiting', status: 'queued', requested_agent: 'claude', created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: 'Tidy the fixture notes.' } };
  await openAgentThread(page, [queued], { body: null });
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Waiting to start. Factory will pick this up shortly.' })).toBeVisible();
  await shot(page, 'job-waiting-desktop');
});

test('the composer leaves agent inheritance to the server', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openAgentThread(page, [finishedJob({ requested_agent: 'codex', agent: 'Codex', agent_name: 'codex' })], submitted);
  await expect(page.locator('.trust-line .agent-byline')).toContainText('Codex');
  await shot(page, 'followup-agent-preselected-desktop');
  await page.locator('#thread-comment').fill('Also check the notes.');
  await page.getByRole('button', { name: 'Send back' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toEqual({ body: 'Also check the notes.' });
});

test('a comment cannot override the thread agent', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openAgentThread(page, [finishedJob({ requested_agent: 'codex', agent: 'Codex', agent_name: 'codex' })], submitted);
  await expect(page.locator('.comment-composer select')).toHaveCount(0);
  await page.locator('#thread-comment').fill('Use whichever agent is free.');
  await page.getByRole('button', { name: 'Send back' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toEqual({ body: 'Use whichever agent is free.' });
});

test('the job card and follow-up form fit a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openAgentThread(page, [finishedJob({ agent: 'Codex', agent_name: 'codex', requested_agent: 'codex' })], { body: null });
  await expect(page.locator('.trust-line .agent-byline')).toContainText(/Done by.*Codex/);
  await expect(page.locator('#thread-comment')).toBeVisible();
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'job-done-by-phone');
});

test('the agent choice fits a phone without sideways scroll', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  const select = page.getByLabel('Assign to', { exact: true }).first();
  await expect(select).toBeVisible();
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'agent-select-phone');
});
