import { expect, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { TestInfo } from '@playwright/test';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A plain-ticket server for browser specs, built on Playwright routes. It follows the Tickets section of
// docs/roadmap/thread-model.md: POST /v1/threads with start:false adds a todo thread with no Job, PUT
// /v1/threads/{id}/agent sets assigned_agent (on a todo thread it starts the first Job and answers it), and a todo thread
// can be completed. The sign-in is the real runtime; the session's agent list is replaced so each state is known.

export const agents = [
  { name: 'codex', label: 'Codex', ready: true },
  { name: 'claude', label: 'Claude Code', ready: false },
];
export const people = [
  { id: 'alice', name: 'Alice Ray' },
  { id: 'bob', name: 'Bob Lee' },
];
export const self = 'alice';
const at = '2026-12-19T09:00:00Z';

export type Row = {
  started_at?: string; state?: string;
  step?: { code: string; at: string };
  id: string; title?: string; task?: string; status: string; agent?: string; assigned_agent?: string; owner?: string; owner_name?: string; owner_mine?: boolean;
  mine?: boolean; project?: string; job_ids?: string[]; created_at: string; updated_at: string; completed_at?: string;
  outcome?: 'failed' | 'stopped'; failure_reason?: string; queued?: boolean; waiting?: string; check?: string; check_count?: number; start_date?: string; due_date?: string;
  priority?: string; labels?: string[]; position?: number; backlog?: boolean;
};
type Job = { id: string; status: string; created_at: string; updated_at: string; specification: { repository: string; task: string }; agent_name?: string; requested_agent?: string };

export const todoRow = (id: string, task: string, fields: Partial<Row> = {}): Row =>
  ({ id, task, title: task, status: 'todo', mine: true, project: 'fixture', job_ids: [], created_at: at, updated_at: at, ...fields });

export type Ticketing = {
  rows: Row[];
  // created, agentPuts, ownerPuts, cancels and completes record each write as it arrived.
  created: Record<string, unknown>[];
  agentPuts: { id: string; agent: string; start?: boolean; key: string | undefined }[];
  ownerPuts: { id: string; owner: string }[];
  cancels: string[];
  completes: string[];
  // fieldPuts records each priority, labels and position PUT.
  fieldPuts: { id: string; field: 'priority' | 'labels' | 'position'; body: Record<string, unknown> }[];
  // refuse picks the answer to a PUT: a status and error code to refuse it, 'abort' to fail it as a
  // network error, or nothing to save it.
  refuse?: (write: 'agent' | 'owner' | 'priority' | 'labels' | 'position', value: string) => { status: number; code: string } | 'abort' | undefined;
};

async function refused(route: Route, answer: ReturnType<NonNullable<Ticketing['refuse']>>) {
  if (!answer) return false;
  if (answer === 'abort') await route.abort('failed');
  else await route.fulfill({ status: answer.status, json: { error: { code: answer.code, message: 'Refused.' } } });
  return true;
}

const owned = (id: string) => {
  const person = people.find((candidate) => candidate.id === id);
  return person ? { owner: person.id, owner_name: person.name, owner_mine: person.id === self } : { owner: undefined, owner_name: undefined, owner_mine: false };
};

export async function mockTickets(page: Page, rows: Row[], principal?: string, choices = agents, repositories?: string[]): Promise<Ticketing> {
  const state: Ticketing = { rows, created: [], agentPuts: [], ownerPuts: [], cancels: [], completes: [], fieldPuts: [] };
  const jobs = new Map<string, Job[]>();
  const find = (id: string) => state.rows.find((row) => row.id === id);
  const idOf = (route: Route) => decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      let response, body;
      try { response = await route.fetch(); body = await response.json(); }
      catch { return; } // The page closed or navigated while this read was in flight.
      await route.fulfill({ response, json: { ...body, ...(repositories && { repositories }), principal_id: principal ?? body.principal_id, agents: choices, execution_ready: true } });
    });
  }
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
  await page.route('**/ui/api/v1/goals**', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback());
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: state.rows, has_more: false } }));
  await page.route('**/ui/api/v1/threads', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    const body = route.request().postDataJSON() as { repository: string; task: string; owner?: string; agent?: string; start?: boolean; backlog?: boolean };
    state.created.push(body);
    // Like the server: owner only on a ticket, and a ticket never names an agent.
    if ((body.start === false && body.agent) || (body.start !== false && body.owner !== undefined)) {
      return route.fulfill({ status: 400, json: { error: { code: 'invalid_request', message: 'Refused.' } } });
    }
    const row = todoRow(`ticket-${state.created.length}`, body.task, { project: body.repository, ...(body.backlog ? { backlog: true, position: Date.now() } : {}), ...(body.owner ? owned(body.owner) : {}) });
    let job: Job | null = null;
    // Without start:false the thread starts its first Job at once, as before.
    if (body.start !== false) {
      job = { id: `job-${row.id}`, status: 'running', created_at: at, updated_at: at, specification: { repository: body.repository, task: body.task }, requested_agent: body.agent };
      jobs.set(row.id, [job]);
      Object.assign(row, { status: 'in_progress', job_ids: [job.id], ...(body.agent ? { assigned_agent: body.agent } : {}) });
    }
    state.rows = [row, ...state.rows];
    return route.fulfill({ status: 202, json: { thread: row, job, replayed: false } });
  });
  await page.route(/\/ui\/api\/v1\/threads\/[^/]+$/, (route) => {
    const row = find(idOf(route));
    if (!row) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    return route.fulfill({ json: { thread: row, jobs: jobs.get(row.id) ?? [], read_only: row.mine === false && !row.owner_mine || undefined } });
  });
  await page.route('**/ui/api/v1/threads/*/agent', async (route) => {
    const id = idOf(route);
    const { agent, start, owner } = route.request().postDataJSON();
    state.agentPuts.push({ id, agent, start, key: route.request().headers()['idempotency-key'] });
    if (await refused(route, state.refuse?.('agent', agent))) return;
    const row = find(id)!;
    if (owner !== undefined) Object.assign(row, owned(owner));
    row.assigned_agent = agent || undefined;
    row.updated_at = new Date().toISOString();
    let job: Job | null = null;
    if (row.status === 'todo' && agent && start !== false) {
      if (row.backlog) row.backlog = false;
      if (row.state) { delete row.started_at; row.state = 'working'; }
      job = { id: `job-${id}`, status: 'running', created_at: row.updated_at, updated_at: row.updated_at, specification: { repository: row.project ?? 'fixture', task: row.task ?? '' }, agent_name: agent, requested_agent: agent };
      jobs.set(id, [job]);
      // agent is the latest run's agent label; assigned_agent is the pick.
      Object.assign(row, { status: 'in_progress', job_ids: [job.id], agent: choices.find((candidate) => candidate.name === agent)?.label ?? agent });
    }
    return route.fulfill({ json: { thread: row, job, replayed: false } });
  });
  await page.route('**/ui/api/v1/threads/*/owner', async (route) => {
    const id = idOf(route);
    const { owner } = route.request().postDataJSON() as { owner: string };
    state.ownerPuts.push({ id, owner });
    if (await refused(route, state.refuse?.('owner', owner))) return;
    const row = find(id)!;
    if (row.started_at && owner !== row.owner) { delete row.started_at; row.state = 'todo'; }
    Object.assign(row, owned(owner));
    return route.fulfill({ json: { id, ...owned(owner) } });
  });
  for (const field of ['priority', 'labels', 'position'] as const) {
    await page.route(`**/ui/api/v1/threads/*/${field}`, async (route) => {
      const id = idOf(route);
      const body = route.request().postDataJSON() as Record<string, unknown>;
      state.fieldPuts.push({ id, field, body });
      if (await refused(route, state.refuse?.(field, JSON.stringify(body)))) return;
      const row = find(id)!;
      if (field === 'priority') row.priority = (body.priority as string | null) ?? undefined;
      if (field === 'labels') row.labels = (body.labels as string[]).length ? body.labels as string[] : undefined;
      if (field === 'position') {
        const high = find(body.above as string)?.position;
        const low = find(body.below as string)?.position;
        if (typeof body.backlog === 'boolean') row.backlog = body.backlog;
        if (high !== undefined || low !== undefined) row.position = high === undefined ? low! + 1 : low === undefined ? high - 1 : (high + low) / 2;
      }
      return route.fulfill({ json: { id, [field]: row[field], backlog: row.backlog } });
    });
  }
  await page.route('**/ui/api/v1/threads/*/complete', (route) => {
    const id = idOf(route);
    state.completes.push(id);
    const row = find(id)!;
    if (row.started_at) { delete row.started_at; row.state = 'done'; }
    row.completed_at = new Date().toISOString();
    return route.fulfill({ json: { id, status: row.status, created_at: row.created_at, updated_at: row.updated_at, completed_at: row.completed_at } });
  });
  await page.route('**/ui/api/v1/jobs/*/cancel', (route) => {
    const jobID = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    state.cancels.push(jobID);
    for (const [threadID, list] of jobs) for (const job of list) if (job.id === jobID) {
      job.status = 'canceled';
      Object.assign(find(threadID)!, { status: 'done', outcome: 'stopped' });
    }
    return route.fulfill({ status: 202, json: { id: jobID, status: 'canceled' } });
  });
  return state;
}

// mockEvents serves GET /v1/threads/events. Each send answers the open connection with one ready and one threads event;
// the browser then connects again, as it does after a dropped stream. here adds one presence event.
export async function mockEvents(page: Page) {
  let open: ((ids: string[], others?: object) => void) | undefined;
  let connections = 0;
  await page.route('**/ui/api/v1/threads/events', (route) => new Promise<void>((done) => {
    connections++;
    open = (ids, others) => {
      open = undefined;
      void route.fulfill({ contentType: 'text/event-stream', body: `retry: 50\n\nevent: ready\ndata: {}\n\nevent: threads\ndata: ${JSON.stringify({ ids })}\n\n${others ? `event: presence\ndata: ${JSON.stringify(others)}\n\n` : ''}` }).then(done, done);
    };
  }));
  return {
    connections: () => connections,
    // tell sends one presence event as it is.
    tell: async (data: object) => {
      await expect.poll(() => !!open).toBe(true);
      open!([], data);
    },
    send: async (ids: string[]) => {
      await expect.poll(() => !!open).toBe(true);
      open!(ids);
    },
    // here says who else has the ticket open; a name that ends with … is typing.
    here: async (id: string, ...names: string[]) => {
      await expect.poll(() => !!open).toBe(true);
      open!([], { id, people: names.map((name) => ({ id: name.replace('…', '').toLowerCase(), name: name.replace('…', ''), typing: name.endsWith('…') })) });
    },
  };
}

async function runtime(info: TestInfo): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
}

export async function signIn(page: Page, info: TestInfo) {
  const fixture = await runtime(info);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

export const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
export const lane = (page: Page, id: string) => page.locator(`.ticket-lane[data-lane="${id}"]`);
export const lanes = (page: Page) => page.locator('.ticket-lanes > .ticket-lane .lane-heading h2');
