import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { colour } from './colours.js';

// The owner's request page is driven by mocked thread and job responses so each
// stop state is deterministic. Sign-in still goes through the real fixture server.
async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

type Status = 'queued' | 'running' | 'canceled' | 'succeeded';
type Mock = { othersRun?: boolean; status: Status; stopping: boolean; cancelMode: 'accept' | 'already-ended'; cancels: number; followups: { task: string; key: string }[]; polls: number; instructions: { body: string; steer_job_id: string; stop: boolean; key: string }[]; delivery?: 'pending' | 'next_run' | 'delivered'; fail?: boolean; limitations?: string[] };

const threadID = 'stop-thread';
const jobID = 'stop-job';
const baseTime = '2026-12-09T10:00:00Z';

function jobPayload(mock: Mock) {
  return {
    id: jobID,
    status: mock.status,
    stopping: mock.stopping,
    can_stop: !mock.othersRun,
    created_at: baseTime,
    updated_at: baseTime,
    specification: { repository: 'fixture', task: 'Tidy the fixture notes.' },
    ...(mock.limitations ? { verification: { checks: [], limitations: mock.limitations } } : {}),
  };
}

function threadPayload(mock: Mock) {
  return {
    id: threadID,
    outcome: mock.status === 'canceled' ? 'stopped' : undefined,
    can_stop: !mock.othersRun && (mock.status === 'queued' || mock.status === 'running'),
    status: mock.status === 'queued' || mock.status === 'running' ? 'in_progress' : 'done',
    created_at: baseTime,
    updated_at: baseTime,
    title: 'Stop fixture request',
  };
}

async function mockRequests(page: Page, mock: Mock) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [threadPayload(mock)], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread: threadPayload(mock), jobs: [jobPayload(mock)] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}/entries?*`, route => route.fulfill({ json: {
    has_more: false, entries: mock.delivery ? [{ id: 'note', kind: 'steer_note', author_kind: 'person', author: 'alice', body: mock.instructions[0].body, mentions: [], created_at: baseTime, stop: true, delivery: mock.delivery }] : [],
  } }));
  await page.route(`**/ui/api/v1/threads/${threadID}/comments`, route => {
    mock.instructions.push({ ...route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] });
    if (mock.fail) return route.fulfill({ status: 503, json: { error: { code: 'agent_unavailable', message: 'No agent available.' } } });
    if (mock.cancelMode === 'already-ended') return route.fulfill({ json: { already_finished: true, started_job_id: 'follow-job' } });
    mock.stopping = true;
    mock.delivery = 'pending';
    return route.fulfill({ json: { entry: { delivery: mock.delivery } } });
  });
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, (route: Route) => {
    const body = JSON.parse(route.request().postData() || '{}') as { task: string };
    mock.followups.push({ task: body.task, key: route.request().headers()['idempotency-key'] ?? '' });
    mock.status = 'queued';
    return route.fulfill({ status: 202, json: { thread: threadPayload(mock), job: { id: 'follow-job', status: 'queued', created_at: baseTime, updated_at: baseTime }, replayed: false } });
  });
  await page.route(`**/ui/api/v1/jobs/${jobID}/cancel`, (route) => {
    mock.cancels++;
    if (mock.cancelMode === 'already-ended') {
      mock.status = 'succeeded';
      return route.fulfill({ status: 409, json: { error: { code: 'job_not_cancelable', message: 'Job is not eligible for cancellation.' } } });
    }
    if (mock.status === 'queued') {
      mock.status = 'canceled';
      return route.fulfill({ json: { id: jobID, status: 'canceled' } });
    }
    mock.stopping = true;
    return route.fulfill({ status: 202, json: { id: jobID, status: 'running', cancellation_requested: true } });
  });
  await page.route(`**/ui/api/v1/jobs/${jobID}`, (route) => {
    mock.polls++;
    if (!mock.delivery && mock.stopping && mock.polls >= 2 && mock.status === 'running') mock.status = 'canceled';
    if (mock.status === 'canceled') mock.stopping = false;
    return route.fulfill({ json: { ...jobPayload(mock), id: jobID } });
  });
}

async function openRequest(page: Page, mock: Mock, role: 'member' | 'admin' = 'member') {
  const runtime = await fixture();
  await mockRequests(page, mock);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(role === 'admin' ? runtime.token : runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('heading', { level: 2, name: 'Stop fixture request' })).toBeVisible();
}

// E2E_TOUR set to a folder saves a screenshot of each stop state for review.
async function shot(page: Page, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await page.screenshot({ path: `${folder}/${name}.png`, fullPage: true, animations: 'disabled' });
}

function newMock(status: Status, overrides: Partial<Mock> = {}): Mock {
  return { status, stopping: false, cancelMode: 'accept', cancels: 0, followups: [], instructions: [], polls: 0, ...overrides };
}

test('stopping a queued request asks first, then cancels it at once', async ({ page }) => {
  const mock = newMock('queued');
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop', exact: true }).click();
  await expect(page.getByText('Stop now?', { exact: true })).toBeVisible();
  await shot(page, 'stop-confirm-queued');
  await page.getByRole('button', { name: 'Keep going', exact: true }).click();
  expect(mock.cancels).toBe(0);
  await page.getByRole('button', { name: 'Stop', exact: true }).click();
  await page.getByRole('group', { name: 'Confirm stop' }).getByRole('button', { name: 'Stop', exact: true }).click();
  await expect.poll(() => mock.cancels).toBe(1);
  await expect(page.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0);
  // The request moves to the Stopped rows, whose heading says Stopped once; the card does not repeat it.
  const stopped = page.getByRole('region', { name: 'Stopped', exact: true });
  await expect(stopped.locator('article.ticket')).toHaveCount(1);
  await expect(stopped.locator('.status-chip')).toHaveCount(0);
});

test('a running request reads Stopped while the Worker applies the stop', async ({ page }) => {
  const mock = newMock('running', { stopping: true });
  await openRequest(page, mock);
  await expect(page.locator('.thread-result').getByText('Stopping…', { exact: true })).toBeVisible();
  await expect(page.locator('.thread-result .ticket-facts .status-chip')).toHaveText('Stopped');
  await expect(page.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0);
  await shot(page, 'stopping-running');
});

test('the stopping state reads clearly at phone width', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = newMock('running', { stopping: true });
  await openRequest(page, mock);
  await expect(page.locator('.thread-result').getByText('Stopping…', { exact: true })).toBeVisible();
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'stopping-phone');
});

test('one request saves instructions that remain visible after leaving and returning', async ({ page }) => {
  const mock = newMock('running');
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  await page.getByLabel('New instructions', { exact: true }).fill('Use the staging notes instead.');
  await expect(page.getByText('Factory keeps the changes it already made, or says on this ticket if it could not.')).toBeVisible();
  const primary = page.locator('.stop-redirect button:not(.secondary)');
  await expect(primary).toHaveText(['Stop and send']);
  await expect(primary).toHaveCSS('background-color', await colour(page, 'action'));
  await expect(page.getByRole('button', { name: 'Keep going', exact: true })).toBeVisible();
  await shot(page, 'stop-and-send-running');
  await page.getByRole('button', { name: 'Stop and send', exact: true }).click();
  await expect(page.getByText('Starts when the agent has stopped.')).toBeVisible();
  expect(mock.instructions).toEqual([{ body: 'Use the staging notes instead.', steer_job_id: jobID, stop: true, key: expect.any(String) }]);
  expect(mock.instructions[0].key).not.toBe('');
  await page.locator('.request-peek').getByRole('button', { name: 'Close', exact: true }).click();
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByText('Use the staging notes instead.', { exact: true })).toBeVisible();
  await expect(page.getByText('Starts when the agent has stopped.')).toBeVisible();
  expect(mock.cancels).toBe(0);
  expect(mock.followups).toHaveLength(0);
  mock.delivery = 'next_run';
  mock.stopping = false;
  mock.status = 'canceled';
  await expect(page.getByText('Not started. Saved for the next run.')).toBeVisible();
});

test('a failed stop and send keeps the instructions and retry key', async ({ page }) => {
  const mock = newMock('running', { fail: true });
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  const input = page.getByLabel('New instructions', { exact: true });
  await input.fill('Keep this.');
  const send = page.getByRole('button', { name: 'Stop and send', exact: true });
  await send.click();
  await expect(page.getByText('Your message was not sent.', { exact: false })).toBeVisible();
  await expect(input).toHaveValue('Keep this.');
  mock.fail = false;
  await send.click();
  await expect(page.getByText('Starts when the agent has stopped.')).toBeVisible();
  expect(mock.instructions[1].key).toBe(mock.instructions[0].key);
});

test('stop and send falls back to a plain follow-up when the request already ended', async ({ page }) => {
  const mock = newMock('running', { cancelMode: 'already-ended' });
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  await page.getByLabel('New instructions', { exact: true }).fill('Try again with the notes.');
  await page.getByRole('button', { name: 'Stop and send', exact: true }).click();
  await expect.poll(() => mock.instructions.length).toBe(1);
  await expect(page.getByText('It had already finished, so your message was sent as a follow-up.')).toBeVisible();
});

test('the stop controls keep 44px touch targets at phone width', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = newMock('queued');
  await openRequest(page, mock);
  const stop = page.getByRole('button', { name: 'Stop', exact: true });
  const box = await stop.boundingBox();
  // The browser may report 43.99998.
  expect(Math.round((box?.height ?? 0) * 100) / 100).toBeGreaterThanOrEqual(44);
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'stop-queued-phone');
  await stop.click();
  await expect(page.getByText('The ticket will not start. Nothing is deleted, and you can send new instructions afterwards.')).toBeVisible();
  await shot(page, 'stop-confirm-phone');
});

test('stopping a running request says what happens to the changes', async ({ page }) => {
  const mock = newMock('running');
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop', exact: true }).click();
  await expect(page.getByText('The agent stops. Factory keeps the changes it already made, or says on this ticket if it could not. You can send new instructions afterwards.')).toBeVisible();
  await shot(page, 'stop-confirm-running');
});

test('stopping notebook work says the changes from this run are not kept', async ({ page }) => {
  await page.route('**/ui/api/v1/folder/notebooks', (route) => route.fulfill({ json: { notebooks: [{ name: 'fixture', title: 'Fixture' }] } }));
  const mock = newMock('running');
  await openRequest(page, mock);
  await page.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  await expect(page.getByText('Changes it made in this run are not kept.')).toBeVisible();
  await page.getByRole('button', { name: 'Keep going', exact: true }).click();
  await page.getByRole('button', { name: 'Stop', exact: true }).click();
  await expect(page.getByText('The agent stops. Changes it made in this run are not kept. You can send new instructions afterwards.')).toBeVisible();
  await expect(page.getByText('Factory keeps the changes')).toHaveCount(0);
  await shot(page, 'stop-notebook');
});

test('a stopped request says when its changes could not be kept, and offers nothing to approve', async ({ page }) => {
  const mock = newMock('canceled', { limitations: ['The run was stopped, and its changes could not be kept.'] });
  await openRequest(page, mock);
  await expect(page.getByText('The changes from this run could not be kept when it was stopped. New instructions start from the work as it was before this run.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await shot(page, 'stopped-not-kept');
});

test('at phone width both buttons of the new instructions form fit under each other once text is typed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await openRequest(page, newMock('running'));
  await page.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  await page.getByLabel('New instructions', { exact: true }).fill('Use the staging notes instead.');
  const send = (await page.getByRole('button', { name: 'Stop and send', exact: true }).boundingBox())!;
  const keep = (await page.getByRole('button', { name: 'Keep going', exact: true }).boundingBox())!;
  expect(send.height).toBeLessThan(60);
  expect(keep.x + keep.width).toBeLessThanOrEqual(390);
  expect(keep.y).toBeGreaterThanOrEqual(send.y + send.height);
});

test('a run another person started offers no Stop, but keeps the comment box', async ({ page }) => {
  await openRequest(page, newMock('running', { othersRun: true }));
  await expect(page.locator('.thread-result .status').first()).toHaveText('Working');
  await expect(page.getByRole('textbox', { name: 'Add a comment' })).toBeVisible();
  await expect(page.getByRole('button', { name: /^Stop($| and)/ })).toHaveCount(0);
});

test('an admin stops their own ticket from its page and from its card', async ({ page }) => {
  const mock = newMock('running');
  await openRequest(page, mock, 'admin');
  await expect(page.getByRole('button', { name: 'Stop and send new instructions', exact: true })).toBeVisible();
  for (const [name, width, height] of [['1280', 1280, 900], ['390', 390, 844]] as const) for (const colorScheme of ['light', 'dark'] as const) {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme });
    await shot(page, `stop-admin-${name}-${colorScheme}`);
  }
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.locator('.request-peek').getByRole('button', { name: 'Close', exact: true }).click();
  const card = page.locator('article.ticket').filter({ has: page.locator(`[data-thread-id="${threadID}"]`) });
  await card.hover();
  await card.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Stop', exact: true }).click();
  await page.getByRole('group', { name: 'Confirm stop' }).getByRole('button', { name: 'Stop', exact: true }).click();
  await expect.poll(() => mock.cancels).toBe(1);
});

test('an admin gets no Stop on a ticket whose run they may only stop from its job page', async ({ page }) => {
  await openRequest(page, newMock('running', { othersRun: true }), 'admin');
  await expect(page.locator('.thread-result .status').first()).toHaveText('Working');
  await expect(page.getByRole('button', { name: /^Stop($| and)/ })).toHaveCount(0);
});
