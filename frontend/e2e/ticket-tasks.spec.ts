import { type Page, type Route } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openReview, review, result } from './review-mock.js';

const path = '**/ui/api/v1/threads/*/tasks**';
const by = { id: 'scout', kind: 'agent', name: 'Scout' };
const first = { id: 'a', text: 'Find hotels', state: 'ready', agent: 'Scout', waits_for: [], open_waits: [], revision: 1, added_by: by };
const second = { ...first, id: 'b', text: 'Find restaurants', agent: 'Guide' };
const button = (page: Page, name: string) => review(page).getByRole('button', { name, exact: true });
const ticket = { title: 'Plan a weekend away', task: 'Two nights near the centre, 14–16 May.', status: 'todo' };
async function open(page: Page, read: (route: Route) => Promise<void>, fields = {}) {
  await page.route(path, read);
  await openReview(page, { thread: { ...ticket, ...fields }, jobs: [] });
}

test('Stop pauses an active agent; Start again uses the list, not a direct run', async ({ page }) => {
  let state = 'running';
  const actions: string[] = [];
  await open(page, route => {
    if (route.request().method() === 'POST') {
      const action = route.request().url().split('/').at(-1)!;
      actions.push(action);
      state = action === 'stop' ? 'canceled' : 'queued';
    }
    return route.fulfill({ json: { tasks: [{ ...first, runs: [{ state, job_id: 'one', wait_reason: 'needs_task_worker' }] }] } });
  });
  await button(page, 'Stop').click();
  await button(page, 'Start again').click();
  await expect(review(page)).toContainText('Waiting for a Worker that supports tasks.');
  expect(actions).toEqual(['stop', 'start']);
});

test('changing order keeps the wait rule, and editing uses the shown revision', async ({ page }) => {
  const writes: unknown[] = [];
  let tasks = [first, second];
  await open(page, route => {
    const req = route.request();
    if (req.method() === 'PATCH') {
      writes.push([req.headers()['if-match'], req.postDataJSON()]);
      tasks = writes.length === 1 ? [second, first] : [second, { ...first, text: 'Find inns', revision: 2 }];
    }
    return route.fulfill({ json: { tasks } });
  });
  const options = button(page, 'Options for Find hotels');
  await options.press('Alt+ArrowDown');
  await expect(review(page).locator('.task-row')).toContainText([second.text, first.text]);
  await options.click();
  await page.getByRole('button', { name: 'Edit task', exact: true }).click();
  await expect(button(page, 'Who')).toContainText('Unavailable');
  await expect(button(page, 'Save')).toBeDisabled();
  await button(page, 'Who').click();
  await page.locator('.task-menu').getByRole('button', { name: 'No one' }).click();
  await page.getByPlaceholder('Task', { exact: true }).fill('Find inns');
  await button(page, 'Save').click();
  await expect(button(page, 'Options for Find inns')).toBeVisible();
  expect(writes).toEqual([['"1"', { below: 'b' }], ['"1"', { text: 'Find inns', person: '' }]]);
});

test('a move shows the new waits before the server answers', async ({ page }) => {
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  const row = (id: string, text: string, waits: string[], more = {}) => ({ ...first, agent: undefined, id, text, waits_for: waits, open_waits: waits, state: waits.length ? 'waiting' : 'ready', ...more });
  const third = row('c', 'Choose', ['a', 'b']);
  let tasks = [row('a', 'Find hotels', []), row('b', 'Find restaurants', ['a']), third];
  await open(page, async route => {
    if (route.request().method() === 'PATCH') {
      await wait;
      tasks = [row('c', 'Choose', []), row('a', 'Find hotels', ['c']), row('b', 'Find restaurants', ['c', 'a'])];
    }
    return route.fulfill({ json: { tasks } });
  });
  const groups = review(page).locator('.task-group');
  const before = ['Now', 'After Find hotels', 'After both'];
  const after = ['Now', 'After Choose', 'After both'];
  await expect(groups).toHaveText(before);
  await review(page).locator('.task-row').last().dragTo(review(page).locator('.task-row').first(), { targetPosition: { x: 60, y: 5 } });
  await expect(groups).toHaveText(after);
  await expect(review(page).locator('.task-row').first()).toContainText('Choose');
  release();
  await expect(groups).toHaveText(after);
  await button(page, 'Options for Choose').click();
  await button(page, 'When').click();
  await expect(page.getByRole('button', { name: 'No wait', exact: true }).locator('svg')).toBeVisible();
});

test('your own face in the list has your initials', async ({ page }) => {
  for (const path of ['**/ui/session', '**/ui/login']) await page.route(path, async route => {
    const response = await route.fetch(), body = await response.json();
    await route.fulfill({ response, json: body.principal_id ? { ...body, principal_id: 'alice' } : body });
  });
  await open(page, route => route.fulfill({ json: { tasks: [{ ...first, agent: undefined, person: { id: 'alice', name: 'Alice Chen', kind: 'person' } }] } }));
  await expect(review(page).locator('.task-row')).toContainText('You');
  await expect(review(page).locator('.task-row [data-face]')).toHaveText('AC');
});

test('Build and Check are read-only tasks; step controls remain', async ({ page }) => {
  const step = { job_id: 'run-1', kind: 'build', round: 1, builder: 'Scout', checker: 'Guide', agent: 'Scout', state: 'running' };
  await open(page, route => route.fulfill({ json: { tasks: [{ ...first, text: 'Build', state: 'running' }, { ...second, text: 'Check', state: 'waiting', open_waits: ['a'] }] } }), { steps: [step], step_turn: 'agent', status: 'in_progress' });
  const list = review(page).getByRole('region', { name: 'Tasks' });
  await expect(list).toContainText('After Build');
  await expect(list.getByRole('button')).toHaveCount(0);
  await expect(review(page).getByRole('list', { name: 'Ticket steps' })).toBeVisible();
});

test('older server leaves the original ticket intact', async ({ page }) => {
  await open(page, route => route.fulfill({ status: 404 }));
  await expect(button(page, 'Complete')).toBeVisible();
  await expect(button(page, 'Add a task')).toHaveCount(0);
});

test('a failed read can be retried without reloading', async ({ page }) => {
  let failed = true;
  await open(page, route => failed ? route.fulfill({ status: 500 }) : route.fulfill({ json: { tasks: [] } }));
  await expect(button(page, 'Reload tasks')).toBeVisible();
  await expect(button(page, 'Complete')).toBeVisible();
  failed = false;
  await button(page, 'Reload tasks').click();
  await expect(button(page, 'Add a task')).toBeVisible();
});

for (const message of ['Agent tasks need PostgreSQL.', 'Choose an available agent.', 'Choose an active person.', 'Sign in again.']) {
  test(`an add rolls back: ${message}`, async ({ page }) => {
    await open(page, route => route.request().method() === 'GET' ? route.fulfill({ json: { tasks: [] } }) :
      route.fulfill({ status: message.startsWith('Sign') ? 401 : 409, json: { error: { code: 'refused', message } } }));
    await button(page, 'Add a task').click();
    const field = page.getByPlaceholder('Task', { exact: true });
    await field.fill('Find hotels');
    await field.press('Enter');
    await expect(review(page)).toContainText(message);
    await expect(review(page).locator('.task-row')).toHaveCount(0);
    if (!message.startsWith('Sign')) await expect(field).toHaveValue('Find hotels');
  });
}

for (const removed of [true, false]) test(`live edit keeps typed text when another browser ${removed ? 'removes' : 'changes'} the task`, async ({ page }) => {
  let tasks = [first];
  await open(page, route => route.fulfill({ json: { tasks } }));
  await button(page, 'Options for Find hotels').press('Enter');
  await expect(page.getByText(/Added by Scout/)).toBeVisible();
  await page.getByRole('button', { name: 'Edit task', exact: true }).click();
  const field = page.getByPlaceholder('Task', { exact: true });
  await field.fill('Keep this');
  tasks = removed ? [second] : [{ ...first, revision: 2, text: 'Changed' }, second];
  await expect(review(page)).toContainText(second.text, { timeout: 12000 });
  await expect(field).toHaveValue('Keep this');
  await expect(button(page, 'Save')).toBeDisabled();
  await expect(review(page)).toContainText(removed ? 'Task removed' : 'Task changed');
});

for (const action of ['Start', 'Complete task']) test(`double ${action} and lost answer reuse one key`, async ({ page }) => {
  const keys: string[] = [];
  const row = action === 'Start' ? first : { ...first, agent: undefined };
  await open(page, async route => {
    if (route.request().method() !== 'GET') {
      keys.push(route.request().headers()['idempotency-key']);
      if (keys.length === 1) return route.abort();
    }
    await route.fulfill({ json: { tasks: [row] } });
  });
  async function send() {
    if (action !== 'Start') await button(page, 'Options for Find hotels').click();
    await page.getByRole('button', { name: action, exact: true }).evaluate((el: HTMLButtonElement) => { el.click(); el.click(); });
  }
  await send();
  await expect(review(page)).toContainText('No reply');
  expect(keys).toHaveLength(1);
  await send();
  await expect.poll(() => keys.length).toBe(2);
  expect(keys[0]).toBeTruthy();
  expect(keys[1]).toBe(keys[0]);
});

for (const width of [390, 820]) test(`twelve tasks at ${width}: failure stays outside the fold in dark mode with large text`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: 'dark' });
  const done = Array.from({ length: 8 }, (_, i) => ({ ...first, state: 'done', id: String(i), text: `Plan ${i}` }));
  const tasks = [...done, { ...first, runs: [{ job_id: 'bad', state: 'failed' }] }, second,
    { ...second, id: 'long', text: 'L'.repeat(500), agent: 'N'.repeat(100) }, { ...second, id: 'last', text: 'Choose' }];
  await page.route(path, route => route.fulfill({ json: { tasks } }));
  await openReview(page, { jobs: [result({ id: 'bad', status: 'failed', failure_reason: 'Hotel site timed out.' })] });
  const list = review(page).getByRole('region', { name: 'Tasks' });
  await expect(list).toContainText('8 of 12');
  await expect(list.getByText('Plan 0', { exact: true })).not.toBeVisible();
  await expect(list.getByText('Hotel site timed out.')).toBeVisible();
  await expect(button(page, 'Try again')).toBeVisible();
  await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
  await list.getByText('8 done').press('Enter');
  await expect(list.getByText('Plan 0', { exact: true })).toBeVisible();
  expect(await list.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
});

for (const closed of [false, true]) test(`no actions for ${closed ? 'completed ticket with open tasks' : 'reader'}`, async ({ page }) => {
  await page.route(path, route => route.fulfill({ json: { tasks: [first] } }));
  await openReview(page, { readOnly: !closed, thread: closed ? { completed_at: '2026-01-01T00:00:00Z' } : ticket, jobs: [] });
  const list = review(page).getByRole('region', { name: 'Tasks' });
  await expect(list).toContainText(first.text);
  await expect(list.getByRole('button')).toHaveCount(0);
  await expect(button(page, 'Start')).toHaveCount(0);
});

test('a question names its task, which is under way', async ({ page }) => {
  await page.route(path, route => route.fulfill({ json: { tasks: [{ ...first, runs: [{ state: 'needs_answer', job_id: 'run-1' }] }, second] } }));
  await openReview(page, { thread: { ...ticket, status: 'needs_answer' }, jobs: [result({ reply: '', awaiting_answer: { question: 'Which district?' } })] });
  const list = review(page).getByRole('region', { name: 'Tasks' });
  await expect(list.locator('.task-group').first()).toHaveText('Now');
  await expect(list.locator('.task-row').first()).toContainText('Question');
  await expect(review(page).getByText('Scout · Find hotels', { exact: true })).toBeVisible();
  await expect(review(page).getByPlaceholder('Your answer')).toBeVisible();
});

test('the options button closes its menu, and a form stays when the ticket is given away', async ({ page }) => {
  await page.route(path, route => route.fulfill({ json: { tasks: [first, second] } }));
  const mock = await openReview(page, { thread: ticket, jobs: [] });
  const options = button(page, 'Options for Find hotels');
  await options.click();
  await expect(button(page, 'Edit task')).toBeVisible();
  await options.click();
  await expect(button(page, 'Edit task')).toHaveCount(0);
  await options.click();
  await button(page, 'Edit task').click();
  await page.keyboard.press('Escape');
  await expect(options).toBeFocused();
  await options.click();
  await button(page, 'Edit task').click();
  await page.getByPlaceholder('Task', { exact: true }).fill('Find quiet hotels');
  await options.click();
  await page.getByText('When', { exact: true }).click();
  await page.keyboard.press('Escape');
  await expect(button(page, 'No wait')).toHaveCount(0);
  await expect(page.getByPlaceholder('Task', { exact: true })).toHaveValue('Find quiet hotels');
  await page.keyboard.press('Escape');
  await expect(options).toBeFocused();
  await button(page, 'Add a task').click();
  await button(page, 'Cancel').click();
  await expect(button(page, 'Add a task')).toBeFocused();
  await button(page, 'Add a task').click();
  const field = page.getByPlaceholder('Task', { exact: true });
  await field.fill('Keep this');
  mock.readOnly = true;
  mock.thread = { ...mock.thread, mine: false, title: 'Given away' };
  await expect(review(page)).toContainText('Given away', { timeout: 12000 });
  await expect(review(page)).toContainText('You can no longer change these tasks.');
  await expect(field).toHaveValue('Keep this');
  await expect(button(page, 'Add')).toBeDisabled();
});

test('a late answer to an add leaves the next form alone', async ({ page }) => {
  let answer = () => {};
  let saved = false;
  const waiting = new Promise<void>(done => { answer = done; });
  await open(page, async route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { tasks: saved ? [first, second] : [first] } });
    await waiting;
    saved = true;
    return route.fulfill({ status: 201, json: { tasks: [first, second] } });
  });
  await button(page, 'Add a task').click();
  const field = page.getByPlaceholder('Task', { exact: true });
  await field.fill('Find restaurants');
  await field.press('Enter');
  await expect(field).toBeDisabled();
  await page.keyboard.press('Escape');
  await expect(field).toHaveCount(0);
  answer();
  await button(page, 'Add a task').click();
  await field.fill('Keep this');
  await expect(review(page).locator('.task-row')).toHaveCount(2);
  await expect(field).toHaveValue('Keep this');
});

for (const outcome of ['lost', 'refused']) test(`a ${outcome} add gives its words back after the form was ${outcome === 'lost' ? 'closed' : 'left for another task'}`, async ({ page }) => {
  let answer = () => {};
  let saved = false;
  const waiting = new Promise<void>(done => { answer = done; });
  const sent: [string, unknown][] = [];
  await open(page, async route => {
    const request = route.request();
    if (request.method() === 'GET') return route.fulfill({ json: { tasks: saved ? [first, second] : [first] } });
    sent.push([request.headers()['idempotency-key'], request.postDataJSON()]);
    if (sent.length > 1) { saved = true; return route.fulfill({ status: 201, json: { tasks: [first, second] } }); }
    await waiting;
    // The server saved the task, but the page never hears it.
    saved = outcome === 'lost';
    return saved ? route.abort() : route.fulfill({ status: 503, json: { error: { message: 'Try later.' } } });
  });
  await button(page, 'Add a task').click();
  const field = page.getByPlaceholder('Task', { exact: true });
  await field.fill('Find restaurants');
  await field.press('Enter');
  await expect(field).toBeDisabled();
  await expect(button(page, 'Who')).toBeDisabled();
  await expect(button(page, 'When')).toBeDisabled();
  if (outcome === 'lost') {
    await page.keyboard.press('Escape');
    await expect(field).toHaveCount(0);
  }
  const comment = page.getByPlaceholder('Add a comment', { exact: true });
  await comment.focus();
  answer();
  await expect(review(page).locator('.ticket-tasks [data-message="error"]')).toBeVisible();
  await expect(review(page).locator('.task-row')).toHaveCount(saved ? 2 : 1);
  await expect(comment).toBeFocused();
  // Another task in between does not replace the words.
  await button(page, 'Options for Find hotels').click();
  await button(page, 'Edit task').click();
  await expect(field).toHaveValue('Find hotels');
  await button(page, 'Cancel').click();
  await button(page, 'Add a task').click();
  await expect(field).toHaveValue('Find restaurants');
  await field.press('Enter');
  await expect(field).toHaveCount(0);
  expect(sent).toHaveLength(2);
  expect(sent[1]).toEqual(sent[0]);
  await button(page, 'Add a task').click();
  await expect(field).toHaveValue('');
});

test('words typed for a new task wait while another task is opened, and Cancel drops them', async ({ page }) => {
  await open(page, route => route.fulfill({ json: { tasks: [first, second] } }));
  await button(page, 'Add a task').click();
  const field = page.getByPlaceholder('Task', { exact: true });
  await field.fill('Keep this');
  await button(page, 'Options for Find hotels').click();
  await button(page, 'Edit task').click();
  await expect(field).toHaveValue('Find hotels');
  await button(page, 'Cancel').click();
  await button(page, 'Add a task').click();
  await expect(field).toHaveValue('Keep this');
  await button(page, 'Cancel').click();
  await button(page, 'Add a task').click();
  await expect(field).toHaveValue('');
});

test('pasted line breaks become spaces in a task', async ({ page }) => {
  await open(page, route => route.fulfill({ json: { tasks: [first] } }));
  await button(page, 'Add a task').click();
  const field = review(page).getByPlaceholder('Task', { exact: true });
  await field.fill('Book\vthe\u2028train');
  await expect(field).toHaveValue('Book the train');
});

test('drag with reduced motion: Escape cancels, a pending move blocks another and a refusal restores order', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const writes: unknown[] = [];
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await open(page, async route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { tasks: [first, second] } });
    writes.push(route.request().postDataJSON());
    await wait;
    await route.fulfill({ status: 409, json: { error: { code: 'refused', message: 'Task changed.' } } });
  });
  const rows = review(page).locator('.task-row');
  await expect(rows).toHaveCount(2);
  await rows.first().hover();
  await page.mouse.down();
  await rows.last().hover();
  await expect(page.locator('.task-lift')).toBeVisible();
  await page.keyboard.press('Escape');
  await page.mouse.up();
  await expect(rows.first()).toContainText(first.text);
  expect(writes).toEqual([]);
  const move = () => rows.first().dragTo(rows.last(), { targetPosition: { x: 60, y: 25 } });
  await move();
  await expect(rows.first()).toContainText(second.text);
  await move();
  expect(writes).toEqual([{ below: 'b' }]);
  release();
  await expect(review(page)).toContainText('Task changed.');
  await expect(rows.first()).toContainText(first.text);
});

test('drag cancels if the list changes live', async ({ page }) => {
  let tasks = [first, second];
  const calls: string[] = [];
  await open(page, route => {
    calls.push(route.request().method());
    return route.fulfill({ json: { tasks } });
  });
  const rows = review(page).locator('.task-row');
  await rows.last().hover();
  await page.mouse.down();
  await rows.first().hover();
  await expect(page.locator('.task-lift')).toBeVisible();
  tasks = [second];
  await expect(rows).toHaveCount(1, { timeout: 12000 });
  await expect(page.locator('.task-lift')).toHaveCount(0);
  await page.mouse.up();
  expect(new Set(calls)).toEqual(new Set(['GET']));
});

test.describe('touch tasks', () => {
  test.use({ hasTouch: true, isMobile: true });
  for (const width of [390, 820]) test('drag near edge scrolls after a hold but not during an ordinary swipe at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const tasks = Array.from({ length: 30 }, (_, i) => ({ ...first, text: 'Search ' + i, id: String(i) }));
    let moved = '';
    await open(page, route => {
      if (route.request().method() === 'PATCH') moved = route.request().postDataJSON().below;
      return route.fulfill({ json: { tasks } });
    });
    const row = review(page).locator('.task-row').nth(4);
    await row.scrollIntoViewIfNeeded();
    const client = await page.context().newCDPSession(page);
    const box = (await row.boundingBox())!;
    const touch = (type: 'touchStart' | 'touchEnd' | 'touchMove', y = box.y + 20) => client.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: box.x + 55, y }] });
    await touch('touchStart');
    await touch('touchMove', box.y - 30);
    await touch('touchEnd');
    await expect.poll(async () => (await row.boundingBox())!.y).toBeLessThan(box.y);
    expect(moved).toBe('');
    await row.evaluate(el => el.scrollIntoView({ block: 'center' }));
    await row.scrollIntoViewIfNeeded();
    const before = (await row.boundingBox())!;
    await touch('touchStart', before.y + 18);
    await page.waitForTimeout(560);
    await touch('touchMove', 815);
    await expect(page.locator('.task-lift')).toBeVisible();
    await expect.poll(async () => (await row.boundingBox())!.y).toBeLessThan(before.y - 100);
    await touch('touchMove', 600);
    await touch('touchEnd');
    await expect.poll(() => Number(moved)).toBeGreaterThan(5);
  });
});

test('drag cannot lift a running task on an issue', async ({ page }) => {
  await open(page, route => route.fulfill({ json: { tasks: [{ ...first, runs: [{ job_id: 'job', state: 'running' }] }, second] } }),
    { github_number: 23, github_issue: { title: 'Travel', body: '- [ ] Find a hotel', state: 'open', number: 23, version: 'one', url: 'https://github.com/example/project/issues/23' } });
  const rows = review(page).locator('.task-row');
  await rows.first().hover();
  await page.mouse.down();
  await rows.last().hover();
  await expect(page.locator('.task-lift')).toHaveCount(0);
  await page.mouse.up();
});
