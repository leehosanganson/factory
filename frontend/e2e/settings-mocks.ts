import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The longest project name Factory accepts, so a phone cannot show it on one line beside anything else.
export const longName = 'neighbourhood-garden-volunteer-schedule';

// Every Settings page, its address, and what its load error says Factory could not load.
export const settingsPages: { name: string; hash: string; thing: string }[] = [
  { name: 'settings', hash: '#settings', thing: 'some settings' },
  { name: 'setup', hash: '#setup', thing: 'some settings' },
  { name: 'code', hash: '#settings/code', thing: 'your GitHub settings' },
  { name: 'code-github', hash: '#settings/code/github', thing: 'your GitHub settings' },
  { name: 'code-folder', hash: '#settings/code/folder', thing: 'your projects folder' },
  { name: 'code-link', hash: '#settings/code/link', thing: 'your link projects' },
  { name: 'issues', hash: '#settings/issues', thing: 'issue settings' },
  { name: 'checks', hash: '#settings/checks', thing: 'project checks' },
  { name: 'ai-model', hash: '#settings/ai-model', thing: 'AI model settings' },
  { name: 'teammates', hash: '#settings/teammates', thing: 'teammates' },
  { name: 'notifications', hash: '#settings/notifications', thing: 'phone alerts' },
  { name: 'agents', hash: '#agents', thing: 'agents' },
];

export type SettingsState = 'many' | 'long' | 'none';

// mockSettings answers every read the Settings pages make. The returned control turns those reads, and the session read, into failures.
export async function mockSettings(page: Page, state: SettingsState) {
  const control = { fail: false };
  const none = state === 'none';
  const names = none ? [] : state === 'long' ? [longName, 'market'] : ['website', 'docs', 'market'];
  const [linked, folder, connected] = [names[0], names[0], names.slice(0, 2)];
  const model = state === 'long' ? 'claude-sonnet-4-5-20250929-extended-thinking-preview' : 'claude-sonnet-4-5';
  const agents = none ? [] : [
    { name: 'claude', label: state === 'long' ? 'Claude Code for the neighbourhood garden volunteers' : 'Claude Code', ready: true, service_label: 'Anthropic', model, isolation: 'sandbox' },
    { name: 'codex', label: 'Codex', ready: false, service_label: 'OpenAI', model: 'gpt-5', isolation: 'process' },
  ];
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      if (control.fail) return route.fulfill({ status: 500, json: {} });
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page dropped this read while it was in flight.
      await route.fulfill({ response, json: { ...body, execution_ready: !none, repositories: none ? ['local'] : names, folder_projects: none ? [] : [folder], agents } });
    });
  }
  const settings = none ? { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }
    : { revision: 1, validation: 1, provider: 'anthropic', model, status: 'passed', confirmed: true, checked_at: '2026-12-12T09:00:00Z' };
  const people = none ? [] : ['Jo Park', state === 'long' ? 'Alexandria Montgomery-Featherstonehaugh' : 'Riley Chen'];
  const reads: Record<string, unknown> = {
    harness: { settings, worker_online: !none, execution_ready: !none, worker_models: none ? [] : [{ provider: 'anthropic', model }], api_key_providers: ['anthropic'], saved_keys: [] },
    github: none ? { available: true, connected: false, projects: [] } : { available: true, connected: true, login: 'greenfield', token_last_four: '1234', projects: connected.map(alias => ({ alias, repository: `greenfield/${alias}`, base_branch: 'main' })) },
    'git/projects': { available: true, projects: none ? [] : [{ alias: linked, url: `https://gitlab.com/greenfield/${linked}` }] },
    'folder/projects': { path: '/projects', available: true, truncated: false, refresh_pending: false, projects: none ? [] : [{ name: folder, versioned: false, state: 'needs_version_control', reason: '' }] },
    'folder/notebooks': { notebooks: [] },
    teammates: { teammates: people.map((name, i) => ({ name, username: `mate-${i}`, principal_id: `mate-${i}`, enabled: true })) },
    invites: { invites: [] },
    intake: { sources: connected.map((alias, i) => ({ alias, repository: `greenfield/${alias}`, label: 'factory', enabled: i === 0, last_error: '' })) },
    'phone-alerts': none ? { available: true, configured: false } : { available: true, configured: true, service: 'slack', host: 'hooks.slack.com', saved_at: '2026-12-15T10:00:00Z' },
    'browser-push': { available: false },
    'projects/*/checks': { preset: 'automatic' },
  };
  for (const [path, json] of Object.entries(reads)) {
    await page.route(`**/ui/api/v1/${path}`, route => control.fail ? route.fulfill({ status: 500, json: {} }) : route.fulfill({ json }));
  }
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  return control;
}

// openSettingsPage opens one page by its address, passing through the Inbox so the page always reads its data again.
export async function openSettingsPage(page: Page, hash: string) {
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(page.locator('.settings-page')).toHaveCount(0);
  await page.evaluate((value) => { location.hash = value; }, hash);
  await expect(page.locator('.settings-page h1')).toBeVisible();
}
