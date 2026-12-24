import { readFile } from 'node:fs/promises';
import { expect, reopen, test, type Page } from './fixture.js';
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
    'projects/access': { projects: (none ? ['local'] : names).map(project => ({ project, limited: false, members: [], revision: 0 })), people: [{ id: 'admin', name: 'Kim Admin', admin: true }], limiting: { offered: true } },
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

export type ProjectAccess = {
  projects: { project: string; notebook?: boolean; title?: string; limited: boolean; members: string[]; revision: number }[];
  people: { id: string; name: string; admin?: boolean; off?: boolean }[];
  limiting: { offered: boolean; reason?: string };
};
type AccessWrite = { limited: boolean; members: string[]; revision: number };

// mockProjectAccess answers who can open each project from state, saves changes to it as the server does, and returns
// the changes that were sent.
export async function mockProjectAccess(page: Page, state: ProjectAccess) {
  const writes: (AccessWrite & { project: string })[] = [];
  await page.route('**/ui/api/v1/projects/access', route => route.fulfill({ json: state }));
  await page.route('**/ui/api/v1/projects/*/access', route => {
    const name = decodeURIComponent(new URL(route.request().url()).pathname.split('/').at(-2)!);
    const change = route.request().postDataJSON() as AccessWrite;
    writes.push({ project: name, ...change });
    const project = state.projects.find(item => item.project === name)!;
    if (change.revision !== project.revision) return route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'Someone changed who can open this project. Check the new choice.' } } });
    Object.assign(project, change, { revision: project.revision + 1 });
    return route.fulfill({ json: project });
  });
  return writes;
}

// openSettingsPage opens one page by its address, passing through the Inbox so the page always reads its data again.
export async function openSettingsPage(page: Page, hash: string) {
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(page.locator('.settings-page')).toHaveCount(0);
  await page.evaluate((value) => { location.hash = value; }, hash);
  await expect(page.locator('.settings-page h1')).toBeVisible();
}

export type MockInvite = { id: string; name: string; created_by?: string; created_by_name?: string; from_member?: boolean };

// mockInvites keeps the Teammates page's invites and its "Members can invite people" setting as the server does.
// A member's page gets only what the server gives a member.
export async function mockInvites(page: Page, role: 'operator' | 'submitter', start: { on?: boolean; invites?: MockInvite[]; teammates?: Record<string, unknown>[]; accountName?: string } = {}) {
  const server = { on: start.on ?? role === 'submitter', invites: start.invites ?? [], sent: [] as unknown[] };
  const expires_at = '2027-01-02T15:30:00Z';
  await page.route('**/ui/session', async (route) => {
    let response, body;
    try { response = await route.fetch(); body = await response.json(); }
    catch { return; } // The page dropped this read while it was in flight.
    // Signed out, the page keeps the fixture's access token field.
    await route.fulfill({ response, json: body.authenticated ? { ...body, password_login: true, can_invite: role === 'operator' || server.on, ...(start.accountName ? { account_name: start.accountName } : {}) } : body });
  });
  const refused = { status: 403, json: { error: { code: 'forbidden', message: 'Only the admin can invite people here.' } } };
  await page.route('**/ui/api/v1/teammates', (route) => route.fulfill(role === 'operator' ? { json: { teammates: start.teammates ?? [], team_name: '', members_can_invite: server.on } } : refused));
  await page.route('**/ui/api/v1/teammates/member-invites', async (route) => {
    const body = route.request().postDataJSON() as { enabled: boolean };
    server.sent.push(body);
    server.on = body.enabled;
    const kept = server.invites.filter((invite) => !invite.from_member);
    const cancelled = server.invites.length - kept.length;
    server.invites = kept;
    await route.fulfill({ json: { members_can_invite: server.on, cancelled } });
  });
  await page.route('**/ui/api/v1/invites', async (route) => {
    if (role === 'submitter' && !server.on) return route.fulfill(refused);
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as { name: string; expires_in_days: number };
      server.sent.push(body);
      const invite = { id: `made-${server.sent.length}`, name: body.name };
      server.invites = [...server.invites, invite];
      return route.fulfill({ status: 201, json: { invite: { ...invite, expires_at }, token: 'a'.repeat(43) } });
    }
    await route.fulfill({ json: { invites: server.invites.map((invite) => ({ expires_at, ...invite })) } });
  });
  await page.route('**/ui/api/v1/invites/revoke', async (route) => {
    if (role === 'submitter' && !server.on) return route.fulfill(refused);
    const { id } = route.request().postDataJSON() as { id: string };
    server.invites = server.invites.filter((invite) => invite.id !== id);
    await route.fulfill({ json: {} });
  });
  const { url, token, submitterToken }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(role === 'operator' ? token : submitterToken);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await reopen(page); // The session read, unlike the sign-in reply, is mocked.
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  return server;
}
