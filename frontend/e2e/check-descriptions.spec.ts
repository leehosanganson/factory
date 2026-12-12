import { expect, test } from '@playwright/test';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// "How it was checked" says what an operator's configured check ran. The server sends the command
// only to operators; everyone else sees the plain "Project check N" wording. The mocked responses
// below mirror what the server sends to each role.
// CHECK_DESCRIPTION_SHOTS, when set to a folder, saves the block at both widths and both colour schemes.
const shotDir = process.env.CHECK_DESCRIPTION_SHOTS;
const threadID = 'check-description-thread';
const created = '2026-01-01T12:00:00Z';

const checkedJob = (checks: Record<string, unknown>[]) => ({
  status: 'succeeded',
  created_at: created,
  updated_at: created,
  specification: { repository: 'fixture', task: 'Run the project checks' },
  verification: { checks, limitations: [] },
});

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// openRequest signs in with token and opens the mocked request, which holds one finished job.
async function openRequest(page: Page, fixture: Runtime, token: string, job: Record<string, unknown>) {
  const thread = { id: threadID, status: 'finished', created_at: created, updated_at: created };
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route: Route) => route.fulfill({ json: { thread, jobs: [{ id: 'check-job', ...job }] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

async function shot(page: Page, name: string, block: Locator) {
  if (!shotDir) return;
  mkdirSync(shotDir, { recursive: true });
  await block.scrollIntoViewIfNeeded();
  await page.mouse.move(0, 0);
  await block.screenshot({ path: join(shotDir, `${name}-${page.viewportSize()?.width ?? 0}.png`) });
}

test('operator sees the command each configured check ran', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.token, checkedJob([
    { name: 'check-01', outcome: 'passed', description: 'npm test' },
    { name: 'check-02', outcome: 'failed', description: 'make lint' },
  ]));
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Ran npm test: passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Ran make lint: failed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project check 1', { exact: false })).toHaveCount(0);
  await shot(page, 'operator-check-descriptions', block);
});

test('teammates and submitters see plain check wording without the command', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.submitterToken, checkedJob([
    { name: 'check-01', outcome: 'passed' },
    { name: 'check-02', outcome: 'failed' },
  ]));
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project check 2 failed.', { exact: true })).toBeVisible();
  await expect(block.locator('code')).toHaveCount(0);
  await shot(page, 'submitter-check-descriptions', block);
});

test('named checks keep their plain words for operators', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.token, checkedJob([
    { name: 'tests', outcome: 'passed' },
    { name: 'website', outcome: 'passed' },
  ]));
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Project tests passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Website pages and links passed.', { exact: true })).toBeVisible();
});
