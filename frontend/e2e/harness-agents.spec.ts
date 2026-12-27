import { mockAISetup } from './ai-setup-mocks.js';
import { chooseOption, chooseProject, nativeField } from './controls.js';
import { openModel } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Several named agents: each has its own form on its own page, the setup under a draft has an Agent select, and a key shared
// by providers is noted.
const harnessPath = '**/ui/api/v1/harness';
const screenshotDir = process.env.HARNESS_UI_SHOT_DIR;
const aiRegion = (page: Page) => page.getByRole('region', { name: 'AI model', exact: true });

// openSettings opens the setup under a draft, which is the one form that covers every agent.
async function openSettings(page: Page) {
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill('Tidy the footer links');
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Finish agent setup here', exact: true }).click();
}

async function openAgent(page: Page, name: string) {
  await page.evaluate((agent) => { location.hash = '#agents/' + agent; }, name);
  await openModel(page);
}

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

const idle = { revision: 1, validation: 1, status: 'unvalidated', confirmed: false };
const snapshot = {
  settings: { ...idle, provider: 'anthropic', model: 'sonnet' },
  worker_online: true,
  execution_ready: false,
  worker_models: [{ provider: 'anthropic', model: 'sonnet' }],
  saved_keys: [{ provider: 'anthropic', saved_at: '2026-12-01T00:00:00Z' }],
  api_key_providers: ['anthropic'],
  agents: [
    { name: 'claude', label: 'Claude Code', adapter: 'claude', ready: false, settings: { ...idle, provider: 'anthropic', model: 'sonnet' }, worker_models: [{ provider: 'anthropic', model: 'sonnet' }], api_key_providers: ['anthropic'] },
    { name: 'opencode', label: 'OpenCode', adapter: 'opencode', ready: false, settings: { ...idle, provider: 'anthropic', model: 'opus' }, worker_models: [{ provider: 'anthropic', model: 'opus' }], api_key_providers: ['anthropic'] },
    // Pi reads its own sign-in and reports no API key providers, as the Worker does.
    { name: 'pi', label: 'Pi', adapter: 'a2a-pi', ready: false, settings: { ...idle, provider: 'openai', model: 'gpt-5' }, worker_models: [{ provider: 'openai', model: 'gpt-5' }], api_key_providers: [] },
  ],
};

async function stubHarness(page: Page) {
  await mockAISetup(page);
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page dropped this read while it was in flight.
      await route.fulfill({ response, json: { ...body, execution_ready: false, agents: snapshot.agents.map(({ name, label, ready }) => ({ name, label, ready })) } });
    });
  }
  // The real server does not know these agents, so it has no tickets of theirs.
  await page.route('**/ui/api/v1/users/agent/*/work', (route) => {
    const id = route.request().url().split('/').at(-2);
    const none = { tickets: [], more: false };
    return route.fulfill({ json: { user: { kind: 'agent', id, name: snapshot.agents.find((item) => item.name === id)?.label, me: false }, working: none, next: none, waiting: none, finished: none } });
  });
  // The GET is the snapshot above; a POST is answered with the agent's settings unchanged, since this spec does not test saving.
  await page.route(harnessPath, (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: snapshot });
    const body = JSON.parse(route.request().postData() || '{}') as { agent?: string };
    const agent = snapshot.agents.find((item) => item.name === body.agent);
    return route.fulfill({ json: agent ? agent.settings : snapshot.settings });
  });
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Board', exact: true })).toBeVisible();
}

test('the agent picker submits the stored agent and model IDs', async ({ page }) => {
  await stubHarness(page);
  await signInAsOperator(page, await runtime());
  await openSettings(page);
  const region = aiRegion(page);
  await chooseOption(region.getByLabel('Agent', { exact: true }), { label: 'OpenCode' });
  await region.getByLabel('API key for Anthropic', { exact: true }).fill('test-only');
  const save = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/harness'));
  await region.getByRole('button', { name: 'Use this model for OpenCode' }).click();
  expect((await save).postDataJSON()).toMatchObject({ agent: 'opencode', model: 'opus' });
});

test('each agent has its own form on its own page', { tag: '@core' }, async ({ page }) => {
  await stubHarness(page);
  await signInAsOperator(page, await runtime());
  const region = aiRegion(page);
  await openAgent(page, 'claude');
  await expect(region.getByLabel('Agent', { exact: true })).toHaveCount(0);
  await expect(region.getByLabel('API key for Anthropic', { exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('sonnet');
  await region.getByLabel('API key for Anthropic', { exact: true }).fill('test-only');
  // OpenCode has its own model, and a key typed for Claude Code does not carry over.
  await openAgent(page, 'opencode');
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('opus');
  await expect(region.getByLabel('API key for Anthropic', { exact: true })).toHaveValue('');
  const save = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/harness'));
  await region.getByRole('button', { name: 'Use this model', exact: true }).click();
  expect((await save).postDataJSON()).toMatchObject({ action: 'validate', agent: 'opencode', use: true });
  // Pi reports no API key providers, so its page asks for no key.
  await openAgent(page, 'pi');
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('gpt-5');
  await expect(page.getByLabel('API key for Anthropic', { exact: true })).toHaveCount(0);
  await expect(page.getByText('API key', { exact: true })).toHaveCount(0);
});

test('two agents show an Agent select and keep their forms separate', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubHarness(page);
  await signInAsOperator(page, fixture);
  await openSettings(page);
  const region = aiRegion(page);
  const agent = region.getByLabel('Agent', { exact: true });
  await expect(agent).toBeVisible();
  await expect(nativeField(agent).locator('option')).toHaveText(['Claude Code', 'OpenCode', 'Pi']);
  await expect(agent).toHaveAccessibleDescription('Claude Code Each agent has its own settings.');
  await region.getByRole('button', { name: 'About agents' }).click();
  await expect(region.locator('#agent-hint')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(region.locator('#agent-hint')).toBeHidden();
  await expect(region.getByRole('button', { name: 'Use this model for Claude Code', exact: true })).toBeVisible();

  // Claude Code uses Anthropic, so its form asks for an Anthropic key.
  await expect(region.getByLabel('API key for Anthropic', { exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('sonnet');

  // OpenCode has its own model, and its key is the same Anthropic key.
  await chooseOption(agent, 'opencode');
  await expect(region.getByRole('button', { name: 'Use this model for OpenCode', exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('opus');

  // Pi reports no API key providers, so its form has no key box and nothing from Claude Code carries over.
  await chooseOption(agent, 'pi');
  await expect(region.getByRole('button', { name: 'Use this model for Pi', exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('gpt-5');
  await expect(region.getByLabel('API key for Anthropic', { exact: true })).toHaveCount(0);

  await chooseOption(agent, 'claude');
  await expect(region.getByLabel('API key for Anthropic', { exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('sonnet');
});

test('a key that another agent also uses is noted on its form', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubHarness(page);
  await signInAsOperator(page, fixture);
  const region = aiRegion(page);
  // Claude Code and OpenCode both use the Anthropic key, so each names the other.
  await openAgent(page, 'claude');
  await expect(region.getByText('Removing or replacing this key also affects OpenCode.')).toBeVisible();
  await openAgent(page, 'opencode');
  await expect(region.getByText('Removing or replacing this key also affects Claude Code.')).toBeVisible();
  // Pi reports no key providers, so no key is shared with it.
  await openAgent(page, 'pi');
  await expect(region.getByText('Removing or replacing this key also affects')).toHaveCount(0);
});

test('the pages of two agents for review', async ({ page }) => {
  test.skip(!screenshotDir, 'HARNESS_UI_SHOT_DIR is not set');
  const fixture = await runtime();
  await mkdir(screenshotDir as string, { recursive: true });
  await stubHarness(page);
  const viewports = [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const;
  await signInAsOperator(page, fixture);
  for (const [label, viewport] of viewports) {
    await page.setViewportSize(viewport);
    await openAgent(page, 'claude');
    await expect(aiRegion(page).getByText('Removing or replacing this key also affects OpenCode.')).toBeVisible();
    await page.screenshot({ path: join(screenshotDir as string, `${label}-agent-claude.png`), fullPage: true });
    await openAgent(page, 'pi');
    await expect(aiRegion(page).getByText('Removing or replacing this key also affects')).toHaveCount(0);
    await page.screenshot({ path: join(screenshotDir as string, `${label}-agent-pi.png`), fullPage: true });
  }
});
