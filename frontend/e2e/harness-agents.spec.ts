import { chooseOption, nativeField } from './controls.js';
import { visitSettings } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Two named agents: the Agent select appears, each agent keeps its own form, and a key shared by providers is noted.
const harnessPath = '**/ui/api/v1/harness';
const screenshotDir = process.env.HARNESS_UI_SHOT_DIR;
const aiRegion = (page: Page) => page.getByRole('region', { name: 'AI model settings', exact: true });
const openSettings = (page: Page) => visitSettings(page, 'ai-model');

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
  await openSettings(page);
  await expect(aiRegion(page).getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
}

test('the agent picker submits the stored agent and model IDs', async ({ page }) => {
  await stubHarness(page);
  await signInAsOperator(page, await runtime());
  const region = aiRegion(page);
  await chooseOption(region.getByLabel('Agent', { exact: true }), { label: 'OpenCode' });
  await region.getByLabel('API key for anthropic', { exact: true }).fill('test-only');
  const save = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/harness'));
  await region.getByRole('button', { name: 'Use this model for OpenCode' }).click();
  expect((await save).postDataJSON()).toMatchObject({ agent: 'opencode', model: 'opus' });
});

test('two agents show an Agent select and keep their forms separate', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubHarness(page);
  await signInAsOperator(page, fixture);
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
  await expect(region.getByLabel('API key for anthropic', { exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('sonnet');

  // OpenCode has its own model, and its key is the same Anthropic key.
  await chooseOption(agent, 'opencode');
  await expect(region.getByRole('button', { name: 'Use this model for OpenCode', exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('opus');

  // Pi reports no API key providers, so its form has no key box and nothing from Claude Code carries over.
  await chooseOption(agent, 'pi');
  await expect(region.getByRole('button', { name: 'Use this model for Pi', exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('gpt-5');
  await expect(region.getByLabel('API key for anthropic', { exact: true })).toHaveCount(0);

  await chooseOption(agent, 'claude');
  await expect(region.getByLabel('API key for anthropic', { exact: true })).toBeVisible();
  await expect(nativeField(region.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('sonnet');
});

test('a key that another agent also uses is noted on its form', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubHarness(page);
  await signInAsOperator(page, fixture);
  const region = aiRegion(page);
  const agent = region.getByLabel('Agent', { exact: true });
  // Claude Code and OpenCode both use the Anthropic key, so each names the other.
  await expect(region.getByText('This key is also used by OpenCode.')).toBeVisible();
  await expect(region.getByText('Removing or replacing this key also affects OpenCode.')).toBeVisible();
  await chooseOption(agent, 'opencode');
  await expect(region.getByText('This key is also used by Claude Code.')).toBeVisible();
  // Pi reports no key providers, so no key is shared with it.
  await chooseOption(agent, 'pi');
  await expect(region.getByText('This key is also used by')).toHaveCount(0);
});

test('the two-agent settings page for review', async ({ page }) => {
  test.skip(!screenshotDir, 'HARNESS_UI_SHOT_DIR is not set');
  const fixture = await runtime();
  await mkdir(screenshotDir as string, { recursive: true });
  await stubHarness(page);
  const viewports = [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const;
  await signInAsOperator(page, fixture);
  for (const [label, viewport] of viewports) {
    await page.setViewportSize(viewport);
    await chooseOption(aiRegion(page).getByLabel('Agent', { exact: true }), 'claude');
    await expect(aiRegion(page).getByText('This key is also used by OpenCode.')).toBeVisible();
    await page.screenshot({ path: join(screenshotDir as string, `${label}-agent-claude.png`), fullPage: true });
    await chooseOption(aiRegion(page).getByLabel('Agent', { exact: true }), 'pi');
    await expect(aiRegion(page).getByText('This key is also used by')).toHaveCount(0);
    await page.screenshot({ path: join(screenshotDir as string, `${label}-agent-pi.png`), fullPage: true });
  }
});
