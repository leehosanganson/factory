import { expect, test } from './fixture.js';
import { claude, mockAgents, nothingChosen, openAgent } from './agents-mock.js';
import type { Page } from '@playwright/test';

async function team(page: Page) {
  const agent = claude({ custom: 'Builder', role: 'Features and fixes', instructions: 'Test first.', profile_revision: '1' });
  const mock = await mockAgents(page, [agent]);
  mock.setups = [{ worker: 'mac-mini', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/account/agents', route => route.fulfill({ json: { agents: [{ id: 'one', name: 'Release bot', last_used_at: new Date().toISOString() }] } }));
  return { agent, mock };
}

for (const role of ['operator', 'submitter'] as const) test(`one list with personal and managed agents for ${role}`, async ({ page }, info) => {
  await team(page);
  await openAgent(page, '#users', info, role);
  const agents = page.getByRole('list', { name: 'Agents' });
  await expect(agents.getByRole('listitem')).toHaveCount(2);
  await expect(agents).toContainText('Features and fixes');
  await expect(agents).toContainText('Release botOnly you');
  await expect(page.getByRole('link', { name: 'Compute', exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
  await page.getByRole('button', { name: 'Add agent' }).click();
  await expect(page.getByRole('button', { name: 'Factory runs it' })).toHaveCount(role === 'operator' ? 1 : 0);
  if (role === 'operator') await page.getByRole('button', { name: 'I run it' }).click();
  await expect(page.getByRole('button', { name: 'Get command' })).toBeVisible();
  await page.goBack();
  await agents.getByRole('link', { name: /Builder/ }).click();
  await expect(page.locator('.agent-instructions')).toContainText('Test first.');
  await expect(page.getByRole('button', { name: 'Edit agent' })).toHaveCount(role === 'operator' ? 1 : 0);
});

test('a conflicting profile keeps the whole draft across reload and shows the other version', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { agent, mock } = await team(page);
  await openAgent(page, '#agents/claude', info);
  const edit = page.getByRole('button', { name: 'Edit agent' });
  await expect(page.locator('.agent-instructions')).toContainText('Test first.');
  await edit.click();
  const dialog = page.getByRole('dialog', { name: 'Edit agent' });
  const instructions = 'Review this.\n' + 'x'.repeat(3987);
  const name = 'Builder'.padEnd(40, 'x');
  await dialog.getByLabel('Name', { exact: true }).fill(name);
  await dialog.getByLabel('Initials').fill('BU');
  await dialog.getByLabel('Responsibility').fill('Review fixes');
  await dialog.getByLabel('How to work').fill(instructions);
  Object.assign(agent, { profile_revision: '2', instructions: 'Another change' });
  await page.reload();
  await edit.click();
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog).toContainText('Someone else changed');
  await dialog.getByRole('button', { name: 'Review changes' }).click();
  await expect(dialog).toContainText('Another change');
  await expect(dialog.getByLabel('How to work')).toHaveValue(instructions);
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog).toBeHidden();
  expect(mock.writes.at(-1)).toMatchObject({ profile_revision: '2', name, initials: 'BU', role: 'Review fixes', instructions });
  await expect(page.locator('.agent-instructions')).toContainText(instructions);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
});

test('compute status, checks, agents, rename, pause, resume and confirmed removal', async ({ page }, info) => {
  await team(page);
  const item = { id: 'mac-mini', online: true, paused: false, sandboxed: true, running: 2, needs_update: true,
    harnesses: [{ name: 'claude', program: 'Claude Code', ready: true }, { name: 'pi', program: 'Pi', ready: false, reason: 'needs_model' }],
    agents: [{ name: 'claude', label: 'Builder' }] };
  const offline = { ...item, id: 'homelab', online: false, running: 0, sandboxed: false, last_seen_at: new Date().toISOString(), harnesses: [], agents: [] };
  const rows = [item, offline];
  const deletions = ['online', 'has_agents'];
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: rows } }));
  await page.route('**/ui/api/v1/compute/*', route => {
    expect(route.request().headers()['x-csrf-token']).toBeTruthy();
    if (route.request().method() === 'PATCH') return route.fulfill({ json: Object.assign(item, route.request().postDataJSON()) });
    const code = deletions.shift();
    if (code) return route.fulfill({ status: 409, json: { error: { code } } });
    rows.pop();
    return route.fulfill({ status: 204 });
  });
  await openAgent(page, '#agents/claude', info);
  const main = page.getByRole('main');
  await main.getByRole('link', { name: 'mac-mini' }).click();
  await expect(main.getByText('Online')).toBeVisible();
  await expect(main.getByText('Needs update')).toBeVisible();
  await expect(main.getByText('Choose a model')).toBeVisible();
  await expect(main.getByText('Ready', { exact: true })).toBeVisible();
  await expect(main.getByRole('link', { name: 'Builder' })).toHaveAttribute('href', '#agents/claude');
  await expect(main).toContainText('Active runs2');
  await main.getByRole('button', { name: 'Rename compute' }).click();
  await main.getByLabel('Name', { exact: true }).fill('Build host');
  await page.reload();
  await main.getByRole('button', { name: 'Save' }).click();
  await expect(main.getByRole('heading', { name: 'Build host' })).toBeVisible();
  await main.getByRole('button', { name: 'Pause' }).click();
  await expect(main.getByText('Paused')).toBeVisible();
  await main.getByRole('button', { name: 'Resume' }).click();
  await expect(main.getByRole('button', { name: 'Pause' })).toBeVisible();
  await main.getByRole('link', { name: 'Back to Compute' }).click();
  await main.getByRole('link', { name: /homelab/ }).click();
  await expect(main.getByText(/Last seen/)).toBeVisible();
  await main.getByRole('button', { name: 'Forget compute' }).click();
  const forget = main.getByRole('button', { name: 'Forget', exact: true });
  await forget.click();
  await expect(main.getByText(/Still online/)).toBeVisible();
  await forget.click();
  await expect(main.getByText('Remove its agents first.')).toBeVisible();
  await forget.click();
  await expect(page).toHaveURL(/#settings\/compute$/);
  await expect(main.getByRole('listitem')).toHaveCount(1);
});

test('search by service, supersede a late test and manage a saved key', async ({ page }, info) => {
  const { agent, mock } = await team(page);
  agent.models.push({ provider: 'google', model: 'gemini' });
  let release!: () => void;
  const slow = new Promise<void>(resolve => { release = resolve; });
  let testing = false;
  await page.route('**/ui/api/v1/harness', async route => {
    if (route.request().method() === 'POST' && route.request().postDataJSON().action === 'validate' && !testing) {
      testing = true;
      await slow;
      return route.fulfill({ json: { ...agent.settings, status: 'failed', failure_reason: 'timeout' } });
    }
    await route.fallback();
  });
  await openAgent(page, '#agents/claude/model', info);
  const search = page.getByRole('searchbox', { name: 'Search models or services' });
  await search.fill('Google');
  await expect(page.getByText('opus')).toHaveCount(0);
  await page.getByRole('button', { name: 'gemini' }).press('Enter');
  await expect.poll(() => testing).toBe(true);
  await search.fill('');
  await page.getByRole('button', { name: 'opus' }).click();
  await expect(page.getByRole('button', { name: /opus Testing/ })).toBeVisible();
  release();
  await expect(page.getByRole('button', { name: /opus In use/ })).toBeVisible();
  await expect(page.getByText(/timed out/)).toHaveCount(0);
  const key = page.getByLabel('API key for Anthropic');
  await expect(key).toHaveCount(0);
  await page.getByRole('button', { name: 'Replace key' }).click();
  await key.fill('test-only');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(key).toHaveCount(0);
  await page.getByRole('button', { name: 'Remove saved key' }).click();
  await expect(page.getByRole('button', { name: 'Remove saved key' })).toHaveCount(0);
  expect(mock.writes.some(write => write.remove_key)).toBeTruthy();
});

test('a harness without a catalogue can test a typed model or return to its default', async ({ page }, info) => {
  const { agent, mock } = await team(page);
  agent.models = [];
  agent.settings = nothingChosen();
  await openAgent(page, '#agents/claude/model', info);
  await page.getByLabel('AI service').fill('local');
  await page.getByLabel('Model name').fill('small');
  await page.reload();
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(page.getByRole('button', { name: /small In use/ })).toBeVisible();
  await page.getByRole('button', { name: 'Harness default' }).click();
  await expect(page.getByRole('button', { name: /Harness default In use/ })).toBeVisible();
  expect(mock.writes.at(-2)).toMatchObject({ action: 'save', model: '', provider: '' });
});
