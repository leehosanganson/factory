import { readFile } from 'node:fs/promises';
import type { Page, TestInfo } from '@playwright/test';
import { expect } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { mockTickets, todoRow, type Row } from './tickets-mock.js';

// A server with coding agents for browser specs, built on Playwright routes. It follows internal/api/harness_settings.go and
// agent_names.go: the session lists the agents for everyone, the harness read adds the admin's settings, and a POST saves a
// choice, tests it, names, makes or removes an agent. A test passes at once unless failure says why it fails.
export type Setup = { move?: boolean; worker: string; harness: string; program: string; reason?: string };
type Settings = { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; in_use?: { provider: string; model: string }; failure_reason?: string };
export type MockAgent = {
  role?: string; instructions?: string; profile_revision?: string;
  name: string; program: string; worker?: string; harness?: string; custom?: string; initials?: string; isolation?: string; settings: Settings;
  models: { provider: string; model: string }[]; keyProviders: string[]; signedIn?: boolean; away?: boolean;
};
type Write = { role?: string; instructions?: string; profile_revision?: string; action: string; agent?: string; worker?: string; harness?: string; provider?: string; model?: string; use?: boolean; api_key?: string; remove_key?: boolean; revision: number; name?: string; initials?: string };
export type AgentsMock = {
  moves?: boolean; setups?: Setup[]; agents: MockAgent[]; savedKeys: { provider: string; saved_at: string }[]; writes: Write[];
  // sessionDown fails only the list that everyone reads, as when the connection drops after a write.
  online: boolean; down: boolean; sessionDown?: boolean; failure?: string;
  // refuse answers the next write of an action with an error instead.
  refuse?: { action: string; status: number; code: string; message: string };
};

const chosen = (provider: string, model: string): Settings => ({ revision: 1, validation: 1, provider, model, status: 'passed', confirmed: true });
export const nothingChosen = (): Settings => ({ revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false });
export const claude = (fields: Partial<MockAgent> = {}): MockAgent => ({ name: 'claude', program: 'Claude Code', isolation: 'sandbox', settings: chosen('anthropic', 'sonnet'), models: [{ provider: 'anthropic', model: 'sonnet' }, { provider: 'anthropic', model: 'opus' }], keyProviders: ['anthropic'], ...fields });
export const codex = (fields: Partial<MockAgent> = {}): MockAgent => ({ name: 'codex', program: 'Codex', isolation: 'sandbox', settings: chosen('openai', 'gpt-5.2'), models: [{ provider: 'openai', model: 'gpt-5.2' }], keyProviders: ['openai'], ...fields });
export const working = (id: string, task: string, agent: string, fields: Partial<Row> = {}) => todoRow(id, task, { status: 'in_progress', agent, updated_at: new Date(Date.now() - 6 * 60_000).toISOString(), ...fields, ...{ run_agent: agent } });

const labelOf = (agent: MockAgent) => agent.custom || agent.program;

export async function mockAgents(page: Page, agents: MockAgent[], options: { rows?: Row[]; accountName?: string; signInOff?: boolean } = {}): Promise<AgentsMock> {
  const mock: AgentsMock = { agents, savedKeys: [{ provider: 'anthropic', saved_at: '2026-12-01T00:00:00Z' }], writes: [], online: true, down: false };
  const ready = (agent: MockAgent) => mock.online && !agent.away && (agent.settings.confirmed || !!agent.settings.in_use);
  await mockTickets(page, options.rows ?? []);
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page closed or navigated while this read was in flight.
      if (mock.down || mock.sessionDown) return route.fulfill({ status: 503, json: {} });
      await route.fulfill({ response, json: { ...body, account_name: options.accountName ?? body.account_name, sign_in_off: options.signInOff, execution_ready: mock.agents.some(ready), agents: mock.agents.filter(({ name }) => name).map((agent) => ({
        name: agent.name, label: labelOf(agent), role: agent.role, initials: agent.initials, program: agent.program, ready: ready(agent), isolation: agent.isolation,
        service_label: { anthropic: 'Anthropic', openai: 'OpenAI' }[(agent.settings.in_use ?? agent.settings).provider],
        model: (agent.settings.in_use ?? agent.settings).model || undefined,
      })) } });
    });
  }
  await page.route('**/ui/api/v1/users/agent/*/work', route => {
    const agent = mock.agents.find(item => route.request().url().endsWith('/' + item.name + '/work'));
    if (!agent) return route.fulfill({ status: 404, json: { error: { code: 'user_not_found' } } });
    const tickets = (options.rows ?? []).filter(row => row.status === 'in_progress' && row.agent === labelOf(agent));
    const empty = { tickets: [], more: false };
    return route.fulfill({ json: { user: { kind: 'agent', id: agent.name, name: labelOf(agent), role: agent.role, me: false },
      working: { tickets, more: false }, next: empty, waiting: empty, finished: empty } });
  });
  const profile = (agent: MockAgent) => ({ program: agent.program, compute: agent.worker, name: agent.name, label: labelOf(agent), role: agent.role, instructions: agent.instructions, profile_revision: agent.profile_revision, initials: agent.initials });
  await page.route('**/ui/api/v1/agents/*', route => {
    const agent = mock.agents.find(item => route.request().url().endsWith('/' + item.name));
    return agent?.profile_revision ? route.fulfill({ json: profile(agent) }) : route.fulfill({ status: 404, json: {} });
  });
  await page.route('**/ui/api/v1/harness', (route) => {
    if (mock.down) return route.fulfill({ status: 503, json: {} });
    const here = mock.agents.filter((agent) => !agent.away);
    if (route.request().method() === 'GET') {
      const views = here.map((agent) => ({ name: agent.name, label: labelOf(agent), role: agent.role, initials: agent.initials, program: agent.program, profile_revision: agent.profile_revision, adapter: agent.harness || agent.name, worker: agent.worker, harness: agent.harness, ready: ready(agent), settings: agent.settings, worker_models: agent.models, api_key_providers: agent.keyProviders, signed_in: agent.signedIn }));
      return route.fulfill({ json: { settings: views[0]?.settings ?? nothingChosen(), worker_online: mock.online, execution_ready: here.some(ready), worker_models: views[0]?.worker_models ?? [], api_key_providers: views[0]?.api_key_providers ?? [], saved_keys: mock.savedKeys, agents: views, setups: mock.setups, move_agents: mock.moves } });
    }
    const body = route.request().postDataJSON() as Write;
    mock.writes.push(body);
    if (mock.refuse?.action === body.action) return route.fulfill({ status: mock.refuse.status, json: { error: { code: mock.refuse.code, message: mock.refuse.message } } });
    if (body.action === 'create') {
      const made = claude({ name: 'agent-made', role: body.role, instructions: body.instructions, profile_revision: '1', custom: body.name, worker: body.worker, harness: body.harness, settings: { ...nothingChosen(), revision: 1, status: 'pending' } });
      mock.agents.push(made);
      return route.fulfill({ json: { name: made.name, label: body.name } });
    }
    if (body.action === 'remove') {
      mock.agents = mock.agents.filter((item) => item.name !== body.agent);
      return route.fulfill({ json: { removed: body.agent } });
    }
    const agent = mock.agents.find((item) => item.name === (body.agent ?? ''))!;
    if (body.action === 'name') {
      if (agent.profile_revision) {
        if (body.profile_revision !== agent.profile_revision) return route.fulfill({ status: 409, json: { error: { code: 'conflict' } } });
        Object.assign(agent, { role: body.role, instructions: body.instructions, profile_revision: String(Number(agent.profile_revision) + 1) });
      }
      Object.assign(agent, { custom: body.name === agent.program ? '' : body.name, initials: body.initials?.toUpperCase() || undefined });
      return route.fulfill({ json: profile(agent) });
    }
    const current = agent.settings;
    if (body.action === 'move') {
      if (body.revision !== current.revision) return route.fulfill({ status: 409, json: { error: { code: 'conflict', message: 'Setup changed.' } } });
      const setup = mock.setups!.find(row => row.worker === body.worker && row.harness === body.harness)!;
      Object.assign(agent, setup, { settings: { ...nothingChosen(), revision: current.revision + 1, status: 'pending' } });
      return route.fulfill({ json: agent });
    }
    if (body.action === 'save') {
      agent.settings = { ...current, revision: current.revision + 1, provider: body.provider ?? '', model: body.model ?? '', status: '', confirmed: false, failure_reason: undefined };
      const kept = current.in_use;
      if (kept && kept.provider === body.provider && kept.model === body.model && !body.api_key && !body.remove_key) {
        Object.assign(agent.settings, { status: 'passed', confirmed: true, in_use: undefined });
      }
      if (body.api_key || body.remove_key) mock.savedKeys = mock.savedKeys.filter(({ provider }) => provider !== body.provider);
      if (body.api_key) mock.savedKeys.push({ provider: body.provider!, saved_at: '2026-12-26T09:00:00Z' });
    }
    if (body.action === 'confirm') agent.settings.confirmed = true;
    if (body.action === 'validate') agent.settings = { ...current, validation: current.validation + 1, status: mock.failure ? 'failed' : 'passed', confirmed: !mock.failure && !!body.use, failure_reason: mock.failure, in_use: mock.failure ? current.in_use : undefined };
    return route.fulfill({ json: agent.settings });
  });
  return mock;
}

export async function signInAs(page: Page, info: TestInfo, role: 'operator' | 'submitter' = 'operator') {
  const { url, token, submitterToken }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(role === 'operator' ? token : submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', level: 1, exact: true })).toBeVisible();
}

export async function openAgent(page: Page, hash: string, info: TestInfo, role?: 'operator' | 'submitter') {
  await signInAs(page, info, role);
  await page.evaluate((address) => { window.location.hash = address; }, hash);
}
