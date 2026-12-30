import { claude, mockAgents, openAgent } from './agents-mock.js';
import { expect, test } from './fixture.js';

function delayRead() {
  let resolve!: () => void;
  const promise = new Promise<void>(done => { resolve = done; });
  return { promise, resolve };
}

const items = [
  { id: 'git', label: 'Git', kind: 'tool', state: 'available' },
  { id: 'browser', label: 'Browser', kind: 'tool', state: 'reported' },
  { id: 'review', label: 'Code review', kind: 'skill', state: 'reported' },
  { id: 'gh', label: 'GitHub CLI', kind: 'tool', state: 'missing' },
];

test('a member checks tools and skills without assigning', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ custom: 'Pip', role: 'Build', isolation: 'process' })]);
  const report = { items, stale: false, reported_at: new Date().toISOString() };
  await page.route('**/ui/api/v1/agents/claude', route => route.fulfill({ json: { label: 'Pip', role: 'Build', compute: 'Studio', capabilities: report } }));
  await openAgent(page, '#agents/claude', info, 'submitter');
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  const rows = tools.getByRole('listitem');
  await expect(rows.first()).toContainText('GitHub CLI ToolMissing');
  await expect(page.getByText('Studio', { exact: true })).toBeVisible();
  await expect(tools.getByText('Listed by the owner, not checked')).toHaveCount(2);
  await expect(tools.locator('time')).toHaveText('Just now');
  await expect(page.locator('.agent-head .agent-state')).toHaveText('Ready');
  for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) {
    await page.setViewportSize({ width, height });
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await expect(rows).toHaveCount(4);
      if (!info.repeatEachIndex) await page.screenshot({ path: info.outputPath(`profile-${width}-${colorScheme}.png`) });
    }
  }
  report.items = [...items, { ...items[0], id: 'long', label: 'A'.repeat(64) }, { ...items[0], id: 'last', label: 'Last' }];
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(rows).toHaveCount(5);
  await tools.getByRole('button', { name: 'Show 1 more' }).press('Enter');
  await expect(rows.last()).toContainText('Last');
  expect(await tools.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  report.stale = true;
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(rows.filter({ hasText: 'Unknown' })).toHaveCount(6);
  expect(mock.writes).toHaveLength(0);
});

test('a slow profile read does not overlap or keep results current', async ({ page }, info) => {
  await mockAgents(page, [claude()]);
  await page.clock.install();
  const gate = delayRead();
  let reads = 0;
  await page.route('**/ui/api/v1/agents/claude', async route => {
    if (++reads === 2) await gate.promise;
    await route.fulfill({ json: { capabilities: { items, stale: false, reported_at: new Date().toISOString() } } });
  });
  await openAgent(page, '#agents/claude', info, 'submitter');
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(tools).toContainText('Available');
  await page.clock.fastForward(5000);
  await expect.poll(() => reads).toBe(2);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await page.clock.fastForward(16000);
  await expect(tools.getByRole('listitem').filter({ hasText: 'Unknown' })).toHaveCount(4);
  expect(reads).toBe(2);
  // An answer that took longer than a result lasts is old when it arrives; the next one is current.
  const late = page.waitForResponse('**/ui/api/v1/agents/claude');
  gate.resolve();
  await (await late).finished();
  await expect(tools.getByRole('listitem').filter({ hasText: 'Unknown' })).toHaveCount(4);
  await page.clock.fastForward(5000);
  await expect(tools).toContainText('Available');
  expect(reads).toBe(3);
});

test('a report already 14 seconds old expires during a blocked refresh', async ({ page }, info) => {
  await mockAgents(page, [claude()]);
  await page.clock.install({ time: new Date('2025-01-01T00:00:00Z') });
  const gate = delayRead();
  let reads = 0;
  await page.route('**/ui/api/v1/agents/claude', async route => {
    if (++reads > 1) await gate.promise;
    const capabilities = { items, stale: false, reported_at: '2025-01-02T00:00:00Z', remaining_ms: 1000 };
    await route.fulfill({ json: { capabilities } });
  });
  await openAgent(page, '#agents/claude', info, 'submitter');
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(tools).toContainText('Available');
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect.poll(() => reads).toBe(2);
  await page.clock.fastForward(1000);
  await expect(tools.getByRole('listitem').filter({ hasText: 'Unknown' })).toHaveCount(4);
  gate.resolve();
});

test('a profile before the first setup list is cleared when the agent moves', async ({ page }, info) => {
  const agent = claude({ worker: 'studio', harness: 'claude' });
  await mockAgents(page, [agent]);
  const setups = delayRead();
  const replacement = delayRead();
  let waiting = false;
  await page.route('**/ui/api/v1/harness', async route => {
    await setups.promise;
    await route.fallback();
  });
  await page.route('**/ui/api/v1/agents/claude', async route => {
    if (agent.worker === 'office') {
      waiting = true;
      await replacement.promise;
      return route.fulfill({ json: {} });
    }
    await route.fulfill({ json: { capabilities: { items, stale: false, reported_at: new Date().toISOString() } } });
  });
  await openAgent(page, '#agents/claude', info);
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(tools).toContainText('Available');
  agent.worker = 'office';
  setups.resolve();
  await expect.poll(() => waiting).toBe(true);
  await expect(tools).toContainText('Loading');
  await expect(tools.getByRole('listitem')).toHaveCount(0);
  replacement.resolve();
  await expect(tools).toContainText('Not reported');
});

test('a setup change clears the previous list before the next read finishes', async ({ page }, info) => {
  const agent = claude({ worker: 'studio', harness: 'claude' });
  await mockAgents(page, [agent]);
  const gate = delayRead();
  let waiting = false;
  await page.route('**/ui/api/v1/agents/claude', async route => {
    if (agent.worker === 'office') {
      waiting = true;
      await gate.promise;
      return route.fulfill({ status: 503, json: {} });
    }
    await route.fulfill({ json: { capabilities: { items, stale: false, reported_at: new Date().toISOString() } } });
  });
  await openAgent(page, '#agents/claude', info);
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(page.getByText('studio', { exact: true })).toBeVisible();
  await expect(tools).toContainText('Available');
  agent.worker = 'office';
  await expect.poll(() => waiting).toBe(true);
  await expect(tools).toContainText('Loading');
  await expect(tools.getByRole('listitem')).toHaveCount(0);
  gate.resolve();
  await expect(tools).toContainText('Unknown');
});

for (const status of [401, 403]) test('a profile refusal clears tools and instructions: ' + status, async ({ page }, info) => {
  const mock = await mockAgents(page, [claude()]);
  let refused = false;
  await page.route('**/ui/api/v1/agents/claude', route => refused ? route.fulfill({ status, json: {} }) : route.fulfill({
    json: { label: 'Pip', instructions: 'Read the release notes', capabilities: { items, stale: false } },
  }));
  await openAgent(page, '#agents/claude', info, 'submitter');
  const instructions = page.getByText('Read the release notes');
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(instructions).toBeVisible();
  await expect(tools).toContainText('GitHub CLI');
  refused = true;
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(tools).toContainText('Unknown');
  await expect(tools.getByRole('listitem')).toHaveCount(0);
  await expect(instructions).toHaveCount(0);
  expect(mock.writes).toHaveLength(0);
});

for (const status of [401, 403]) test('lost profile access discards the open editor: ' + status, async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ profile_revision: '1', instructions: 'Saved instructions' })]);
  await openAgent(page, '#agents/claude', info);
  const edit = page.getByRole('button', { name: 'Edit agent' });
  await edit.click();
  const instructions = page.getByLabel(/How to work/);
  await expect(instructions).toHaveValue('Saved instructions');
  await instructions.fill('Private draft');
  const draft = () => page.evaluate(() => sessionStorage.getItem('factory.settings.draft:agent:claude'));
  expect(await draft()).toContain('Private draft');
  const profile = '**/ui/api/v1/agents/claude';
  await page.route(profile, route => route.fulfill({ status, json: {} }));
  const refresh = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await refresh();
  await expect(page.getByText('Saved instructions')).toHaveCount(0);
  await expect.soft(instructions).toHaveCount(0, { timeout: 1000 });
  expect(await draft()).toBeNull();
  await page.unroute(profile);
  await refresh();
  await edit.click();
  await expect(instructions).toHaveValue('Saved instructions');
  expect(mock.writes).toHaveLength(0);
});

for (const [action, status] of [['Review changes', 401], ['Review changes', 403], ['Save', 403], ['Save', 200]] as const) {
  test(`a late ${action} reply keeps the reopened editor and draft: ${status}`, async ({ page }, info) => {
    const agent = claude({ profile_revision: '1' });
    await mockAgents(page, [agent]);
    await openAgent(page, '#agents/claude', info);
    const edit = page.getByRole('button', { name: 'Edit agent' });
    const instructions = page.getByLabel(/How to work/);
    await edit.click();
    await instructions.fill('First draft');
    if (action === 'Review changes') {
      agent.profile_revision = '2';
      await page.getByRole('button', { name: 'Save', exact: true }).click();
      await expect(page.getByRole('button', { name: action })).toBeVisible();
    }
    const path = action === 'Save' ? '**/ui/api/v1/harness' : '**/ui/api/v1/agents/claude';
    const pending = delayRead();
    const release = delayRead();
    await page.route(path, async route => {
      if (action === 'Save' && route.request().method() !== 'POST') return route.fallback();
      pending.resolve();
      await release.promise;
      if (status === 200) return route.fallback();
      await route.fulfill({ status, json: {} });
    });
    await page.getByRole('button', { name: action, exact: true }).click();
    await pending.promise;
    await page.keyboard.press('Escape');
    await edit.click();
    const newer = 'New draft ' + 'x'.repeat(100);
    await instructions.fill(newer);
    const response = page.waitForResponse(path);
    release.resolve();
    await (await response).finished();
    await expect(instructions).toHaveValue(newer);
    await page.keyboard.press('Escape');
    await edit.click();
    await expect(instructions).toHaveValue(newer);
  });
}

test('an older Worker has no tool list', async ({ page }, info) => {
  await mockAgents(page, [claude({ profile_revision: '1' })]);
  await openAgent(page, '#agents/claude', info);
  await expect(page.getByRole('region', { name: 'Tools and skills' })).toContainText('Not reported');
});
