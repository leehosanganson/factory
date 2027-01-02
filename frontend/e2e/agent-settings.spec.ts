import { colour } from './colours.js';
import { expect, test } from './fixture.js';
import { claude, mockAgents, nothingChosen, openAgent } from './agents-mock.js';
import type { Locator, Page } from '@playwright/test';
import { openAccount } from './controls.js';

const machine = { id: 'mac-mini', online: true, paused: false, running: 0, sandboxed: true, needs_update: false, harnesses: [], agents: [] };

async function team(page: Page) {
  const agent = claude({ custom: 'Builder', role: 'Features and fixes', instructions: 'Test first.', profile_revision: '1' });
  const mock = await mockAgents(page, [agent]);
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [machine] } }));
  mock.setups = [{ worker: 'mac-mini', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/account/agents', route => route.fulfill({ json: { limits: true, agents: [{ id: 'one', name: 'Release bot', last_used_at: new Date().toISOString() }] } }));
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

test('the profile header starts at the same edge as the user', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await team(page);
  await openAgent(page, '#agents/claude', info);
  const profile = page.locator('.agent-head');
  await expect(profile).toBeVisible();
  expect((await page.locator('h1').boundingBox())!.x).toBeCloseTo((await profile.boundingBox())!.x, 0);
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
  await expect(main.locator('.agent-head .agent-state')).toHaveText('Update Factory');
  await expect(main.getByText('Choose a model')).toBeVisible();
  await expect(main.getByText('Ready', { exact: true })).toBeVisible();
  const builder = main.getByRole('link', { name: 'Builder' });
  await expect(builder).toHaveAttribute('href', '#agents/claude');
  expect(await builder.locator('[data-face]').boundingBox()).toMatchObject({ width: 36, height: 36 });
  await expect(main).toContainText('Active runs2');
  const pencil = main.getByRole('button', { name: 'Rename compute' });
  await pencil.press('Enter');
  await expect(main.getByLabel('Name', { exact: true })).toBeFocused();
  await main.getByRole('button', { name: 'Cancel' }).press('Enter');
  await expect(pencil).toBeFocused();
  await pencil.click();
  await main.getByLabel('Name', { exact: true }).fill('Build host');
  await page.reload();
  await main.getByRole('button', { name: 'Save' }).click();
  await expect(main.getByRole('heading', { name: 'Build host' })).toBeVisible();
  await expect(pencil).toBeFocused();
  await main.getByRole('button', { name: 'Pause' }).click();
  await expect(main.getByText('Paused')).toBeVisible();
  await main.getByRole('button', { name: 'Resume' }).click();
  await expect(main.getByRole('button', { name: 'Pause' })).toBeVisible();
  await main.getByRole('link', { name: 'Back to Compute' }).click();
  await main.getByRole('link', { name: /homelab/ }).click();
  await expect(main.getByText(/Last seen/)).toBeVisible();
  const ask = main.getByRole('button', { name: 'Forget compute' });
  await ask.press('Enter');
  const cancel = main.getByRole('button', { name: 'Cancel' });
  await expect(cancel).toBeFocused();
  await cancel.press('Enter');
  await expect(ask).toBeFocused();
  await ask.click();
  const forget = main.getByRole('button', { name: 'Forget', exact: true });
  await forget.click();
  await expect(main.getByText(/Still online/)).toBeVisible();
  await forget.click();
  await expect(main.getByText('Remove its agents first.')).toBeVisible();
  await forget.click();
  await expect(page).toHaveURL(/#settings\/compute$/);
  await expect(main.getByRole('listitem')).toHaveCount(1, { timeout: 2500 });
});

test('search by service, supersede a late test and manage a saved key', async ({ page }, info) => {
  const { agent, mock } = await team(page);
  mock.agents.push(claude({ name: 'tester', custom: 'Tester' }));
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
  const warning = page.getByText(/also affects Tester/);
  await expect(warning).toHaveCount(0);
  await page.getByRole('button', { name: 'Replace key' }).click();
  await expect(warning).toBeVisible();
  await key.fill('test-only');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(key).toHaveCount(0);
  expect(mock.writes.some(write => write.api_key === 'test-only')).toBeTruthy();
  await expect(page.getByRole('button', { name: 'Remove saved key' })).toHaveCSS('color', await colour(page, 'bad'));
  await page.getByRole('button', { name: 'Remove saved key' }).click();
  await expect(warning).toBeVisible();
  await page.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Remove saved key' })).toHaveCount(0);
  expect(mock.writes.some(write => write.remove_key)).toBeTruthy();
});

test('a mistyped model offers nearby choices for search and manual entry', async ({ page }, info) => {
  const { agent, mock } = await team(page);
  agent.models.push({ provider: 'google', model: 'opux' });
  await openAgent(page, '#agents/claude/model', info);
  const search = page.getByRole('searchbox', { name: 'Search models or services' });
  await search.fill('z'.repeat(200));
  await expect(page.getByText('No matching models')).toBeVisible();
  await search.fill('opuz');
  await expect(page.getByRole('button', { name: 'opus' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'opux' })).toBeVisible();
  await search.clear();
  await page.getByRole('button', { name: 'Type a model' }).click();
  await page.getByLabel('Model name').fill('opuz');
  const hints = page.getByRole('group', { name: 'Similar models' });
  await expect(hints.getByRole('button')).toHaveCount(1);
  expect(mock.writes).toHaveLength(0);
  await hints.getByRole('button', { name: 'opus' }).press('Enter');
  await expect(page.getByRole('button', { name: /opus In use/ })).toBeVisible();
  expect(mock.writes[0]).toMatchObject({ action: 'save', provider: 'anthropic', model: 'opus' });
  await expect(hints).toHaveCount(0);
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

test('members see no model in use when the only choice failed', async ({ page }, info) => {
  const { agent } = await team(page);
  agent.settings = { ...agent.settings, model: 'opus', confirmed: false, status: 'failed' };
  await openAgent(page, '#agents/claude', info, 'submitter');
  await expect(page.locator('.agent-row').filter({ hasText: 'Model' })).toHaveText('ModelNot in use');
});

for (const kept of [{ provider: 'anthropic', model: 'sonnet' }, { provider: 'local', model: 'typed-model' }, { provider: '', model: '' }]) {
  const name = kept.model || 'Harness default';
  test(`a member sees ${name} after a failed choice`, async ({ page }, info) => {
    const { agent } = await team(page);
    agent.settings = { ...agent.settings, model: 'opus', confirmed: false, status: 'failed', in_use: kept };
    await openAgent(page, '#agents/claude', info, 'submitter');
    await expect(page.locator('.agent-row').filter({ hasText: 'Model' })).toHaveText('Model' + name);
  });

  test(`a failed choice keeps ${name} in use and going back only saves`, async ({ page }, info) => {
    const { agent, mock } = await team(page);
    agent.settings = { ...agent.settings, model: 'opus', confirmed: false, status: 'failed', failure_reason: 'model_unavailable', in_use: kept };
    await openAgent(page, '#agents/claude', info);
    await expect(page.locator('.agent-head')).toContainText('Ready');
    await page.getByRole('link', { name, exact: true }).click();
    const failed = page.getByRole('button', { name: 'opus Failed' });
    const working = page.getByRole('button', { name: name + ' In use' });
    await expect(failed).toHaveAttribute('aria-pressed', 'true');
    await expect(working).toHaveAttribute('aria-pressed', 'false');
    await expect(page.getByRole('listitem').filter({ has: failed }).getByText(/Replace key|Remove saved key/)).toHaveCount(0);
    if (kept.provider === 'anthropic') {
      await page.getByRole('button', { name: 'Replace key' }).click();
      await expect(page.getByText(/Pick another model/)).toHaveCount(0);
      await page.getByRole('button', { name: 'Cancel' }).click();
    }
    await working.click();
    await expect(working).toHaveAttribute('aria-pressed', 'true');
    await expect(failed).toHaveCount(0);
    expect(mock.writes).toHaveLength(1);
    expect(mock.writes[0]).toMatchObject({ action: 'save', ...kept });
    expect(mock.writes[0]).not.toHaveProperty('api_key');
  });
}

test('an older server reports only the failed choice until a retry passes', async ({ page }, info) => {
  const { mock } = await team(page);
  mock.failure = 'timeout';
  await openAgent(page, '#agents/claude/model', info);
  await page.getByRole('button', { name: 'opus' }).click();
  await expect(page.getByRole('button', { name: 'opus Failed' })).toBeVisible();
  await expect(page.getByText('In use')).toHaveCount(0);
  await expect(page.getByText(/Replace key|Remove saved key/)).toHaveCount(0);
  mock.failure = 'authentication_rejected';
  await page.getByRole('button', { name: 'opus Failed' }).click();
  await expect(page.getByRole('button', { name: 'Replace key' })).toBeVisible();
  mock.failure = undefined;
  await page.getByRole('button', { name: 'opus Failed' }).click();
  await expect(page.getByRole('button', { name: 'opus In use' })).toBeVisible();
});

async function phoneTarget(locator: Locator) {
  const bounds = await locator.boundingBox();
  expect(bounds?.width).toBeGreaterThanOrEqual(44);
  expect(bounds?.height).toBeGreaterThanOrEqual(44);
}

test('a failed test explains the next step under the model and asks for a missing key only for login failures', async ({ page }, info) => {
  const { mock } = await team(page);
  mock.agents.push(claude({ name: 'tester', custom: 'Tester' }));
  mock.savedKeys = [];
  mock.failure = 'model_unavailable';
  await openAgent(page, '#agents/claude/model', info);
  const row = page.getByRole('listitem').filter({ has: page.getByRole('button', { name: /^opus/ }) });
  const key = row.getByLabel('API key for Anthropic');
  await row.getByRole('button').press('Enter');
  await expect(row).toContainText('Anthropic does not offer opus. Pick another model.');
  await expect(key).toHaveCount(0);
  mock.failure = 'credentials_unavailable';
  await row.getByRole('button').press('Enter');
  await expect(row).toContainText('Add an API key for Anthropic.');
  await expect(key).toBeVisible();
  await expect(page.getByText(/also affects/)).toHaveCount(0);
  mock.failure = undefined;
  await key.fill('test-only');
  await key.press('Enter');
  await expect(row).toContainText('In use');
  await expect(key).toHaveCount(0);
});

test('all harness reasons appear beside the right harness; remove agents before forgetting', async ({ page }, info) => {
  const { agent } = await team(page);
  agent.worker = 'mac-mini';
  agent.settings = nothingChosen();
  const messages = {
    offline: 'Offline', checking: 'Checking', needs_model: 'Choose a model', update_worker: 'Update Factory',
    not_ready: 'Not ready. Check the sandbox.', credentials_unavailable: 'Sign in on the compute.',
    authentication_rejected: 'Sign in again on the compute.', unknown_provider: 'Check the harness settings on the compute.',
    model_unavailable: 'Check the harness settings on the compute.', provider_unreachable: 'Check the network connection.',
    timeout: 'The check timed out. Try again.', unknown: 'Check the harness on the compute.',
  };
  const harnesses = Object.keys(messages).map(reason => ({ name: 'test-' + reason, ready: false, reason }));
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [{ ...machine, online: false, harnesses, agents: [{ name: 'claude', label: 'Builder' }] }] } }));
  await openAgent(page, '#settings/compute/mac-mini', info);
  for (const [code, message] of Object.entries(messages)) {
    await expect(page.getByRole('listitem').filter({ has: page.getByText('test-' + code, { exact: true }) })).toContainText(message);
  }
  await expect(page.getByText(/Remove its agents before/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Forget compute' })).toHaveCount(0);
  await page.getByRole('link', { name: 'Builder' }).click();
  await expect(page.getByRole('link', { name: 'mac-mini' })).toBeVisible();
  await expect(page.getByText('Harness default')).toBeVisible();
  await expect(page.locator('a[href$="/model"]')).toHaveCount(0);
});

for (const action of ['rename', 'pause']) test('compute errors on ' + action + ' keep the last known state and the draft', async ({ page }, info) => {
  await team(page);
  const errors = [
    ['name_taken', 'That name is taken. Choose another.'],
    ['too_many', 'Too many named or paused machines. Forget an unused one first.'],
    ['conflict', 'This server cannot save compute changes. Contact the server admin.'],
    ['gone', 'This compute is gone. Return to Compute.'],
    ['network', 'Lost connection to Factory. Reconnect and check the change.'],
  ];
  await page.route('**/ui/api/v1/compute/*', route => {
    const [code] = errors.shift()!;
    if (code === 'network') return route.abort();
    return code === 'gone' ? route.fulfill({ status: 404 }) : route.fulfill({ status: 409, json: { error: { code } } });
  });
  await openAgent(page, '#settings/compute/mac-mini', info);
  const name = page.getByRole('textbox', { name: 'Name', exact: true });
  if (action === 'rename') {
    await page.getByRole('button', { name: 'Rename compute' }).press('Enter');
    await name.fill('Build host');
  }
  for (const [, message] of [...errors]) {
    await page.getByRole('button', { name: action === 'rename' ? 'Save' : 'Pause', exact: true }).click();
    await expect(page.getByText(message)).toBeVisible();
    await expect(page.getByRole('button', { name: 'Pause' })).toBeEnabled();
    if (action === 'rename') await expect(name).toHaveValue('Build host');
  }
});

test('a member opening Compute stays on the board without reading the compute', async ({ page }, info) => {
  await team(page);
  let reads = 0;
  await page.route('**/ui/api/v1/compute', route => { reads++; return route.fulfill({ status: 403 }); });
  await page.route('**/ui/api/v1/joined-compute', route => { reads++; return route.fulfill({ status: 403 }); });
  await openAgent(page, '#settings/compute', info, 'submitter');
  await page.reload();
  await expect(page.getByRole('heading', { level: 1, name: 'Board', exact: true })).toBeVisible();
  expect(reads).toBe(0);
  await expect(page.getByRole('button', { name: 'Add compute' })).toHaveCount(0);
});

test('an older server still shows agents without profiles or compute links', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude()]);
  mock.setups = [{ worker: 'mac-mini', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ status: 404 }));
  await openAgent(page, '#settings/compute', info);
  await expect(page.getByText('This server does not support Compute.')).toBeVisible();
  await page.getByRole('link', { name: 'Back to Settings' }).click();
  await page.getByRole('main').getByRole('link', { name: /Users/ }).first().click();
  const links = page.locator('a[href^="#settings/compute"]');
  await expect(page.getByRole('link', { name: /Claude Code/ })).toContainText('mac-mini');
  await expect(links).toHaveCount(0);
  await page.getByRole('link', { name: /Claude Code/ }).click();
  await expect(page.getByText('mac-mini')).toBeVisible();
  await expect(links).toHaveCount(0);
  await expect(page.getByText(/Could not load this profile/)).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'sonnet' })).toBeVisible();
});

test('phone rows fit long names and the last model scrolls above the bar', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { agent } = await team(page);
  agent.custom = 'Builder'.padEnd(40, 'x');
  agent.role = 'Features'.padEnd(100, 'x');
  agent.models.push(...Array.from({ length: 30 }, (_, i) => ({ provider: 'anthropic', model: 'model-' + i })));
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [{ ...machine, name: 'Office'.padEnd(40, 'x'), agents: Array(6).fill({ name: agent.name, label: agent.custom }) }] } }));
  await openAgent(page, '#users', info);
  const main = page.getByRole('main');
  await expect(main.getByText(agent.custom)).toBeVisible();
  await phoneTarget(main.getByRole('button', { name: 'Add agent' }));
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await main.getByRole('link', { name: 'Compute', exact: true }).click();
  await phoneTarget(main.getByRole('link', { name: 'Add compute' }));
  const list = main.getByRole('link', { name: /Office/ });
  await expect(list.locator('small')).toHaveCSS('text-overflow', 'ellipsis');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await list.click();
  const pause = main.getByRole('button', { name: 'Pause' });
  await expect(pause).toBeVisible();
  await phoneTarget(pause);
  await phoneTarget(main.getByRole('button', { name: 'Rename compute' }));
  await main.getByRole('link', { name: /Builder/ }).first().click();
  await phoneTarget(main.getByRole('button', { name: 'Edit agent' }));
  await phoneTarget(main.getByRole('button', { name: 'Remove agent' }));
  await main.getByRole('link', { name: 'sonnet' }).click();
  const last = main.getByRole('button', { name: 'model-29' });
  await expect(last).toBeVisible();
  await phoneTarget(last);
  await phoneTarget(main.getByRole('button', { name: 'Replace key' }));
  await phoneTarget(main.getByRole('button', { name: 'Remove saved key' }));
  await page.mouse.move(200, 400);
  await page.mouse.wheel(0, 5000);
  await expect(last).toBeInViewport({ ratio: 1 });
  const bounds = (await last.boundingBox())!;
  expect(bounds.y + bounds.height).toBeLessThanOrEqual((await page.locator('.phone-bar').boundingBox())!.y);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
});

test('signing out clears personal, managed, edit, model and compute drafts', async ({ page }, info) => {
  await team(page);
  await openAgent(page, '#agents/+', info);
  const go = (hash: string) => page.evaluate(value => { location.hash = value; }, hash);
  const name = page.getByLabel('Name', { exact: true });
  await page.getByLabel('Responsibility').fill('Draft managed');
  await page.getByRole('button', { name: 'I run it' }).click();
  await page.getByPlaceholder('Release bot').fill('Draft personal');
  await go('#agents/claude');
  await page.getByRole('button', { name: 'Edit agent' }).click();
  await name.fill('Draft profile');
  await page.reload();
  await page.getByRole('link', { name: 'sonnet' }).click();
  await page.getByRole('button', { name: 'Type a model' }).click();
  await page.getByLabel('Model name').fill('Draft model');
  await go('#settings/compute/mac-mini');
  await page.getByRole('button', { name: 'Rename compute' }).click();
  await name.fill('Draft compute');
  const drafts = () => page.evaluate(() => Object.values(sessionStorage).filter(value => value.includes('Draft ')));
  expect(await drafts()).toHaveLength(5);
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  expect(await drafts()).toEqual([]);
});
