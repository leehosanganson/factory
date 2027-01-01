import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { expect, test } from './fixture.js';
import { visitPage } from './navigation.js';
import { mockEvents } from './tickets-mock.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Planning a goal is checked against a small in-memory goal that answers as docs/features/goals.md describes.
const created = '2026-12-10T09:00:00Z';
const agents = [{ name: 'research', label: 'Research agent', ready: true }, { name: 'editor', label: 'Editor agent', ready: false }];
const people = [{ id: 'e2e-submitter', name: 'Alice' }, { id: 'sam', name: 'Sam Patel' }];

type Plan = { thread_id: string; assignee_kind: string; assignee: string; assignee_name: string; state: string; can_send_back: boolean };
type Proposal = { id: string; title: string; body: string; by: string; by_name: string; suggested_assignee: string; suggested_name: string; created_at: string };
type Progress = { total: number; done: number; in_progress: number; needs_attention: number; todo?: number; review?: number; stopped?: number };
type Row = { id: string; title: string; status: string; state: string; mine: boolean; can_open: boolean; created_at: string; updated_at: string };
type Call = { action: string; body: Record<string, unknown>; key?: string };

const goal = { id: 'goal_may', project: 'fixture', name: 'Send the May issue', description: 'Get the spring guide to subscribers by Tuesday.', closed: false, can_edit: true, can_delete: true, owner: 'e2e-submitter', owner_name: 'Alice', due_date: '2031-05-12' as string | null, created_at: created, updated_at: created };
const plan: Plan = { thread_id: 'plan-1', assignee_kind: 'agent', assignee: 'research', assignee_name: 'Research agent', state: 'review', can_send_back: true };
const proposal = (n: number, title: string, body = '', suggested = ''): Proposal => ({
  id: `p${n}`, title, body, by: 'research', by_name: 'Research agent', suggested_assignee: suggested && 'sam', suggested_name: suggested, created_at: created,
});
const three = [proposal(1, 'Map the free weekend events', 'Look for events within an hour.\n\nLeave out the paid ones.', 'Sam Patel'), proposal(2, 'Write the opening paragraph'), proposal(3, 'Interview a local grower', 'Ask about the spring crop.')];
const none: Progress = { total: 0, done: 0, in_progress: 0, needs_attention: 0 };
const ticket = (id: string, title: string, state: string): Row => ({ id, title, status: state, state, mine: true, can_open: true, created_at: created, updated_at: created });

class Goal {
  calls: Call[] = [];
  goal = { ...goal };
  progress = none;
  requests: Row[] = [];
  plan: Plan | null = null;
  proposals: Proposal[] = [];
  can_plan_with_agents = true;
  // answers replaces the next answer to an action, such as a refusal or a lost connection.
  answers: Record<string, (route: Route) => Promise<void>> = {};
  private dismissed: Proposal[] = [];
  constructor(fields: Partial<Pick<Goal, 'goal' | 'progress' | 'requests' | 'plan' | 'proposals' | 'can_plan_with_agents'>> = {}) { Object.assign(this, structuredClone(fields)); }

  detail() {
    const { goal, progress, requests, plan, proposals, can_plan_with_agents } = this;
    return { goal, progress, requests, pull_requests: [], plan, proposals, can_plan_with_agents };
  }
  row() { return { ...this.goal, progress: this.progress, plan_state: this.plan?.state ?? (this.proposals.length ? 'review' : 'none'), proposals: this.proposals.length }; }

  add(proposal: Proposal) {
    this.requests = [ticket(`t-${proposal.id}`, proposal.title, 'todo'), ...this.requests];
    this.progress = { ...this.progress, total: this.progress.total + 1, todo: (this.progress.todo ?? 0) + 1 };
    this.proposals = this.proposals.filter(({ id }) => id !== proposal.id);
  }

  async answer(route: Route, action: string) {
    const request = route.request();
    const body = request.postDataJSON() as Record<string, unknown>;
    this.calls.push({ action, body, key: request.headers()['idempotency-key'] });
    const special = this.answers[action];
    if (special) { delete this.answers[action]; return special(route); }
    const ids = (body.ids ?? []) as string[];
    if (action === 'plan') {
      const agent = body.assignee_kind === 'agent';
      this.plan = { ...plan, assignee_kind: String(body.assignee_kind), assignee: String(body.assignee), assignee_name: agent ? 'Research agent' : 'Sam Patel', state: agent ? 'working' : 'todo', can_send_back: agent };
      return route.fulfill({ json: { thread_id: this.plan.thread_id } });
    }
    if (action === 'proposals/accept') {
      const taken = ids.map((id) => this.proposals.find((item) => item.id === id)!);
      taken.forEach((item) => this.add(item));
      return route.fulfill({ json: { tickets: ids.map((id) => ({ proposal_id: id, thread_id: `t-${id}`, asset_id: id })), failed: [] } });
    }
    if (action === 'proposals/dismiss') {
      this.dismissed = this.proposals.filter(({ id }) => ids.includes(id));
      this.proposals = this.proposals.filter(({ id }) => !ids.includes(id));
    } else if (action === 'proposals/restore') this.proposals = [...this.dismissed, ...this.proposals];
    else if (action === 'plan/send-back') this.plan = { ...this.plan!, state: 'working' };
    return route.fulfill({ json: {} });
  }
}

async function start(page: Page, goals: Goal[], open?: string) {
  await page.route('**/ui/api/v1/goals**', async (route) => {
    const [, , , , , id, ...rest] = new URL(route.request().url()).pathname.split('/');
    if (!id) return route.fulfill({ json: { goals: goals.map((item) => item.row()) } });
    const found = goals.find((item) => item.goal.id === id)!;
    return route.request().method() === 'GET' ? route.fulfill({ json: found.detail() }) : found.answer(route, rest.join('/'));
  });
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), agents } });
  });
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Goals');
  if (!open) return;
  await page.getByRole('link', { name: open, exact: true }).click();
  await expect(page.getByRole('heading', { name: open, exact: true })).toBeVisible();
}

// E2E_TOUR set to a folder saves a picture of each state for review.
async function shot(page: Page, name: string) {
  if (process.env.E2E_TOUR) await page.screenshot({ path: `${process.env.E2E_TOUR}/${name}.png` });
}

const planning = (page: Page) => page.locator('.goal-plan');
const refuse = (status: number, code: string) => (route: Route) => route.fulfill({ status, json: { error: { code, message: 'Server words.' } } });
const said = (page: Page) => page.locator('[data-announcer="polite"]');

test('the list says what each goal needs next, and leaves the counts to its page', async ({ page }) => {
  const at = (id: string, name: string, fields: ConstructorParameters<typeof Goal>[0] = {}, extra: Partial<typeof goal> = {}) => new Goal({ ...fields, goal: { ...goal, id, name, ...extra } });
  const some = { ...none, total: 4, done: 1 };
  await start(page, [
    at('g1', 'Blocked', { progress: { ...some, needs_attention: 2, in_progress: 1 } }),
    at('g2', 'Proposed', { plan, proposals: three, progress: some }),
    at('g3', 'Being planned', { plan: { ...plan, state: 'working' } }),
    at('g4', 'Not planned'),
    at('g5', 'Finished work', { progress: { ...some, review: 1, in_progress: 2 } }),
    at('g6', 'Under way', { progress: { ...some, in_progress: 2, todo: 1 } }),
    at('g7', 'Not started', { progress: { ...some, todo: 3 } }),
    at('g8', 'Complete', { progress: { ...none, total: 4, done: 4 } }),
    at('g9', 'Only to read', {}, { can_edit: false }),
  ]);
  const next = (name: string) => page.locator('.goal-card', { has: page.getByRole('link', { name, exact: true }) }).locator('.goal-next');
  for (const [name, words] of Object.entries({
    Blocked: '2 need attention', Proposed: 'Review 3 proposals', 'Being planned': 'Planning', 'Not planned': 'Assign a planner', 'Finished work': '1 to review',
    'Under way': '2 in progress', 'Not started': '3 to do', Complete: 'All done', 'Only to read': 'No tickets yet',
  })) await expect(next(name)).toHaveText(words);
  await expect(page.locator('.goal-list').getByRole('progressbar')).toHaveCount(0);
  await expect(page.locator('.goal-list')).not.toContainText('of 4 done');
});

test('an agent is picked as planner with the assignee picker, and the plan shows who works on it', async ({ page }) => {
  const item = new Goal();
  item.answers.plan = (route) => route.abort();
  await start(page, [item], goal.name);
  await expect(planning(page)).toHaveCount(0);
  await expect(page.getByText('No tickets yet.')).toBeVisible();
  await expect(page.getByRole('progressbar')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'New ticket for this goal' })).toBeVisible();
  const picker = page.getByRole('button', { name: 'Planner: Planner' });
  await picker.click();
  await expect(page.getByRole('menuitemradio', { name: 'Any agent' })).toHaveCount(0);
  await expect(page.getByRole('menuitemradio', { name: 'Editor agent (not ready)' })).toBeDisabled();
  await page.getByRole('menuitemradio', { name: 'Research agent' }).click();
  await expect(page.locator('[data-toast="error"]')).toContainText('Factory could not save this change.');
  await expect(picker).toBeFocused();
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
  await picker.click();
  await page.getByRole('menuitemradio', { name: 'Research agent' }).click();
  await expect(planning(page).getByRole('link', { name: 'Planner: Research agent' })).toHaveAttribute('href', '#request/plan-1');
  await expect(planning(page).locator('.status')).toHaveText('Working');
  await expect(planning(page).getByRole('button')).toHaveCount(0);
  await expect(picker).toHaveCount(0);
  await expect(planning(page).getByRole('heading', { name: 'Plan' })).toBeFocused();
  expect(item.calls.map(({ body }) => body)).toEqual([1, 2].map(() => ({ assignee_kind: 'agent', assignee: 'research' })));
  // The same choice sent again after a lost answer keeps its key, so it cannot start two plans.
  expect(item.calls[0].key).toBeTruthy();
  expect(item.calls[1].key).toBe(item.calls[0].key);
});

test('without agents that can plan, only people can be picked', async ({ page }) => {
  const item = new Goal({ can_plan_with_agents: false });
  await start(page, [item], goal.name);
  await page.getByRole('button', { name: 'Planner: Planner' }).click();
  await expect(page.getByRole('group', { name: 'Agents' })).toHaveCount(0);
  await page.getByRole('menuitemradio', { name: 'Sam Patel' }).click();
  await expect(planning(page).getByRole('link', { name: 'Planner: Sam Patel' })).toBeVisible();
  await expect(planning(page).locator('.status')).toHaveText('Todo');
  expect(item.calls[0].body).toEqual({ assignee_kind: 'person', assignee: 'sam' });
});

test('a plan someone else just started is shown instead of a second one', async ({ page }) => {
  const item = new Goal();
  item.answers.plan = (route) => { item.plan = { ...plan, state: 'working' }; return refuse(409, 'plan_running')(route); };
  await start(page, [item], goal.name);
  await page.getByRole('button', { name: 'Planner: Planner' }).click();
  await page.getByRole('menuitemradio', { name: 'Sam Patel' }).click();
  await expect(page.locator('[data-toast="error"]')).toContainText('This goal already has a plan.');
  await expect(planning(page).getByRole('link', { name: 'Planner: Research agent' })).toBeVisible();
});

test('proposals start unticked, open in place, and become tickets when they are added', async ({ page }) => {
  const item = new Goal({ plan, proposals: three, progress: { ...none, total: 1, done: 1 }, requests: [ticket('t0', 'Get permission for the photos', 'done')] });
  await start(page, [item], goal.name);
  const boxes = planning(page).getByRole('checkbox');
  await expect(boxes).toHaveCount(3);
  for (const box of await boxes.all()) await expect(box).not.toBeChecked();
  await expect(planning(page).getByRole('button', { name: 'Add tickets' })).toBeDisabled();
  await expect(planning(page).getByTitle('Suggested: Sam Patel')).toBeVisible();
  const title = planning(page).getByRole('button', { name: 'Map the free weekend events', exact: true });
  await expect(page.getByText('Leave out the paid ones.')).toHaveCount(0);
  await title.press('Enter');
  await expect(title).toHaveAttribute('aria-expanded', 'true');
  const words = (await page.getByText('Leave out the paid ones.').boundingBox())!;
  expect(words.y).toBeGreaterThan((await title.boundingBox())!.y);
  await expect(boxes.first()).not.toBeChecked();
  await title.press('Enter');
  await expect(page.getByText('Leave out the paid ones.')).toHaveCount(0);

  await planning(page).getByRole('checkbox', { name: 'Map the free weekend events' }).press('Space');
  await expect(planning(page).getByRole('button', { name: 'Add 1 ticket' })).toBeEnabled();
  await planning(page).getByRole('checkbox', { name: 'Write the opening paragraph' }).check();
  await planning(page).getByRole('button', { name: 'Add 2 tickets' }).click();
  await expect(page.locator('[data-toast="note"]')).toContainText('Added 2 tickets.');
  await expect(said(page)).toHaveText('Added 2 tickets.');
  await expect(boxes).toHaveCount(1);
  await expect(page.getByRole('heading', { name: 'Proposed tickets' })).toBeFocused();
  await page.getByRole('button', { name: 'Done 1' }).click();
  const rows = page.locator('.goal-ticket');
  await expect(rows).toHaveCount(3);
  await expect(rows.filter({ hasText: 'Write the opening paragraph' }).locator('.ticket-state')).toHaveText('Todo');
  await expect(page.getByText('1 of 3 done')).toBeVisible();
  expect(item.calls).toHaveLength(1);
  expect(item.calls[0].body).toEqual({ ids: ['p1', 'p2'] });
});

test('adding again after a lost answer sends the same key', async ({ page }) => {
  const item = new Goal({ plan, proposals: three });
  item.answers['proposals/accept'] = (route) => route.abort();
  await start(page, [item], goal.name);
  await planning(page).getByRole('checkbox', { name: 'Interview a local grower' }).check();
  await planning(page).getByRole('button', { name: 'Add 1 ticket' }).click();
  await expect(page.locator('[data-toast="error"]')).toContainText('Factory could not save this change. Try again.');
  await expect(planning(page).getByRole('checkbox', { name: 'Interview a local grower' })).toBeChecked();
  await planning(page).getByRole('button', { name: 'Add 1 ticket' }).click();
  await expect(planning(page).getByRole('checkbox')).toHaveCount(2);
  expect(item.calls[1].key).toBe(item.calls[0].key);
});

test('a partly failed add keeps what was not added, ticked and with the reason', async ({ page }) => {
  const item = new Goal({ plan, proposals: three });
  item.answers['proposals/accept'] = (route) => {
    item.add(item.proposals[0]);
    return route.fulfill({ json: { tickets: [{ proposal_id: 'p1', thread_id: 't-p1', asset_id: 'x' }], failed: [{ proposal_id: 'p2', code: 'goal_limit' }] } });
  };
  await start(page, [item], goal.name);
  await planning(page).getByRole('checkbox', { name: 'Map the free weekend events' }).check();
  await planning(page).getByRole('checkbox', { name: 'Write the opening paragraph' }).check();
  await planning(page).getByRole('button', { name: 'Add 2 tickets' }).click();
  await expect(page.locator('[data-toast="error"]')).toContainText('Added 1 ticket, 1 not added.');
  const left = planning(page).getByRole('checkbox', { name: 'Write the opening paragraph' });
  await expect(left).toBeChecked();
  await expect(left).toHaveAccessibleDescription('This goal is full.');
  await expect(planning(page).getByText('This goal is full.')).toBeVisible();
  await expect(planning(page).getByRole('checkbox')).toHaveCount(2);
  await shot(page, 'partly-failed');
});

test('a dismissed proposal leaves, and Undo brings it back', async ({ page }) => {
  const item = new Goal({ plan, proposals: three });
  await start(page, [item], goal.name);
  await planning(page).getByRole('button', { name: 'Dismiss “Map the free weekend events”' }).click();
  await expect(planning(page).getByRole('checkbox')).toHaveCount(2);
  await expect(page.getByRole('heading', { name: 'Proposed tickets' })).toBeFocused();
  await expect(page.locator('[data-toast="note"]')).toContainText('Dismissed “Map the free weekend events”.');
  await shot(page, 'dismissed');
  await page.locator('.action-toast').getByRole('button', { name: 'Undo' }).click();
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
  await expect(planning(page).getByRole('checkbox', { name: 'Map the free weekend events' })).not.toBeChecked();
  expect(item.calls.map(({ action, body }) => ({ action, body }))).toEqual([
    { action: 'proposals/dismiss', body: { ids: ['p1'] } }, { action: 'proposals/restore', body: { ids: ['p1'] } },
  ]);
});

test('a plan goes back with a comment, which stays when it is not sent', async ({ page }) => {
  const item = new Goal({ plan, proposals: three.slice(0, 2) });
  let reject!: () => void;
  const delayed = new Promise<void>((resolve) => { reject = resolve; });
  item.answers['plan/send-back'] = async (route) => { await delayed; await route.abort(); };
  await start(page, [item], goal.name);
  const open = planning(page).getByRole('button', { name: 'Send back' });
  await open.click();
  const form = planning(page).getByRole('form', { name: 'Send back' });
  const comment = form.getByLabel('What should change?');
  await expect(comment).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(open).toBeFocused();
  await open.click();
  await expect(planning(page).getByRole('button', { name: 'Add tickets' })).toHaveCount(0);
  await expect(form.getByRole('button', { name: 'Send back' })).toBeDisabled();
  await comment.fill('Fewer interviews.');
  await shot(page, 'send-back');
  await form.getByRole('button', { name: 'Send back' }).click();
  await expect(comment).toHaveJSProperty('readOnly', true);
  await expect(comment).toBeEnabled();
  reject();
  await expect(form.getByText('Factory could not save this change. Try again.')).toBeVisible();
  await expect(comment).toBeEditable();
  await expect(comment).toHaveValue('Fewer interviews.');
  await form.getByRole('button', { name: 'Send back' }).click();
  await expect(form).toHaveCount(0);
  await expect(planning(page).locator('.status')).toHaveText('Working');
  // Pending proposals stay while the planner works again.
  await expect(planning(page).getByRole('checkbox')).toHaveCount(2);
  await expect(open).toHaveCount(0);
  expect(item.calls[0].key).toBeTruthy();
  expect(item.calls[1].key).toBe(item.calls[0].key);
  expect(item.calls.at(-1)).toMatchObject({ action: 'plan/send-back', body: { plan_id: plan.thread_id, comment: 'Fewer interviews.' } });
});

test('an editor who does not hold the plan decides on proposals but cannot send it back', async ({ page }) => {
  await start(page, [new Goal({ plan: { ...plan, can_send_back: false }, proposals: three })], goal.name);
  await expect(planning(page).getByRole('button', { name: 'Add tickets' })).toBeVisible();
  await expect(planning(page).getByRole('button', { name: 'Send back' })).toHaveCount(0);
});

test('a planner that failed can be sent back, and one with a question is answered on its ticket', async ({ page }) => {
  const other = { ...goal, id: 'goal_june', name: 'Send the June issue' };
  await start(page, [new Goal({ plan: { ...plan, state: 'failed' } }), new Goal({ goal: other, plan: { ...plan, state: 'needs_you' } })], goal.name);
  await expect(planning(page).locator('.status')).toHaveText('Run failed');
  await expect(planning(page).getByRole('button', { name: 'Send back' })).toBeVisible();
  await shot(page, 'planner-failed');
  await page.getByRole('link', { name: 'All goals' }).click();
  await page.getByRole('link', { name: other.name, exact: true }).click();
  await expect(planning(page).locator('.status')).toHaveText('Needs you');
  await expect(planning(page).getByRole('link', { name: 'Answer' })).toHaveAttribute('href', '#request/plan-1');
  await expect(planning(page).getByRole('button', { name: 'Send back' })).toHaveCount(0);
  await shot(page, 'planner-asks');
});

test('live goals show a planner question alongside ticket attention', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await start(page, [new Goal({ plan: { ...plan, state: 'needs_you' }, progress: { ...none, total: 2, needs_attention: 2 } })]);
  await expect(page.locator('.goal-next')).toHaveText('Answer planner · 2 need attention');
  await shot(page, 'answer-and-attention');
});

test('live goals catch the first attachment and last removal without a Board change', async ({ page }) => {
  await page.clock.install();
  const item = new Goal();
  const row = { ...ticket('t-1', 'Mail the issue', 'todo'), due_date: '2020-01-01' };
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { has_more: false, threads: [row] } }));
  await start(page, [item], goal.name);
  const empty = page.getByText('No tickets yet.');
  await expect(empty).toBeVisible();
  item.requests = [row];
  item.progress = { ...none, total: 1, todo: 1 };
  await page.clock.fastForward(16000);
  await expect(page.getByRole('button', { name: 'Late 1' })).toBeVisible();
  item.requests = [];
  item.progress = none;
  await page.clock.fastForward(16000);
  await expect(empty).toBeVisible();
  await expect(page.getByRole('button', { name: 'Late 1' })).toHaveCount(0);
});

test('live goals refresh when the last Board ticket disappears', async ({ page }) => {
  const events = await mockEvents(page);
  const row = ticket('t-1', 'Mail the issue', 'todo');
  const item = new Goal({ requests: [row], progress: { ...none, total: 1, todo: 1 } });
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { has_more: false, threads: item.requests } }));
  await start(page, [item], goal.name);
  await expect(page.locator('.goal-ticket')).toContainText(row.title);
  item.requests = [];
  item.progress = none;
  await events.send([row.id]);
  await expect(page.getByText('No tickets yet.')).toBeVisible();
});

for (const view of ['list', 'goal', 'planner']) {
  test(`live goals retry a failed ${view} read once for 100 Board changes`, async ({ page }) => {
    await page.clock.install();
    const events = await mockEvents(page);
    const planner = view === 'planner';
    const rows = Array.from({ length: 100 }, (_, i) => ticket(planner && !i ? plan.thread_id : 't-' + i, 'Ticket ' + i, 'working'));
    const item = new Goal(planner ? { plan: { ...plan, state: 'working' } } : { requests: [rows[0]], progress: { ...none, total: 1, in_progress: 1 } });
    await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { has_more: false, threads: rows } }));
    await start(page, [item], view === 'list' ? undefined : goal.name);
    const status = page.locator(view === 'list' ? '.goal-next' : planner ? '.goal-plan .status' : '.goal-ticket .ticket-state');
    const before = view === 'list' ? '1 in progress' : 'Working';
    await expect(status).toHaveText(before);
    let reads = 0;
    await page.route('**/ui/api/v1/goals' + (view === 'list' ? '' : '/' + goal.id), route => {
      if (++reads === 1) return route.fulfill({ status: 503, json: {} });
      return route.fallback();
    });
    for (const row of rows) row.state = 'failed';
    if (item.plan) item.plan.state = 'failed';
    else {
      item.requests = [rows[0]];
      item.progress = { ...none, total: 1, needs_attention: 1 };
    }
    await events.send(rows.map(row => row.id));
    await expect.poll(() => reads).toBe(1);
    await expect(status).toHaveText(before);
    await page.clock.fastForward(16000);
    await expect(status).toHaveText(view === 'list' ? '1 needs attention' : 'Run failed');
    expect(reads).toBe(2);
  });
}

test('a live ticket date and completion update the open goal', async ({ page }) => {
  const events = await mockEvents(page);
  const row = { ...ticket('t-1', 'Mail the issue', 'todo'), due_date: '2099-01-01' };
  const item = new Goal({ progress: { ...none, total: 1, todo: 1 } });
  item.requests = [row];
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { has_more: false, threads: [row] } }));
  await start(page, [item], goal.name);
  await expect(page.locator('.goal-ticket .ticket-state')).toHaveText('Todo');
  const link = page.getByRole('link', { name: row.title });
  await link.focus();
  row.due_date = '2020-01-01';
  await events.send([row.id]);
  await expect(page.getByRole('button', { name: 'Late 1' })).toBeVisible();
  await expect(link).toBeFocused();
  row.state = 'done';
  item.progress = { ...none, total: 1, done: 1 };
  await events.send([row.id]);
  await expect(page.locator('.goal-ticket .ticket-state')).toHaveText('Done');
  await expect(link).toBeFocused();
  await expect(page.getByText('1 of 1 done')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Late 1' })).toHaveCount(0);
});

test('a live list keeps its last read then catches a failed planner outside the Board', async ({ page }) => {
  await page.clock.install();
  const item = new Goal({ plan: { ...plan, state: 'working' } });
  await start(page, [item]);
  const next = page.locator('.goal-next');
  await expect(next).toHaveText('Planning');
  let failed = false;
  await page.route('**/ui/api/v1/goals', async route => {
    await route.fulfill({ status: 503, json: {} });
    failed = true;
  }, { times: 1 });
  item.plan!.state = 'failed';
  item.progress = { ...none, total: 2, needs_attention: 2 };
  await page.clock.fastForward(16000);
  await expect.poll(() => failed).toBe(true);
  await expect(next).toHaveText('Planning');
  await page.clock.fastForward(16000);
  await expect(next).toContainText('Planner failed');
  await expect(next).toContainText('2 need attention');
  await shot(page, 'failure-and-attention');
});

test('a private planner run says assigned without revealing the queue', async ({ page }) => {
  await start(page, [new Goal({ plan: { ...plan, state: 'assigned', can_send_back: false } })]);
  await expect(page.locator('.goal-next')).toHaveText('Planner assigned');
  await page.getByRole('link', { name: goal.name, exact: true }).click();
  await expect(planning(page)).toContainText('Assigned');
  await expect(planning(page)).not.toContainText(/Working|Queued/);
  await shot(page, 'assigned-plan');
});

test('a working plan outside the board page catches up without a board event', async ({ page }) => {
  await page.clock.install();
  const item = new Goal({ plan: { ...plan, state: 'working' } });
  await start(page, [item], goal.name);
  await expect(planning(page).locator('.status')).toHaveText('Working');
  item.plan = plan;
  item.proposals = structuredClone(three);
  await page.clock.fastForward(16000);
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
});

test('a delayed goal read cannot undo a saved date change', async ({ page }) => {
  await page.clock.install();
  const item = new Goal();
  item.answers[''] = route => route.fulfill({ json: { goal: { ...goal, due_date: null } } });
  await start(page, [item], goal.name);
  const path = `**/ui/api/v1/goals/${goal.id}`;
  let hold!: (route: Route) => void;
  const delayed = new Promise<Route>(resolve => { hold = resolve; });
  await page.route(path, hold, { times: 1 });
  await page.clock.fastForward(16000);
  const read = await delayed;
  const date = page.getByRole('button', { name: /(set|change) due date$/i });
  await date.click();
  await page.getByRole('button', { name: 'Clear due date' }).click();
  await expect(date).toContainText('Set due date');
  const finished = page.waitForEvent('requestfinished', request => request === read.request());
  await read.fulfill({ json: item.detail() });
  await finished;
  await page.clock.runFor(100);
  await expect(date).toContainText('Set due date');
});

for (const view of ['list', 'detail']) {
  test(`an unreadable goal ${view} response keeps the last result until recovery`, async ({ page }) => {
    await page.clock.install();
    const item = new Goal();
    const list = view === 'list';
    await start(page, [item], list ? undefined : goal.name);
    const title = page.getByRole(list ? 'link' : 'heading', { name: goal.name, exact: true });
    await expect(title).toBeVisible();
    const path = '/ui/api/v1/goals' + (list ? '' : '/' + goal.id);
    await page.route('**' + path, route => route.fulfill({ contentType: 'application/json', body: '{' }), { times: 1 });
    const finished = page.waitForEvent('requestfinished', request => request.url().endsWith(path));
    await page.clock.fastForward(16000);
    await finished;
    await page.clock.runFor(100);
    await expect(title).toBeVisible();
    item.goal.name = 'Send the June issue';
    await page.clock.fastForward(16000);
    await expect(page.getByRole(list ? 'link' : 'heading', { name: item.goal.name, exact: true })).toBeVisible();
  });
}

test('a slow due date change keeps proposals that just arrived', async ({ page }) => {
  const item = new Goal({ plan: { ...plan, state: 'working' } });
  const events = await mockEvents(page);
  const threads: Row[] = [];
  await page.route('**/ui/api/v1/threads?*', (route) => route.fulfill({ json: { has_more: false, threads } }));
  let answer!: () => void;
  const delayed = new Promise<void>((resolve) => { answer = resolve; });
  item.answers[''] = async (route) => {
    await delayed;
    await route.fulfill({ json: { goal: { ...goal, due_date: null } } });
  };
  await start(page, [item], goal.name);
  await page.getByRole('button', { name: /(set|change) due date$/i }).click();
  const clear = page.getByRole('button', { name: 'Clear due date' });
  await clear.click();
  await expect(page.getByRole('button', { name: /(set|change) due date$/i })).toBeDisabled();
  item.plan = plan;
  item.proposals = structuredClone(three);
  threads.push({ ...ticket('plan-1', 'Plan: Send the May issue', 'review'), status: 'done' });
  await events.send(['plan-1']);
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
  answer();
  await expect(page.getByRole('button', { name: /(set|change) due date$/i })).toContainText('Set due date');
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
  await expect(planning(page).getByRole('button', { name: 'Send back' })).toBeVisible();
});

test('the first board snapshot of the planner can already have proposals', async ({ page }) => {
  const item = new Goal({ plan: { ...plan, state: 'working' } });
  const events = await mockEvents(page);
  const threads: Row[] = [];
  await page.route('**/ui/api/v1/threads?*', (route) => route.fulfill({ json: { has_more: false, threads } }));
  await start(page, [item], goal.name);
  await expect(planning(page).locator('.status')).toHaveText('Working');
  item.plan = plan;
  item.proposals = structuredClone(three);
  threads.push({ ...ticket('plan-1', 'Plan: Send the May issue', 'review'), status: 'done' });
  await events.send(['plan-1']);
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
});

test('Send back keeps its comment when another run starts', async ({ page }) => {
  const item = new Goal({ plan });
  const events = await mockEvents(page);
  let row = { ...ticket('plan-1', 'Plan: Send the May issue', 'review'), job_ids: [] as string[] };
  await page.route('**/ui/api/v1/threads?*', (route) => route.fulfill({ json: { has_more: false, threads: [row] } }));
  await start(page, [item], goal.name);
  await planning(page).getByRole('button', { name: 'Send back' }).click();
  const comment = page.getByLabel('What should change?');
  await comment.fill('More local stories.');
  item.plan = { ...plan, state: 'working' };
  row = { ...row, state: 'working', updated_at: '2026-12-10T09:05:00Z' };
  await events.send(['plan-1']);
  await expect(planning(page).locator('.status')).toHaveText('Working');
  await expect(comment).toHaveValue('More local stories.');
  item.answers['plan/send-back'] = refuse(409, 'cannot_start');
  await planning(page).getByRole('button', { name: 'Send back' }).click();
  await expect(planning(page).getByText('Server words.')).toBeVisible();
  await expect(comment).toHaveValue('More local stories.');
});

test('proposals appear and are read out when the planner finishes', async ({ page }) => {
  const item = new Goal({ plan: { ...plan, state: 'working' } });
  const events = await mockEvents(page);
  let row = { ...ticket('plan-1', 'Plan: Send the May issue', 'working'), job_ids: [] as string[] };
  await page.route('**/ui/api/v1/threads?*', (route) => route.fulfill({ json: { has_more: false, threads: [row] } }));
  await start(page, [item], goal.name);
  await expect(planning(page).locator('.status')).toHaveText('Working');
  item.plan = plan;
  item.proposals = structuredClone(three);
  row = { ...row, state: 'review', status: 'done', updated_at: '2026-12-10T09:05:00Z' };
  await events.send(['plan-1']);
  await expect(planning(page).getByRole('checkbox')).toHaveCount(3);
  await expect(said(page)).toContainText('3 proposed tickets');
});

for (const [who, change] of [['a closed goal', { closed: true }], ['a reader who may not edit', { can_edit: false, can_delete: false }]] as const) {
  test(`${who} shows the plan without anything to decide`, async ({ page }) => {
    const item = new Goal({ goal: { ...goal, ...change }, plan, proposals: three });
    await start(page, [], undefined);
    await page.unroute('**/ui/api/v1/goals**');
    await page.route('**/ui/api/v1/goals**', (route) => route.fulfill({ json: item.detail() }));
    await page.evaluate(() => { location.hash = '#goal/goal_may'; });
    await expect(page.getByRole('heading', { name: goal.name, exact: true })).toBeVisible();
    await planning(page).getByRole('button', { name: 'Map the free weekend events', exact: true }).click();
    await expect(page.getByText('Leave out the paid ones.')).toBeVisible();
    await expect(planning(page).getByRole('checkbox')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /^(Dismiss|Add|Send back|Planner)/ })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'New ticket for this goal' })).toHaveCount('closed' in change ? 0 : 1);
    await shot(page, 'closed' in change ? 'closed' : 'reader');
  });
}

test('a server that cannot plan yet shows the goal as before', async ({ page }) => {
  const item = new Goal();
  await start(page, [], undefined);
  await page.unroute('**/ui/api/v1/goals**');
  const { plan: _plan, proposals: _proposals, can_plan_with_agents: _can, ...old } = item.detail();
  const { plan_state: _state, proposals: _count, ...row } = item.row();
  await page.route('**/ui/api/v1/goals**', (route) => route.fulfill({ json: route.request().url().includes('goal_may') ? old : { goals: [row] } }));
  await page.reload();
  await visitPage(page, 'Goals');
  await expect(page.locator('.goal-next')).toHaveText('No tickets yet');
  await page.getByRole('link', { name: goal.name, exact: true }).click();
  await expect(page.getByText('No tickets yet.')).toBeVisible();
  await expect(page.getByRole('button', { name: /^Planner/ })).toHaveCount(0);
});

test('New ticket on a goal fills in its project and goal, and keeps them when the first save fails', async ({ page }) => {
  await start(page, [new Goal()], goal.name);
  let failed = false;
  let attached: unknown;
  await page.route('**/ui/api/v1/threads', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    if (!failed) { failed = true; return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Factory could not save this ticket.' } } }); }
    return route.fallback();
  });
  await page.route('**/ui/api/v1/threads/*/goal', (route) => { attached = route.request().postDataJSON(); return route.fulfill({ json: { goal: { id: goal.id, name: goal.name } } }); });
  await page.getByRole('button', { name: 'New ticket for this goal' }).click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await expect(form.getByLabel('Goal', { exact: true })).toContainText(goal.name);
  await expect(form.getByLabel('Project', { exact: true })).toContainText('fixture');
  await form.getByLabel('Ticket title', { exact: true }).fill('Choose the cover photo');
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name: 'No one' }).click();
  await form.getByRole('button', { name: 'Add to Todo' }).click();
  await expect(form.getByText('Factory could not save this ticket.')).toBeVisible();
  await expect(form.getByLabel('Ticket title', { exact: true })).toHaveValue('Choose the cover photo');
  await expect(form.getByLabel('Goal', { exact: true })).toContainText(goal.name);
  await form.getByRole('button', { name: 'Add to Todo' }).click();
  await expect(form).toBeHidden();
  expect(attached).toEqual({ goal_id: goal.id });
});

test('a draft is kept when New ticket is opened from a goal, and can move there; Cancel returns to the goal', async ({ page }) => {
  await start(page, [new Goal()], goal.name);
  await page.getByRole('button', { name: 'New ticket for this goal' }).click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('heading', { name: goal.name, exact: true })).toBeVisible();
  await page.goto(page.url().replace(/#.*/, '#workbench'));
  await page.getByRole('button', { name: 'New ticket', exact: true }).first().click();
  await form.getByLabel('Goal', { exact: true }).click();
  await page.getByRole('option', { name: 'No goal' }).click();
  await form.getByLabel('Ticket title', { exact: true }).fill('Something else');
  await form.getByRole('button', { name: 'Cancel' }).click();
  await visitPage(page, 'Goals');
  await page.getByRole('link', { name: goal.name, exact: true }).click();
  await page.getByRole('button', { name: 'New ticket for this goal' }).click();
  await expect(form.getByLabel('Ticket title', { exact: true })).toHaveValue('Something else');
  await expect(form.getByLabel('Goal', { exact: true })).toContainText('No goal');
  await form.getByRole('button', { name: `Move to ${goal.name}` }).click();
  await expect(form.getByLabel('Goal', { exact: true })).toContainText(goal.name);
});

for (const [name, width, height] of [['desktop', 1440, 900], ['ipad-sideways', 1180, 820], ['ipad-upright', 820, 1180], ['phone', 390, 844]] as const) {
  for (const colorScheme of ['light', 'dark'] as const) {
    test.describe(`${name} ${colorScheme}`, () => {
      test.use({ viewport: { width, height }, colorScheme, hasTouch: name !== 'desktop' });
      test('the goal and the list fit, also with larger text', async ({ page }) => {
        const item = new Goal({ plan, proposals: [...three, proposal(4, 'Ask every restaurant, shop and farm in the valley for one photo of their spring table before the end of April')],
          progress: { ...none, total: 4, done: 2, in_progress: 1, todo: 1 }, requests: [ticket('t1', 'Check the venue links', 'working'), ticket('t2', 'Choose the cover photo', 'todo'), ticket('t3', 'Get permission for the photos', 'done'), ticket('t4', 'Plan the pages', 'done')] });
        const more = [['g2', 'Cook in the new kitchen', { ...plan, state: 'working' }], ['g3', 'Restore a lost photo', null]] as const;
        await start(page, [item, ...more.map(([id, title, own]) => new Goal({ goal: { ...goal, id, name: title }, plan: own }))]);
        const fits = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
        await expect(page.getByText('Review 4 proposals')).toBeVisible();
        await fits();
        await shot(page, `list-${name}-${colorScheme}`);
        await page.getByRole('link', { name: 'Restore a lost photo' }).click();
        await expect(page.getByRole('button', { name: 'Planner: Planner' })).toBeVisible();
        await fits();
        await shot(page, `unplanned-${name}-${colorScheme}`);
        await page.getByRole('link', { name: 'All goals' }).click();
        await page.getByRole('link', { name: goal.name, exact: true }).click();
        await planning(page).getByRole('button', { name: 'Map the free weekend events', exact: true }).click();
        for (const title of ['Map the free weekend events', 'Write the opening paragraph']) await planning(page).getByRole('checkbox', { name: title }).check();
        await expect(planning(page).getByRole('button', { name: 'Add 2 tickets' })).toBeVisible();
        await fits();
        await shot(page, `goal-${name}-${colorScheme}`);
        if (name !== 'desktop') {
          for (const target of await planning(page).locator('button, a, .goal-pick').all()) {
            const box = (await target.boundingBox())!;
            expect(Math.min(box.width, box.height), await target.textContent() ?? '').toBeGreaterThanOrEqual(44);
          }
        }
        await page.evaluate(() => { document.documentElement.style.fontSize = '107%'; });
        await fits();
        await shot(page, `goal-large-text-${name}-${colorScheme}`);
      });
    });
  }
}
