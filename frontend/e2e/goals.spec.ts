import { nativeField } from './controls.js';
import { visitPage } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Goals are checked against a small in-memory store served by mocked Goal calls.
// The session and the real submitter token come from the running dashboard fixture.
const created = '2026-12-10T09:00:00Z';
const agents = [{ name: 'codex', label: 'Codex', ready: true }];

type Progress = { total: number; todo?: number; done: number; in_progress: number; needs_attention: number };
type Goal = { id: string; project: string; name: string; description: string; closed: boolean; can_edit: boolean; can_delete?: boolean; owner?: string; owner_name?: string; due_date?: string | null; created_by?: string; created_at: string; updated_at: string };
type Row = { id: string; title: string; status: string; state?: string; mine: boolean; can_open?: boolean; created_at: string; updated_at: string };
type Detail = { goal: Goal; progress: Progress; requests: Row[]; pull_requests: { thread_id: string; title: string; url: string; number: number }[] };
type Write = { method: string; path: string; body: Record<string, unknown> | null };

const launch: Detail = {
  goal: { id: 'goal_launch', can_delete: true, project: 'fixture', name: 'Launch the spring menu', description: 'Every item on the spring menu is live on the website.', closed: false, can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created },
  progress: { total: 3, done: 1, in_progress: 2, needs_attention: 0 },
  requests: [
    { id: 'req-menu', title: 'Update the menu page', status: 'in_progress', mine: true, can_open: true, created_at: created, updated_at: created },
    { id: 'req-prices', title: 'Check the prices', status: 'done', mine: true, can_open: true, created_at: created, updated_at: created },
    { id: 'req-teammate', title: 'Order the new badges', status: 'in_progress', mine: false, can_open: true, created_at: created, updated_at: created },
  ],
  pull_requests: [{ thread_id: 'req-prices', title: 'Check the prices', url: 'https://github.com/example/fixture/pull/7', number: 7 }],
};

test('the creator can choose another person and a date before creating a goal', async ({ page }) => {
  const writes = await mockGoals(page, []);
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'e2e-submitter', name: 'Alice' }, { id: 'other', name: 'Bob' }] } }));
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('button', { name: 'New goal', exact: true }).click();
  await page.getByLabel('Goal name', { exact: true }).fill('Menu');
  await page.getByRole('button', { name: 'Owner: Alice' }).click();
  await expect(page.getByRole('group', { name: 'Agents' })).toHaveCount(0);
  await page.getByRole('menuitemradio', { name: 'Bob' }).click();
  await page.getByLabel('Due date').fill('2031-12-01');
  await page.getByRole('button', { name: 'Create goal' }).click();
  await expect.poll(() => writes[0]?.body).toMatchObject({ owner: 'other', due_date: '2031-12-01' });
});

test.describe('goal deadlines', () => {
  test.use({ timezoneId: 'America/Los_Angeles' });
  test('late tickets follow local days and failed planners are not planning', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await signIn(page, 'submitter');
    // Still December 14 here, already December 15 in UTC.
    await page.clock.setFixedTime(new Date('2026-12-15T03:00:00Z'));
    const requests = ['done', 'todo', 'review', 'stopped', 'failed'].map((state, i) => ({
      ...launch.requests[0], id: state, title: state === 'review' ? 'Long'.repeat(20) : state, state,
      due_date: ['2026-12-10', '2026-12-14', '2026-12-13', '2026-12-12', undefined][i], owner_name: 'May Lee',
    }));
    const progress = { total: 5, done: 1, todo: 1, stopped: 1, review: 1, in_progress: 0, needs_attention: 1 };
    const goal = { ...launch.goal, due_date: '2026-12-14' };
    await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [
      { ...goal, id: 'calm', name: 'Calm', progress: launch.progress },
      { ...goal, id: 'late', name: 'Late', progress: launch.progress, open_due_dates: ['2026-12-13'] },
      { ...goal, id: 'plan', name: 'Plan', progress: launch.progress, plan_state: 'failed' },
      { ...goal, progress, open_due_dates: ['2026-12-14', '2026-12-13', '2026-12-12'] },
    ] } }));
    await page.route('**/ui/api/v1/goals/goal_launch', route => route.fulfill({ json: { goal, progress, requests, pull_requests: [] } }));
    await openGoals(page);
    await page.reload();
    await expect(page.locator('.goal-link')).toHaveText(['Plan', goal.name, 'Late', 'Calm']);
    await expect(page.getByText('Planner failed')).toBeVisible();
    await expect(page.getByText('Planning', { exact: true })).toHaveCount(0);
    await expect(page.getByText('2 tickets late')).toBeVisible();
    await expect(page.getByText('1 needs attention')).toBeVisible();
    await page.getByRole('link', { name: goal.name }).press('Enter');
    await expect(page.getByText('2 tickets late')).toBeVisible();
    await expect(page.locator('.goal-state')).toHaveText('Open');
    await expect(page.locator('.goal-requests .status')).toHaveText(['Run failed', 'Stopped', 'Ready to review', 'Todo', 'Done']);
    await expect(page.locator('.goal-requests .is-overdue')).toHaveCount(2);
    await expect(page.getByText('Due today')).toBeVisible();
    await expect(page.getByRole('img', { name: 'May Lee' })).toHaveCount(5);
    const title = page.locator('.goal-requests a').nth(1);
    expect(await title.evaluate(link => link.clientWidth)).toBeGreaterThan(300);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  });
});

test('dated goals come first, only open goals show overdue, and unknown owners stay private', async ({ page }) => {
  const goals = [null, '2031-06-10', '2001-06-01', '2000-12-01'].map((due_date, i) => ({
    ...launch, goal: { ...launch.goal, id: 'goal_' + i, name: 'Menu ' + i, due_date, closed: i === 3, owner: 'raw-id', owner_name: i === 1 ? 'Alice' : 'raw-id' },
  }));
  await mockGoals(page, goals);
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('button', { name: 'Filter goals' }).click();
  await page.getByLabel('Show closed goals').check();
  await page.keyboard.press('Escape');
  await expect(page.locator('.goal-list a')).toHaveText(['Menu 2', 'Menu 1', 'Menu 0', 'Menu 3']);
  await expect(page.locator('.goal-list').getByText(/Overdue/)).toHaveCount(1);
  // The row's link must not cover the face, whose name shows on hover.
  await page.getByRole('img', { name: 'Alice' }).hover({ timeout: 5000 });
  await expect(page.locator('.goal-card').first().getByRole('img', { name: 'Someone' })).toBeVisible();
  await expect(page.locator('.goal-card').last()).toContainText('Dec 1, 2000');
  await page.getByRole('link', { name: 'Menu 2' }).click();
  await expect(page.getByRole('button', { name: 'Owner: Someone' })).toBeVisible();
  await expect(page.locator('.goal-page')).not.toContainText('raw-id');
  await expect(page.locator('.goal-state')).toHaveText('Overdue');
});

for (const width of [390, 1280]) {
  test('an owner edits dates and clears ownership but cannot delete at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 860 });
    const writes = await mockGoals(page, [{ ...launch, goal: { ...launch.goal, owner: 'former', owner_name: 'Lee', can_delete: false } }]);
    await signIn(page, 'submitter');
    await openGoals(page);
    await page.getByRole('link', { name: launch.goal.name }).click();
    await expect(page.getByRole('button', { name: 'Edit goal' })).toBeVisible();
    if (width === 390) await page.getByRole('button', { name: 'More goal actions' }).click();
    await expect(page.getByRole('button', { name: 'Delete goal' })).toHaveCount(0);
    if (width === 390) await page.keyboard.press('Escape');
    await expect(page.locator('.goal-state')).toHaveText('Open');
    await page.getByLabel('Due date', { exact: true }).fill('2030-01-01');
    const save = page.getByRole('button', { name: 'Save due date' });
    await expect(save.locator('svg')).toBeVisible();
    await save.click();
    const clear = page.getByRole('button', { name: 'Clear due date' });
    await expect(clear).toBeVisible();
    const rowHeight = () => page.locator('.goal-assignment').evaluate((row) => row.getBoundingClientRect().height);
    const saved = await rowHeight();
    await page.getByLabel('Due date', { exact: true }).fill('2030-01-02');
    await expect(clear).toHaveCount(0);
    expect(await rowHeight()).toBe(saved);
    await page.getByLabel('Due date', { exact: true }).fill('2030-01-01');
    const size = await clear.boundingBox();
    if (width === 390) expect(Math.min(size!.width, size!.height)).toBeGreaterThanOrEqual(44);
    await clear.click();
    await expect(page.getByLabel('Due date', { exact: true })).toHaveValue('');
    await page.getByRole('button', { name: 'Owner: Lee' }).click();
    await page.getByRole('menuitemradio', { name: 'No one' }).click();
    await expect(page.getByRole('button', { name: 'Owner: No one' })).toBeVisible();
    // Each change sends only its own field, so an old page cannot undo a teammate's edit.
    expect(writes.map((write) => write.body)).toEqual([{ due_date: '2030-01-01' }, { due_date: null }, { owner: '' }]);
  });
}

// readOnly is the same Goal as a teammate sees it: no creator, no editor.
function readOnly(detail: Detail): Detail {
  const { created_by: _creator, ...rest } = detail.goal;
  return { ...detail, goal: { ...rest, can_edit: false, can_delete: false } };
}

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// E2E_TOUR set to a folder saves a screenshot of each state for review.
async function shot(page: Page, name: string, fullPage = false) {
  const folder = process.env.E2E_TOUR;
  if (!folder) return;
  await page.screenshot({ path: `${folder}/${name}.png`, fullPage });
}

function summary(detail: Detail) {
  return { ...detail.goal, progress: detail.progress };
}

// mockGoals serves the Goal calls from an in-memory map and records every write.
async function mockGoals(page: Page, initial: Detail[]): Promise<Write[]> {
  const writes: Write[] = [];
  // Each test gets its own copy, so a write in one test does not change the shared fixtures.
  const goals = new Map(initial.map((detail) => [detail.goal.id, structuredClone(detail)]));
  await page.route('**/ui/api/v1/goals**', async (route: Route) => {
    const request = route.request();
    const url = new URL(request.url());
    const method = request.method();
    const path = url.pathname.replace('/ui/api/v1/goals', '');
    const body = request.postData() ? JSON.parse(request.postData() || '{}') as Record<string, unknown> : null;
    if (method !== 'GET') writes.push({ method, path, body });
    if (path === '' && method === 'GET') {
      const project = url.searchParams.get('project');
      return route.fulfill({ json: { goals: [...goals.values()].filter((item) => !project || item.goal.project === project).map(summary) } });
    }
    if (path === '' && method === 'POST') {
      const saved: Detail = { goal: { id: 'goal_new', project: String(body?.project), name: String(body?.name), description: String(body?.description ?? ''), closed: false, can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created }, progress: { total: 0, done: 0, in_progress: 0, needs_attention: 0 }, requests: [], pull_requests: [] };
      goals.set(saved.goal.id, saved);
      return route.fulfill({ status: 201, json: { goal: saved.goal } });
    }
    const id = decodeURIComponent(path.replace(/^\//, ''));
    const detail = goals.get(id);
    if (!detail) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Resource not found.' } } });
    if (method === 'GET') return route.fulfill({ json: detail });
    if (method === 'PUT') {
      detail.goal = { ...detail.goal, ...body };
      return route.fulfill({ json: { goal: detail.goal } });
    }
    goals.delete(id);
    return route.fulfill({ status: 204 });
  });
  return writes;
}

async function signIn(page: Page, token: string) {
  const runtime = await fixture();
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, agents } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token === 'submitter' ? runtime.submitterToken : runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

async function openGoals(page: Page) {
  await visitPage(page, 'Goals');
  await expect(page.getByRole('heading', { name: 'Goals', exact: true })).toBeVisible();
}

test('attention counts and known faces identify the work that needs a decision', async ({ page }) => {
  const requests = launch.requests.map((request, i) => i === 0 ? { ...request, status: 'needs_answer' } : request);
  await mockGoals(page, [{ ...launch, requests, progress: { ...launch.progress, in_progress: 1, needs_attention: 1 } }]);
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { has_more: false, threads: [
    { ...requests[0], job_ids: [], run_agent: 'Codex', owner: 'alice', owner_name: 'Alice Chen' },
  ] } }));
  await signIn(page, 'submitter');
  await openGoals(page);
  await expect(page.locator('.goal-next')).toHaveText('1 needs attention');
  await page.getByRole('link', { name: launch.goal.name }).click();
  await expect(page.getByRole('img', { name: '1 needs attention', exact: true })).toBeVisible();
  const rows = page.locator('.goal-requests li');
  await expect(rows.first().getByRole('img', { name: 'Codex' })).toBeVisible();
  await expect(rows.first().getByRole('img', { name: 'Alice Chen' })).toBeVisible();
  await expect(rows.last().locator('.ticket-face')).toHaveCount(0);
});

test('the creator reads progress and pull requests and can edit the goal', async ({ page }) => {
  await mockGoals(page, [launch]);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await shot(page, 'goals-list-desktop');
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await expect(page.getByRole('progressbar', { name: '1 of 3 done' })).toHaveAttribute('value', '1');
  const line = page.getByRole('progressbar', { name: '1 of 3 done' });
  await expect(line).toBeVisible();
  await expect(line).toHaveAttribute('max', '3');
  await expect(page.getByRole('img', { name: '2 in progress', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Pull requests' }).getByRole('link', { name: 'Check the prices', exact: true })).toHaveAttribute('href', 'https://github.com/example/fixture/pull/7');
  await expect(page.getByRole('button', { name: 'Edit goal' })).toBeVisible();
  await shot(page, 'goal-creator-desktop');
});

test('a goal counts its todo tickets apart from the work in progress, and leaves out a zero count', async ({ page }) => {
  const tickets: Detail = {
    ...launch,
    goal: { ...launch.goal, id: 'goal_tickets', name: 'Plan the offsite' },
    progress: { total: 4, todo: 2, done: 1, in_progress: 1, needs_attention: 0 },
    requests: [],
    pull_requests: [],
  };
  const attention = (id: string, name: string, needs_attention: number): Detail => ({ ...tickets, goal: { ...tickets.goal, id, name }, progress: { ...tickets.progress, needs_attention } });
  await mockGoals(page, [tickets, { ...launch, progress: { ...launch.progress, todo: 0 } }, attention('goal_one', 'Fix the till', 1), attention('goal_two', 'Paint the wall', 2)]);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  const counts = () => page.locator('.goal-counts [role="img"]').evaluateAll(items => items.map(item => item.getAttribute('aria-label')));
  for (const [name, words] of Object.entries({
    'Plan the offsite': ['2 to do', '1 in progress'], 'Launch the spring menu': ['2 in progress'],
    'Fix the till': ['2 to do', '1 in progress', '1 needs attention'], 'Paint the wall': ['2 to do', '1 in progress', '2 need attention'],
  })) {
    await page.getByRole('link', { name, exact: true }).click();
    await expect.poll(counts).toEqual(words);
    await page.getByRole('link', { name: 'All goals' }).click();
  }
});

test('a GitLab server names the goal results as merge requests', async ({ page }) => {
  const gitlab: Detail = { ...launch, pull_requests: [{ ...launch.pull_requests[0], url: 'https://gitlab.example.com/example/fixture/-/merge_requests/7' }] };
  await mockGoals(page, [gitlab]);
  await page.route(/\/ui\/(login|session)$/, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), agents, provider: 'gitlab' } });
  });
  const runtime = await fixture();
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  const pulls = page.locator('.goal-pulls li');
  await expect(page.getByRole('heading', { name: 'Merge requests', exact: true })).toBeVisible();
  await expect(pulls).toContainText('Check the prices!7');
  await expect(pulls).not.toContainText('#7');
});

test('a long goal fits a phone and a failed detail load can be retried', async ({ page }) => {
  const name = 'SpringMenu'.repeat(8);
  await mockGoals(page, [{ ...launch, goal: { ...launch.goal, name } }]);
  await page.route('**/ui/api/v1/goals/goal_launch', route => route.fulfill({ status: 500, json: {} }), { times: 1 });
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page, 'submitter');
  await openGoals(page);
  const link = page.getByRole('link', { name, exact: true });
  await expect(link).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await link.press('Enter');
  await page.getByRole('button', { name: 'Try again' }).press('Enter');
  await expect(page.getByRole('link', { name: 'Update the menu page', exact: true })).toHaveAttribute('href', '#request/req-menu');
});

test('a retry keeps its button in place until the goal loads, and saving the edit form returns to Edit goal', async ({ page }) => {
  await mockGoals(page, [launch]);
  let answer = () => {};
  let calls = 0;
  await page.route('**/ui/api/v1/goals/goal_launch', async (route) => {
    if (route.request().method() !== 'GET' || ++calls > 3) return route.fallback();
    if (calls > 1) await new Promise<void>((resolve) => { answer = resolve; });
    return calls === 3 ? route.fallback() : route.fulfill({ status: 500, json: {} });
  });
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  const error = page.locator('[data-message="error"]').filter({ hasText: 'Factory could not open this goal.' });
  const retry = error.getByRole('button', { name: 'Try again' });
  const assertive = page.locator('[data-announcer="assertive"]');
  await expect(assertive).toHaveText('Factory could not open this goal.');
  // Count each time the words are put in the region a screen reader follows.
  await assertive.evaluate((region) => {
    new MutationObserver(() => { if (region.textContent) region.setAttribute('data-said', String(Number(region.getAttribute('data-said')) + 1)); }).observe(region, { childList: true });
  });
  for (const attempt of [2, 3]) {
    await retry.focus();
    await page.keyboard.press('Enter');
    await expect.poll(() => calls).toBe(attempt);
    await expect(error).toBeVisible();
    await expect(retry).toBeDisabled();
    await expect(retry).toBeFocused();
    answer();
    if (attempt === 2) {
      await expect(retry).toBeEnabled();
      await expect(retry).toBeFocused();
      // The same failure a second time is read again.
      await expect(assertive).toHaveAttribute('data-said', '1');
      await expect(assertive).toHaveText('Factory could not open this goal.');
    }
  }
  await expect(page.getByRole('heading', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await expect(error).toHaveCount(0);

  await page.getByRole('button', { name: 'Edit goal' }).press('Enter');
  await page.getByLabel('Goal name', { exact: true }).fill('Launch the summer menu');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Launch the summer menu', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit goal' })).toBeFocused();
});

test('on a desktop every goal keeps its owner and due date on one line', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockGoals(page, ['2031-01-17', '2031-11-26', '2031-03-31'].map((due_date, i) => ({ ...launch, goal: { ...launch.goal, id: 'goal_' + i, name: 'Menu ' + i, due_date, owner: 'raw-id', owner_name: 'Alice' } })));
  await signIn(page, 'submitter');
  await openGoals(page);
  const rows = page.locator('.goal-card');
  await expect(rows).toHaveCount(3);
  const faces = new Set<number>();
  for (const row of await rows.all()) {
    const [face, due] = await Promise.all([row.locator('.goal-facts .ticket-face').boundingBox(), row.locator('.ticket-due').boundingBox()]);
    expect(face!.x + face!.width).toBeLessThanOrEqual(due!.x);
    expect(due!.height).toBeLessThan(30);
    faces.add(Math.round(face!.x));
  }
  expect(faces.size).toBe(1);
});

test('on a desktop New goal ends at the panel edge above the centred rows', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await mockGoals(page, [launch]);
  await signIn(page, 'submitter');
  await openGoals(page);
  const right = async (box: Promise<{ x: number; width: number } | null>) => { const found = (await box)!; return found.x + found.width; };
  const row = page.locator('.goal-list > li').first();
  await expect(row).toBeVisible();
  const button = await right(page.getByRole('button', { name: 'New goal', exact: true }).boundingBox());
  const panel = await right(page.locator('.goals-page').boundingBox());
  expect(button).toBeCloseTo(panel - 20);
  expect((await row.boundingBox())!.width).toBeCloseTo(960, 1);
  expect(button).toBeGreaterThan(await right(row.boundingBox()));
});

test('goals and requests that need attention come first, and every request the reader can open is a link', async ({ page }) => {
  const row = (id: string, state: string, extra: Partial<Row> = {}): Row => ({ id, title: `Request ${id}`, status: 'in_progress', state, mine: false, can_open: true, created_at: created, updated_at: created, ...extra });
  const goal = (id: string, name: string, needs_attention: number): Detail => ({ ...launch, goal: { ...launch.goal, id, name }, progress: { ...launch.progress, needs_attention } });
  await mockGoals(page, [goal('g1', 'First calm goal', 0), goal('g2', 'First urgent goal', 1), goal('g3', 'Second calm goal', 0), {
    ...goal('g4', 'Second urgent goal', 2),
    requests: [row('done', 'done'), row('stopped', 'stopped'), row('todo', 'todo'), row('queued', 'queued'), row('working', 'working'), row('review', 'review'), row('failed', 'failed'), row('hidden', 'needs_you', { title: '', can_open: false })],
  }]);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await expect(page.locator('.goal-list .goal-link')).toHaveText(['First urgent goal', 'Second urgent goal', 'First calm goal', 'Second calm goal']);
  // What comes next starts at the same place in every row.
  const starts = await page.locator('.goal-next').evaluateAll((items) => items.map((item) => item.getBoundingClientRect().left));
  expect(starts).toHaveLength(4);
  expect(new Set(starts).size).toBe(1);
  await page.getByRole('link', { name: 'Second urgent goal', exact: true }).click();
  await expect(page.locator('.goal-requests .two-lines')).toHaveText(['Request failed', "Someone else's ticket", 'Request review', 'Request queued', 'Request working', 'Request todo', 'Request stopped', 'Request done']);
  await expect(page.locator('.goal-requests .status')).toHaveText(['Run failed', 'Needs you', 'Ready to review', 'Queued', 'Working', 'Todo', 'Stopped', 'Done']);
  await expect(page.locator('.goal-requests time').first()).toHaveAttribute('datetime', created);
  await expect(page.locator('.goal-requests').getByRole('link')).toHaveCount(7);
  await expect(page.locator('.goal-requests').getByRole('link', { name: 'Request working', exact: true })).toHaveAttribute('href', '#request/working');
  await expect(page.locator('.goal-requests li').filter({ hasText: "Someone else's ticket" }).getByRole('link')).toHaveCount(0);
});

for (const width of [1280, 390]) {
  test(`a long goal name wraps between words and stops after two lines at ${width}px`, async ({ page }) => {
    const name = 'Launch the spring menu in every restaurant, shop and website before the end of May';
    await mockGoals(page, [{ ...launch, goal: { ...launch.goal, name }, requests: [{ ...launch.requests[0], title: name }] }]);
    await page.setViewportSize({ width, height: 844 });
    await signIn(page, 'submitter');
    await openGoals(page);
    const card = page.locator('.goal-card');
    const link = card.getByRole('link', { name, exact: true });
    await expect(link).toHaveAttribute('title', name);
    const text = link.locator('.two-lines');
    expect(await text.evaluate((el) => el.clientHeight / parseFloat(getComputedStyle(el).lineHeight))).toBeLessThan(2.1);
    // No line ends inside a word.
    expect(await text.evaluate((el) => {
      const node = el.firstChild!;
      const words = [...node.textContent!.matchAll(/\S+/g)];
      return words.filter((word) => {
        const range = document.createRange();
        range.setStart(node, word.index);
        range.setEnd(node, word.index + word[0].length);
        return range.getClientRects().length > 1;
      }).map((word) => word[0]);
    })).toEqual([]);
    await expect(card.getByText('fixture', { exact: true })).toBeInViewport({ ratio: 1 });
    await expect(card.locator('.goal-next')).toBeInViewport({ ratio: 1 });
  });
}

test('a teammate reads the goal without edit controls and sees their own request in progress', async ({ page }) => {
  await mockGoals(page, [readOnly(launch)]);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit goal' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Delete goal' })).toHaveCount(0);
  await expect(page.getByText('Order the new badges')).toBeVisible();
  await expect(page.locator('.goal-requests li').filter({ hasText: 'Order the new badges' }).locator('.status')).toHaveText('Working');
  await shot(page, 'goal-teammate-desktop');
});

test('the goal page fits a 390px phone without horizontal scrolling', async ({ page }) => {
  await mockGoals(page, [launch]);
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page, 'submitter');
  await openGoals(page);
  // Links that stand on their own line are tall enough to tap with a thumb.
  expect((await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Edit goal' })).toBeVisible();
  const targets = page.getByRole('link', { name: /^(All goals|Check the prices)$/ });
  await expect(targets).toHaveCount(3);
  for (const target of await targets.all()) expect((await target.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  await shot(page, 'goal-creator-phone', true);
});

test('on a phone the goal title wraps instead of cutting off, and Delete goal in the ··· menu asks first', async ({ page }) => {
  const writes = await mockGoals(page, [launch]);
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  const title = page.getByRole('heading', { name: 'Launch the spring menu', exact: true });
  await expect(title).toBeVisible();
  expect(await title.evaluate((el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true);
  const more = page.getByRole('button', { name: 'More goal actions' });
  await more.click();
  await page.getByRole('button', { name: 'Delete goal', exact: true }).click();
  const confirm = page.getByRole('alertdialog', { name: 'Delete this goal?' }).or(page.getByRole('dialog', { name: 'Delete this goal?' }));
  await expect(confirm).toBeVisible();
  await expect.poll(() => confirm.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  await page.keyboard.press('Escape');
  await expect(confirm).toHaveCount(0);
  await expect(title).toBeVisible();
  expect(writes.filter((write) => write.method === 'DELETE')).toHaveLength(0);
  await more.click();
  await page.getByRole('button', { name: 'Delete goal', exact: true }).click();
  await confirm.getByRole('button', { name: 'Delete goal', exact: true }).click();
  await expect.poll(() => writes.filter((write) => write.method === 'DELETE').length).toBe(1);
});

test('an empty goals list invites a first goal, and creating one opens it', async ({ page }) => {
  const writes = await mockGoals(page, []);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await expect(page.getByText('No goals yet.')).toBeVisible();
  await expect(page.locator('.goals-page').getByRole('button', { name: 'New goal', exact: true })).toHaveCount(1);
  const filter = page.getByRole('button', { name: 'Filter goals' });
  await filter.press('Enter');
  await page.keyboard.press('Tab');
  await expect(page.getByLabel('Project', { exact: true })).toBeFocused();
  await page.getByLabel('Show closed goals').check();
  await page.keyboard.press('Escape');
  await expect(filter).toBeFocused();
  await filter.click();
  await expect(page.getByLabel('Show closed goals')).toBeChecked();
  await page.getByRole('heading', { name: 'Goals', exact: true }).click();
  await expect(page.getByLabel('Show closed goals')).toBeHidden();
  await shot(page, 'goals-empty-desktop');
  await page.getByRole('button', { name: 'New goal', exact: true }).first().click();
  await expect(page.getByRole('form', { name: 'New goal' })).toBeVisible();
  await shot(page, 'goal-new-form-desktop');
  await expect(page.getByLabel('Goal name', { exact: true })).toHaveAccessibleDescription(/Everyone on this project can see this\./);
  await expect(page.getByText('Everyone on this project can see this.')).toBeHidden();
  await page.getByRole('button', { name: 'Goal example' }).click();
  await expect(page.getByText('Everyone on this project can see this.')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('heading', { name: 'New goal' })).toBeVisible();
  await page.getByLabel('Goal name', { exact: true }).fill('Spring menu');
  await page.getByLabel('What does done look like? (optional)').fill('Get the menu live.');
  await page.getByRole('button', { name: 'Create goal', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Spring menu', exact: true })).toBeVisible();
  expect(writes).toEqual([{ method: 'POST', path: '', body: { project: 'fixture', name: 'Spring menu', description: 'Get the menu live.', owner: 'e2e-submitter', due_date: null } }]);
});

// draftFlow queues a draft that picks the Goal, then checks the request page shows the Goal and its owner control.
async function draftFlow(page: Page, width: number, height: number, suffix: string) {
  await mockGoals(page, [launch]);
  let attached: Record<string, unknown> | null = null;
  await page.route('**/ui/api/v1/threads/*/goal', async (route: Route) => {
    attached = JSON.parse(route.request().postData() || '{}');
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5] ?? '');
    return route.fulfill({ json: { thread_id: id, goal: { id: 'goal_launch', name: 'Launch the spring menu' } } });
  });
  // The request detail carries the Goal the server reports for it.
  await page.route('**/ui/api/v1/threads/*', async (route: Route) => {
    if (route.request().method() !== 'GET' || route.request().url().endsWith('/events')) return route.fallback();
    const response = await route.fetch();
    const body = await response.json();
    return route.fulfill({ response, json: { ...body, goal: { id: 'goal_launch', name: 'Launch the spring menu' } } });
  });
  await page.setViewportSize({ width, height });
  await signIn(page, 'submitter');
  await page.getByRole('button', { name: 'New ticket' }).click();
  const picker = page.getByLabel('Goal', { exact: true });
  await expect(picker).toBeVisible();
  await picker.click();
  await expect(page.getByRole('option', { name: 'Launch the spring menu' })).toHaveCount(1);
  await page.getByRole('option', { name: 'Launch the spring menu' }).click();
  await page.getByLabel('Ticket title', { exact: true }).fill('Update the spring menu page.');
  await picker.scrollIntoViewIfNeeded();
  await shot(page, `new-request-goal-${suffix}`);
  await page.getByRole('button', { name: 'Save draft', exact: true }).click();
  await reopen(page);
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => attached).toEqual({ goal_id: 'goal_launch' });
  const control = page.getByRole('form', { name: 'Ticket goal' });
  await expect(page.getByRole('button', { name: 'Change goal: Launch the spring menu' })).toBeVisible();
  await expect(control).toBeHidden();
  await page.getByRole('button', { name: 'Change goal: Launch the spring menu' }).click();
  await expect(page.getByRole('link', { name: 'Open Launch the spring menu' })).toBeVisible();
  await expect(control.getByLabel('Change goal', { exact: true })).toBeVisible();
  await expect(control.getByRole('button', { name: 'Save goal', exact: true })).toBeDisabled();
  await expect(control.getByText('Pick a different goal to turn on Save.')).toBeVisible();
  await control.scrollIntoViewIfNeeded();
  await shot(page, `request-goal-${suffix}`);
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

test('the new-request form attaches the chosen goal and the request page shows it', async ({ page }) => {
  await draftFlow(page, 1280, 900, 'desktop');
});

test('the new-request and request pages work at 390px', async ({ page }) => {
  await draftFlow(page, 390, 844, 'phone');
});

test('the goal list and the new goal form fit a 390px phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockGoals(page, [launch]);
  await signIn(page, 'submitter');
  await openGoals(page);
  await expect(page.getByRole('link', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await shot(page, 'goals-list-phone');
  await page.getByRole('button', { name: 'New goal', exact: true }).click();
  await expect(page.getByRole('form', { name: 'New goal' })).toBeVisible();
  await shot(page, 'goal-new-form-phone');
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(overflow).toBeLessThanOrEqual(0);
});

test('the empty goal list fits a 390px phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockGoals(page, []);
  await signIn(page, 'submitter');
  await openGoals(page);
  await expect(page.getByText('No goals yet.')).toBeVisible();
  await page.getByRole('button', { name: 'About goals' }).click();
  const hint = page.locator('#goal-definition');
  await expect(hint).toBeInViewport({ ratio: 1 });
  await expect(hint).toContainText('A goal groups related tickets');
  await page.keyboard.press('Escape');
  await expect(hint).toBeHidden();
  await shot(page, 'goals-empty-phone');
});

test('a teammate goal page at 390px has no edit controls', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockGoals(page, [readOnly(launch)]);
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit goal' })).toHaveCount(0);
  await expect(page.locator('.goal-requests li').filter({ hasText: 'Order the new badges' }).locator('.status')).toHaveText('Working');
  await shot(page, 'goal-teammate-phone', true);
});

test('a failed goal attach keeps the request and says so', async ({ page }) => {
  await mockGoals(page, [launch]);
  await page.route('**/ui/api/v1/threads/*/goal', (route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'boom' } } }));
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await page.getByRole('button', { name: 'New ticket' }).click();
  const picker = page.getByLabel('Goal', { exact: true });
  await expect(picker).toBeVisible();
  await picker.click();
  await page.getByRole('option', { name: 'Launch the spring menu' }).click();
  await page.getByLabel('Ticket title', { exact: true }).fill('Update the spring menu page.');
  await page.getByRole('button', { name: 'Save draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.getByText('Your ticket was sent, but it could not be added to the goal. Try again from the ticket page.')).toBeVisible();
  await expect(page.getByText('Sent: Update the spring menu page.')).toHaveCount(0);
});

test('closing a goal hides it until closed goals are shown, and reopening brings it back', async ({ page }) => {
  const writes = await mockGoals(page, [launch]);
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await openGoals(page);
  await page.getByRole('link', { name: 'Launch the spring menu', exact: true }).click();
  await page.getByRole('button', { name: 'Close goal', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Reopen goal', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'All goals', exact: true }).click();
  await expect(page.getByText('No open goals.')).toBeVisible();
  await page.getByRole('button', { name: 'Filter goals' }).click();
  await page.getByLabel('Show closed goals').check();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('link', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  expect(writes).toEqual([{ method: 'PUT', path: '/goal_launch', body: { closed: true } }]);
});

test('a failed goals page says so, and Try again loads the goals', async ({ page }) => {
  await mockGoals(page, [launch]);
  let failing = false;
  await page.route((url) => url.pathname.endsWith('/ui/api/v1/goals') && !url.searchParams.has('project'), (route) => (failing && route.request().method() === 'GET'
    ? route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'boom' } } })
    : route.fallback()));
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  failing = true;
  await openGoals(page);
  const notice = page.locator('[data-message="error"]').filter({ hasText: 'Factory could not load your goals.' });
  await expect(notice).toBeVisible();
  failing = false;
  await notice.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('link', { name: 'Launch the spring menu', exact: true })).toBeVisible();
  await expect(notice).toHaveCount(0);
});

// A failed goals load leaves the request composer with no goal picker, so it keeps its height and
// "no goal" stays the default. The request goal control on a request page still shows a note.
test('a failed goals load leaves the new-request form without a goal picker', async ({ page }) => {
  await mockGoals(page, [launch]);
  await page.route((url) => url.pathname.endsWith('/ui/api/v1/goals') && url.searchParams.has('project'), (route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'boom' } } }));
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await page.getByRole('button', { name: 'New ticket' }).click();
  await expect(page.getByLabel('Ticket title', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Goal', { exact: true })).toHaveCount(0);
  await expect(page.getByText('Factory could not load the goals for this project.')).toHaveCount(0);
});

test('a failed goal picker on a request says so, and Try again loads the goals', async ({ page }) => {
  await mockGoals(page, [launch]);
  let failing = false;
  await page.route((url) => url.pathname.endsWith('/ui/api/v1/goals') && url.searchParams.has('project'), (route) => (failing && route.request().method() === 'GET'
    ? route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'boom' } } })
    : route.fallback()));
  await page.setViewportSize({ width: 1280, height: 900 });
  await signIn(page, 'submitter');
  await page.getByRole('button', { name: 'New ticket' }).click();
  await expect(page.getByLabel('Ticket title', { exact: true })).toBeVisible();
  failing = true;
  await page.getByLabel('Ticket title', { exact: true }).fill('Update the spring menu page.');
  await page.getByRole('button', { name: 'Save draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  const control = page.getByRole('form', { name: 'Ticket goal' });
  await page.getByRole('button', { name: 'Add ticket fields' }).click();
  await page.getByRole('button', { name: 'Goal', exact: true }).click();
  await expect(control.locator('[data-message="note"]').filter({ hasText: 'Factory could not load the goals for this project.' })).toBeVisible();
  failing = false;
  await control.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(nativeField(control.getByLabel('Change goal', { exact: true })).locator('option', { hasText: 'Launch the spring menu' })).toHaveCount(1);
  await expect(control.locator('[data-message="note"]').filter({ hasText: 'Factory could not load' })).toHaveCount(0);
});
