import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// The agent choice is shown only when two or more agents are configured. The
// agent list comes from the real session response; the request calls are mocked so
// each state is deterministic.
const agents = [
  { name: 'claude', label: 'Claude Code', ready: false },
  { name: 'codex', label: 'Codex', ready: true },
];
const baseTime = '2026-12-09T10:00:00Z';

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, agents: sessionAgents } });
  });
  await page.route('**/ui/api/v1/jobs**', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { jobs: [], has_more: false } });
    submitted.body = JSON.parse(route.request().postData() || '{}');
    return route.fulfill({ status: 202, json: { job: { id: 'agent-job', status: 'queued', created_at: baseTime, updated_at: baseTime }, replayed: false } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Queue a request' })).toBeVisible();
}

test('the agent choice appears with two agents and sends the picked agent', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  const select = page.getByLabel('Agent', { exact: true }).first();
  await expect(select).toBeVisible();
  await expect(select).toHaveValue('');
  await expect(select.locator('option').nth(0)).toHaveText('Automatic');
  await expect(select.locator('option', { hasText: 'Claude Code (not ready)' })).toHaveCount(1);
  await expect(select.locator('option', { hasText: 'Codex (not ready)' })).toHaveCount(0);
  await shot(page, 'agent-select-desktop');
  await select.selectOption('codex');
  await page.getByLabel('Task', { exact: true }).first().fill('Tidy the notes.');
  await page.getByRole('button', { name: 'Queue request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toMatchObject({ task: 'Tidy the notes.', agent: 'codex' });
});

test('an automatic request sends no agent field', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  await page.getByLabel('Task', { exact: true }).first().fill('Use whichever agent is free.');
  await page.getByRole('button', { name: 'Queue request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).not.toHaveProperty('agent');
});

test('a single agent configuration shows no agent choice', async ({ page }) => {
  const submitted: Submitted = { body: null };
  await openDashboard(page, [agents[1]], submitted);
  await expect(page.getByLabel('Agent', { exact: true })).toHaveCount(0);
});

test('the agent choice fits a phone without sideways scroll', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const submitted: Submitted = { body: null };
  await openDashboard(page, agents, submitted);
  const select = page.getByLabel('Agent', { exact: true }).first();
  await expect(select).toBeVisible();
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
  await shot(page, 'agent-select-phone');
});
