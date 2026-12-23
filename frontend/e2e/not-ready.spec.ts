import { chooseOption } from './controls.js';
import { expect, test } from './fixture.js';
import type { Page, Route, TestInfo } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A not_ready answer means the server refused before it ran the request. Reads retry on their own;
// writes never retry, so the person decides whether to send again.
const notReady = { status: 503, json: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } };
const finalMessage = 'Factory is not responding. Check that it is running, then reload this page.';
const writeMessage = 'Factory is starting up or busy. Nothing was sent. Try again.';
const threadsURL = '**/ui/api/v1/threads?limit=50';
const created = '2026-01-01T12:00:00Z';

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

// countRequests counts GET calls to the thread list, so retries are visible.
function countRequests(page: Page, urlPart: string) {
  let count = 0;
  page.on('request', (request) => {
    if (request.method() === 'GET' && request.url().includes(urlPart)) count++;
  });
  return () => count;
}

test('a refused assignment opens the draft and reuses its key on Send', async ({ page }, testInfo) => {
  const keys: string[] = [];
  await page.route('**/ui/api/v1/threads', (route) => {
    keys.push(route.request().headers()['idempotency-key']);
    return route.fulfill(notReady);
  });
  await signInAsOperator(page, await runtime(testInfo));
  await page.getByRole('button', { name: 'New request' }).click();
  await page.getByRole('dialog').getByLabel('Request', { exact: true }).fill('Check the opening hours.');
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  const ticket = page.locator('.draft-ticket');
  await expect(ticket.locator('[data-message="error"]')).toContainText(writeMessage);
  expect(keys).toHaveLength(1);
  expect(keys[0]).toBeTruthy();
  await ticket.getByRole('button', { name: 'Send' }).click();
  await expect.poll(() => keys).toEqual([keys[0], keys[0]]);
});

test('a read that gets not_ready is retried, and the board loads without an error', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  const thread = { id: 'not-ready-thread', status: 'done', created_at: created, updated_at: created };
  // Registered first so it answers once the 503 below is used up.
  await page.route(threadsURL, (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(threadsURL, (route: Route) => route.fulfill(notReady), { times: 1 });
  const threadReads = countRequests(page, '/ui/api/v1/threads?limit=50');

  await signInAsOperator(page, fixture);

  await expect(page.getByRole('region', { name: 'Your requests', exact: true })).toBeVisible();
  await expect(page.locator(`[data-thread-id="${thread.id}"]`)).toBeVisible();
  await expect(page.locator('#root').getByText(finalMessage)).toHaveCount(0);
  await expect(page.locator('#root').getByText(writeMessage)).toHaveCount(0);
  await expect(page.locator('.notice.error')).toHaveCount(0);
  expect(threadReads()).toBeGreaterThanOrEqual(2);
});

test('a read that keeps getting not_ready shows the final sentence once', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await page.route(threadsURL, (route: Route) => route.fulfill(notReady));
  const threadReads = countRequests(page, '/ui/api/v1/threads?limit=50');

  await signInAsOperator(page, fixture);

  await expect(page.locator('#root').getByText(finalMessage)).toBeVisible({ timeout: 20_000 });
  await expect(page.locator('#root').getByText(finalMessage)).toHaveCount(1);
  expect(threadReads()).toBeGreaterThanOrEqual(4);
});

test('a write that gets not_ready is not retried', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  let posts = 0;
  await page.route('**/ui/api/v1/schedules', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { schedules: [] } });
    posts++;
    return route.fulfill(notReady);
  });

  await signInAsOperator(page, fixture);
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  await chooseOption(page.locator('#schedule-repository'), 'fixture');
  await page.locator('#schedule-task').fill('Tidy the notes.');
  await page.getByRole('button', { name: 'Create schedule' }).click();

  await expect(page.locator('#root').getByText(writeMessage)).toBeVisible();
  await page.waitForTimeout(4_500);
  expect(posts).toBe(1);
  await expect(page.locator('#root').getByText(finalMessage)).toHaveCount(0);
});

test('the final sentence shows once in project scope too', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await page.route(threadsURL, (route: Route) => route.fulfill(notReady));
  // The project list loads fine, so the only error on the board is the one for the request list.
  await page.route('**/ui/api/v1/threads?scope=project**', (route: Route) => route.fulfill({ json: { threads: [], has_more: false } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await expect(page.locator('#root').getByText(finalMessage)).toHaveCount(1, { timeout: 20_000 });
  await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
  await expect(page.locator('#root').getByText(finalMessage)).toHaveCount(1, { timeout: 20_000 });
});
