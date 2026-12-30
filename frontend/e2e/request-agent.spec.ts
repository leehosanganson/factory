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

async function openDashboard(page: Page, sessionAgents: typeof agents) {
  const runtime = await fixture();
  // Sign-in reads its session from the login response, so both reads carry the agent list.
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, agents: sessionAgents, execution_ready: sessionAgents.some(agent => agent.ready) } });
    });
  }
  await page.route('**/ui/api/v1/jobs**', (route: Route) => route.fulfill({ json: { jobs: [], has_more: false } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Schedules');
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
}

test('Start sends the chosen available agent from the request dialog', async ({ page }) => {
  await openDashboard(page, agents);
  await visitPage(page, 'Board');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  const picker = dialog.getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: Any agent');
  await dialog.getByLabel('Ticket title', { exact: true }).fill('Review the navigation.');
  const pick = async (name: string) => { await picker.click(); await page.getByRole('menuitemradio', { name, exact: true }).click(); };
  await pick('Claude Code (not ready)');
  const assign = dialog.getByRole('button', { name: 'Start now', exact: true });
  await expect(assign).toBeDisabled();
  await expect(assign).toHaveAccessibleDescription(/agent is not ready/);
  await pick('Codex');
  await expect(picker.locator('.agent-face')).toHaveAttribute('title', 'Codex');
  expect(await dialog.evaluate((element) => [element.clientWidth, element.scrollWidth])).toEqual([390, 390]);
  const sent = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
  await assign.click();
  expect((await sent).postDataJSON()).toEqual({ repository: 'fixture', task: 'Review the navigation.', agent: 'codex' });
  await expect(dialog).toBeHidden();
});

test('an unassigned request sends no agent field', async ({ page }) => {
  await openDashboard(page, agents);
  await visitPage(page, 'Board');
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  await dialog.getByLabel('Ticket title', { exact: true }).fill('Use whichever agent is free.');
  const sent = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
  await dialog.getByRole('button', { name: 'Start now', exact: true }).click();
  expect((await sent).postDataJSON()).not.toHaveProperty('agent');
});

test('a single agent configuration shows no agent choice', async ({ page }) => {
  await openDashboard(page, [agents[1]]);
  await visitPage(page, 'Board');
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  // The only agent is picked at first, and Any agent is left out of the list.
  const picker = page.getByRole('dialog').getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  await expect(picker.locator('.agent-face')).toHaveAttribute('title', 'Codex');
  await picker.click();
  await expect(page.getByRole('menuitemradio', { name: 'Any agent' })).toHaveCount(0);
});

test('without agents the picker offers Any agent and the people, and nothing can start', async ({ page }) => {
  await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people: [{ id: 'mira', name: 'Mira Chen' }] } }));
  await openDashboard(page, []);
  await visitPage(page, 'Board');
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Ticket title', { exact: true })).toBeVisible();
  const picker = dialog.getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: Any agent');
  await picker.click();
  await expect(page.getByRole('group', { name: 'Agents' }).locator('.assignee-option-name')).toHaveText(['Any agent']);
  await expect(page.getByRole('group', { name: 'People' }).locator('.assignee-option-name')).toHaveText(['No one', 'Mira Chen']);
  await page.keyboard.press('Escape');
  const start = dialog.getByRole('button', { name: 'Start now', exact: true });
  await expect(start).toHaveAccessibleDescription(/Agent setup is not finished/);
  await expect(start).toBeDisabled();
  await expect(dialog.getByRole('button', { name: 'Add unassigned' })).toBeEnabled();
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
  const thread = { id: agentThreadID, agent: jobs.at(-1)?.agent_name, status: 'in_progress', created_at: baseTime, updated_at: baseTime, title: 'Agent fixture request', mine: true };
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
  await expect(page.locator('.thread-job .discussion-byline')).toHaveText([/Codex/]);
  const picker = page.locator('.request-context #thread-assignee');
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  await expect(page.locator('.request-context .agent-face')).toHaveAttribute('title', 'Codex');
  await shot(page, 'job-done-by-desktop');
  await page.getByRole('link', { name: 'Open full page' }).click();
  await expect(page.getByRole('region', { name: 'Ticket review' }).locator('.request-context #thread-assignee')).toHaveAccessibleName('Assignee: Codex');
});

for (const [name, fields] of [['failed', { status: 'failed' }], ['stopped', { status: 'canceled' }], ['waiting for an answer', { awaiting_answer: { question: 'Which notes?' } }]] as const) {
  test(`a run that is ${name} says who ran it, never that it passed`, async ({ page }) => {
    await openAgentThread(page, [finishedJob({ agent: 'Codex', agent_name: 'codex', requested_agent: 'codex', ...fields })], { body: null });
    await expect(page.locator('.request-context #thread-assignee')).toHaveAccessibleName('Assignee: Codex');
    await expect(page.locator('.thread-result')).not.toContainText(/Done by|Passed/);
  });
}

test('one configured agent is not attributed to redacted or teammate requests', async ({ page }) => {
  const row = { status: 'done', created_at: baseTime, updated_at: baseTime };
  const threads = [{ ...row, id: 'redacted', title: "A colleague's request" }, { ...row, id: 'other', mine: false, title: 'Another request' }];
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads } }));
  await page.route('**/ui/api/v1/threads/redacted', route => route.fulfill({ json: { thread: threads[0], jobs: [{ ...row, id: 'job', status: 'succeeded' }] } }));
  await openDashboard(page, [agents[1]]);
  await visitPage(page, 'Board');
  await expect(page.locator('.ticket-progress')).toHaveCount(2);
  await expect(page.locator('.ticket-progress .ticket-agent')).toHaveCount(0);
  await page.locator('[data-thread-id="redacted"]').click();
  await expect(page.locator('.request-context .status')).toBeVisible();
  await expect(page.locator('.thread-job .discussion-byline')).toBeVisible();
  await expect(page.locator('.thread-job .discussion-byline')).not.toContainText(agents[1].label);
});

test('the agent on a run is the assignee without being pinned', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openAgentThread(page, [finishedJob({ status: 'running', agent_name: 'codex', requested_agent: 'claude' })], { body: null });
  await expect(page.locator('.ticket-progress .assignee-trigger')).toHaveAccessibleName('Assignee: Codex');
  const picker = page.locator('#thread-assignee');
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  await picker.click();
  await expect(page.getByRole('menuitemradio', { name: 'No one' })).toHaveAttribute('aria-checked', 'true');
  await page.keyboard.press('Escape');
  await expect(page.locator('.thread-job .discussion-byline')).toHaveText([/Codex/]);
});

test('a queued request says Queued once', async ({ page }) => {
  const queued = { id: 'agent-job-waiting', status: 'queued', requested_agent: 'claude', created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: 'Tidy the fixture notes.' } };
  await openAgentThread(page, [queued], { body: null });
  await expect(page.locator('.request-context .status')).toHaveText('Queued');
  await shot(page, 'job-waiting-desktop');
});

test('a moved agent continues on the original GitHub review', async ({ page }) => {
  const url = 'https://github.com/example/site/pull/3';
  const prior = finishedJob({ pull_request: { url, number: 3, commit: 'a'.repeat(40) } });
  const running = finishedJob({ id: 'correction', status: 'running', agent: 'Codex', agent_name: 'codex', computer: 'Alder' });
  await page.route(`**/ui/api/v1/threads/${agentThreadID}/entries**`, route => route.fulfill({ json: { entries: [], has_more: false } }));
  await openAgentThread(page, [prior, running], { body: null });
  for (const [name, width, height] of [['desktop', 1440, 960], ['tablet', 820, 1180], ['wide', 1180, 820], ['phone', 390, 844]] as const) {
    await page.setViewportSize({ width, height });
    await expect(page.getByText('On Alder', { exact: true })).toBeVisible();
    await expect(page.locator('.fresh-start a')).toHaveAttribute('href', url);
    await expect(page.getByRole('button', { name: 'Start afresh' })).toHaveCount(0);
    await shot(page, `resume-${name}`);
  }
});

for (const later of [false, true]) test('a moved agent waits for files until the owner confirms a fresh start' + (later ? ' after the second correction was canceled' : ''), async ({ page }) => {
  const fresh = { job: 'correction', source: 'Birch'.repeat(12), destination: 'Alder'.repeat(12), revision: 2 };
  const queued: ThreadJob = { ...finishedJob({}), id: fresh.job, status: 'queued', agent_name: 'codex', agent: 'Codex', fresh, waiting: `Waiting for files on ${fresh.source}` };
  const sent: unknown[] = [];
  await page.route(`**/ui/api/v1/threads/${agentThreadID}/entries**`, route => route.fulfill({ json: { entries: [], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${agentThreadID}/fresh`, route => {
    sent.push(route.request().postDataJSON());
    delete queued.fresh;
    delete queued.waiting;
    return route.fulfill({ status: 204 });
  });
  const canceled = finishedJob({ id: 'later', status: 'canceled', agent_name: 'codex' });
  await openAgentThread(page, [finishedJob({}), queued, ...(later ? [canceled] : [])], { body: null });
  const start = page.getByRole('button', { name: 'Start afresh' });
  for (const [name, width, height] of [['desktop', 1440, 960], ['tablet', 820, 1180], ['wide', 1180, 820], ['phone', 390, 844]] as const) {
    await page.setViewportSize({ width, height });
    await expect(page.getByText(`Waiting for files on ${fresh.source}`, { exact: true })).toBeVisible();
    await expect(start).toBeVisible();
    await shot(page, `wait-${name}`);
    await start.focus();
    await page.keyboard.press('Enter');
    const dialog = page.getByRole('dialog').filter({ hasText: 'Start afresh?' }).last();
    await expect(dialog).toContainText(fresh.destination);
    await expect(dialog).toContainText(`Changes only on ${fresh.source}`);
    expect(await dialog.evaluate(node => node.scrollWidth)).toBeLessThanOrEqual(width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await shot(page, `confirm-${name}`);
    await expect(dialog.getByRole('button', { name: 'Start afresh' })).toBeFocused();
    await page.keyboard.press('Shift+Tab');
    await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(start).toBeFocused();
  }
  expect(sent).toEqual([]);
  await page.keyboard.press('Enter');
  const confirm = page.getByRole('dialog').filter({ hasText: 'Start afresh?' }).last();

  await expect(confirm.getByRole('button', { name: 'Start afresh' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(start).toHaveCount(0);
  if (!later) await expect(page.locator('.request-context .status')).toHaveText('Queued');
  await expect(page.locator('.request-context .ticket-state')).toBeFocused();
  expect(sent).toEqual([fresh]);
});

test('the composer leaves agent inheritance to the server', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openAgentThread(page, [finishedJob({ requested_agent: 'codex', agent: 'Codex', agent_name: 'codex' })], submitted);
  await expect(page.locator('#thread-assignee')).toHaveAccessibleName('Assignee: Codex');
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
  await expect(page.locator('.request-context .agent-face')).toHaveAttribute('title', 'Codex');
  await expect(page.locator('#thread-comment')).toBeVisible();
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'job-done-by-phone');
});
