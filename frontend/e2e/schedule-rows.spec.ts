import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Schedule rows and their Edit sheet, against a small in-memory schedule store served by mocked calls.
type Row = { assignee?: { kind: string; agent?: string; owner?: string }; needs_assignee?: boolean; id: string; status: string; cron: string; revision: number; repository: string; task: string; owner?: string; pause_reason?: string; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string }; open_thread_id?: string };
type Run = { occurrence_at: string; status: string; state?: string; job_id?: string; thread_id?: string; waiting?: string };

const row = (id: string, change: Partial<Row> = {}): Row => ({ id, status: 'active', cron: '0 9 * * *', revision: 1, repository: 'fixture', task: `Task of ${id}`, ...change });

async function openRows(page: Page, rows: Row[], runs: Record<string, Run[]> = {}, failReads = false) {
  const store = new Map(rows.map((item) => [item.id, item]));
  const state = { store, failReads, saves: [] as { ifMatch: string; body: Record<string, string> }[] };
  await page.route('**/ui/api/v1/schedules', (route) => route.fulfill({ json: { schedules: [...store.values()].map((item) => ({ ...item, task: undefined, repository: undefined, owner: undefined })) } }));
  await page.route('**/ui/api/v1/schedules/*', (route) => {
    const request = route.request();
    const item = store.get(new URL(request.url()).pathname.split('/').pop()!)!;
    if (request.method() === 'GET') {
      if (state.failReads) return route.fulfill({ status: 500, json: { error: { message: 'Failed.' } } });
      return route.fulfill({ headers: { ETag: `"${item.revision}"` }, json: item });
    }
    const body = request.postDataJSON() as Record<string, string>;
    const ifMatch = request.headers()['if-match'];
    state.saves.push({ ifMatch, body });
    if (ifMatch !== `"${item.revision}"`) return route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'Schedule was changed.' } } });
    const status = { pause: 'paused', resume: 'active' }[body.action];
    Object.assign(item, status ? { status } : { cron: body.cron, repository: body.repository, task: body.task, assignee: body.assignee ?? item.assignee }, { revision: item.revision + 1 });
    return route.fulfill({ json: item });
  });
  await page.route('**/ui/api/v1/schedules/*/runs?*', (route) => route.fulfill({ json: { runs: runs[new URL(route.request().url()).pathname.split('/').at(-2)!] ?? [] } }));
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  // about:blank first makes this a new page load; see reopen in fixture.ts.
  await page.goto('about:blank');
  await page.goto(`${fixture.url}/ui#operations`);
  await expect(page.locator('.schedules-panel .schedule-row').first()).toBeVisible();
  return state;
}

// textContrast is a text's contrast against the first solid colour behind it.
function textContrast(element: Element) {
  const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
  const read = (colour: string) => { canvas.clearRect(0, 0, 1, 1); canvas.fillStyle = colour; canvas.fillRect(0, 0, 1, 1); return [...canvas.getImageData(0, 0, 1, 1).data]; };
  const light = (rgb: number[]) => rgb.slice(0, 3).map((part) => part / 255).map((part) => part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4).reduce((sum, part, index) => sum + part * [0.2126, 0.7152, 0.0722][index], 0);
  let behind: Element | null = element;
  while (behind && read(getComputedStyle(behind).backgroundColor)[3] !== 255) behind = behind.parentElement;
  const [high, low] = [light(read(getComputedStyle(element).color)), light(read(getComputedStyle(behind!).backgroundColor))].sort((a, b) => b - a);
  return (high + 0.05) / (low + 0.05);
}

const listed = (page: Page, id: string) => page.locator('.schedule-row').filter({ has: page.locator(`.schedule-id[title="${id}"]`) });

async function openEdit(page: Page, id: string) {
  await listed(page, id).getByRole('button', { name: /^More for / }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
  await expect(sheet).toBeVisible();
  return sheet;
}

// stopClock leaves only the test's own clicks to read the lists. Stopping the clock sets off one last timed round, which starts
// with the session; without an answer that round cannot read a list later, in the middle of the test.
async function stopClock(page: Page) {
  await page.route('**/ui/session', () => {});
  await page.clock.pauseAt(new Date(Date.now() + 60_000));
}

test('a request that could not be read is read again by Refresh and by Try again', async ({ page }) => {
  // The page also reads its lists on a timer; a stopped clock leaves only the clicks below to retry.
  await page.clock.install();
  const state = await openRows(page, [row('one'), row('two')], {}, true);
  await expect(listed(page, 'one').locator('h3')).toHaveText('Schedule');
  await stopClock(page);

  await listed(page, 'one').locator('.schedule-open').click();
  const retry = listed(page, 'one').getByRole('button', { name: 'Try again', exact: true });
  await expect(listed(page, 'one')).toContainText('Factory could not load this schedule.');
  state.failReads = false;
  await retry.click();
  await expect(listed(page, 'one').locator('h3')).toHaveText('Task of one');
  await expect(retry).toHaveCount(0);
  await expect(listed(page, 'one').locator('.schedule-open')).toBeFocused();
  await expect(listed(page, 'two').locator('h3')).toHaveText('Schedule');

  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(listed(page, 'two').locator('h3')).toHaveText('Task of two');
});

test('a failed run list can be retried without losing the schedule', async ({ page }) => {
  await openRows(page, [row('one')], { one: [{ occurrence_at: '2026-01-15T09:00:00Z', status: 'succeeded', job_id: 'run-1' }] });
  const item = listed(page, 'one');
  await expect(item.locator('.schedule-mark')).toHaveAccessibleName('Last run done');
  await item.locator('.schedule-open').click();
  let fail = true;
  await page.route('**/ui/api/v1/schedules/one/runs?*', (route) => fail ? route.fulfill({ status: 500, json: {} }) : route.fallback());
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(item).toContainText('Factory could not load the runs.');
  await expect(item.getByRole('link', { name: /^Open run from/ })).toBeVisible();
  fail = false;
  await item.getByRole('button', { name: 'Try again' }).click();
  await expect(item.locator('.schedule-open')).toBeFocused();
  await expect(item).not.toContainText('Factory could not load the runs.');
});

test('the switch pauses and resumes without opening the schedule', async ({ page }) => {
  await openRows(page, [row('one')]);
  const toggle = listed(page, 'one').getByRole('switch');
  await toggle.click();
  await expect(toggle).not.toBeChecked();
  await toggle.press('Space');
  await expect(toggle).toBeChecked();
  await expect(listed(page, 'one').locator('.schedule-more')).toHaveCount(0);
});

test('an edit in the way of a newer version keeps the text, and saves over it only on a second yes', async ({ page }) => {
  const state = await openRows(page, [row('one')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Ticket', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { task: 'Their wording', cron: '0 * * * *', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();

  const message = sheet.locator('.schedule-conflict');
  await expect(message).toHaveText('This schedule changed while you were editing. Your changes are not saved. It now reads “Their wording”, every hour, on the hour, in fixture.');
  await expect(sheet.getByLabel('Ticket', { exact: true })).toHaveValue('My longer wording.');
  // The safe choice has the focus and says what it does; replacing is the quieter one.
  await expect(sheet.getByRole('button', { name: 'Discard my changes', exact: true })).toBeFocused();
  await expect(sheet.getByRole('button', { name: 'Cancel', exact: true })).toHaveCount(0);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    const replace = sheet.getByRole('button', { name: 'Replace newer version', exact: true });
    await expect.poll(() => replace.evaluate(textContrast)).toBeGreaterThanOrEqual(4.5);
  }
  expect(state.store.get('one')!.task).toBe('Their wording');

  // A third version arrives before the second yes, so that save is stopped as well.
  Object.assign(state.store.get('one')!, { task: 'Their newest wording', revision: 3 });
  await sheet.getByRole('button', { name: 'Replace newer version', exact: true }).click();
  await expect(message).toContainText('“Their newest wording”');
  expect(state.store.get('one')!.task).toBe('Their newest wording');

  await sheet.getByRole('button', { name: 'Replace newer version', exact: true }).click();
  await expect(sheet).toHaveCount(0);
  await expect(listed(page, 'one').locator('h3')).toHaveText('My longer wording.');
  await expect(listed(page, 'one').getByRole('button', { name: /^More for / })).toBeFocused();
  expect(state.saves.map((save) => save.ifMatch)).toEqual(['"1"', '"2"', '"3"']);
});

test('discarding after a conflict keeps the newer version and returns to the row', async ({ page }) => {
  const state = await openRows(page, [row('one')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Ticket', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { task: 'Their wording', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(sheet.locator('.schedule-conflict')).toBeVisible();
  await sheet.getByRole('button', { name: 'Discard my changes', exact: true }).click();
  await expect(sheet).toHaveCount(0);
  await expect(listed(page, 'one').locator('h3')).toHaveText('Their wording');
  await expect(listed(page, 'one').getByRole('button', { name: /^More for / })).toBeFocused();
  expect(state.saves).toHaveLength(1);
});

test('a schedule removed during an edit keeps the typed text until the sheet closes', async ({ page }) => {
  const state = await openRows(page, [row('one'), row('two')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Ticket', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { status: 'removed', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(sheet.locator('.schedule-conflict')).toHaveText('This schedule was removed while you were editing, so your changes cannot be saved.');
  await expect(page.locator('.schedules-panel > .schedule-row')).toHaveCount(2);
  await expect(sheet.getByLabel('Ticket', { exact: true })).toHaveValue('My longer wording.');
  await expect(sheet.getByRole('button', { name: /^(Save|Replace)/ })).toHaveCount(0);
  await sheet.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.locator('.schedules-panel > .schedule-row')).toHaveCount(1);
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeFocused();
});

test('beside requests to recover, the list has its own heading, which gets the focus when a schedule goes away', async ({ page }) => {
  await page.route('**/ui/api/v1/operations', (route) => route.fulfill({ json: { recovery_needed: 2, running: 0 } }));
  const state = await openRows(page, [row('one'), row('two')]);
  await expect(page.getByRole('heading', { name: 'Tickets needing recovery', exact: true })).toBeVisible();
  const list = page.getByRole('region', { name: 'All schedules', exact: true });
  await expect(list.locator('.schedule-row')).toHaveCount(2);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Ticket', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { status: 'removed', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(sheet.locator('.schedule-conflict')).toBeVisible();
  await sheet.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(list.getByRole('heading', { name: 'All schedules', exact: true })).toBeFocused();
});

test('focus returns to the row menu when Edit is cancelled, and a paused schedule is promised no next run', async ({ page }) => {
  await openRows(page, [row('one'), row('still', { status: 'paused' })]);
  let sheet = await openEdit(page, 'one');
  await expect(sheet.locator('.schedule-preview')).toContainText('Next run');
  await page.keyboard.press('Escape');
  await expect(sheet).toHaveCount(0);
  await expect(listed(page, 'one').getByRole('button', { name: /^More for / })).toBeFocused();
  sheet = await openEdit(page, 'still');
  await expect(sheet.locator('.schedule-preview')).toContainText('Paused');
  await expect(sheet).not.toContainText('Next run');
});

test('a closed row says when runs were skipped, one is waiting, or the last one failed', async ({ page }) => {
  const at = '2026-01-15T09:00:00Z';
  const run = (status: string): Run[] => [{ occurrence_at: at, status, job_id: `run-${status}` }, { occurrence_at: at, status: 'succeeded', job_id: `older-${status}` }];
  await openRows(page, [
    row('skipped', { skipped_occurrences: { count: 3, first_at: '2026-01-12T09:00:00Z', last_at: '2026-01-14T09:00:00Z' } }),
    row('waiting', { pending_occurrence_at: at }),
    row('failed'), row('running'), row('fine'), row('paused', { status: 'paused' }),
  ], { failed: run('failed'), running: run('running'), fine: run('succeeded'), paused: run('failed') });
  const facts = (id: string) => listed(page, id).locator('.schedule-facts span');
  const mark = (id: string) => listed(page, id).locator('.schedule-mark');
  await expect(facts('skipped').last()).toHaveText('Skipped 3 runs');
  // Trouble is coloured as well as said, and stays readable; waiting is not trouble.
  const colour = (id: string) => facts(id).last().evaluate((element) => getComputedStyle(element).color);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    const token = (name: string) => page.locator('.schedules-panel').evaluate((panel, value) => {
      const probe = panel.appendChild(document.createElement('i'));
      probe.style.color = `var(${value})`;
      const seen = getComputedStyle(probe).color;
      probe.remove();
      return seen;
    }, name);
    await expect.poll(() => colour('skipped')).toBe(await token('--warn'));
    await expect.poll(() => colour('paused')).toBe(await token('--bad'));
    await expect.poll(() => colour('waiting')).toBe(await token('--muted'));
    for (const id of ['skipped', 'paused', 'waiting']) expect(await facts(id).last().evaluate(textContrast)).toBeGreaterThanOrEqual(4.5);
    for (const selector of ['.schedule-open', '.schedule-project', '.day-marks i', '.schedule-when > span:last-child']) {
      expect(await listed(page, 'paused').locator(selector).first().evaluate(textContrast), selector).toBeGreaterThanOrEqual(4.5);
    }
    expect(await listed(page, 'fine').locator('.schedule-next').evaluate(textContrast)).toBeGreaterThanOrEqual(4.5);
  }
  await expect(facts('waiting').last()).toHaveText('Waiting to start');
  await expect(mark('failed')).toHaveAccessibleName('Last run failed');
  await expect(facts('failed')).toHaveText('Last run failed');
  await expect(mark('failed')).toHaveAttribute('data-tone', 'bad');
  await mark('failed').hover();
  await expect(page.getByRole('tooltip')).toHaveText('Last run failed');
  await expect(mark('running')).toHaveAccessibleName('Running now');
  await expect(mark('running')).toHaveAttribute('data-tone', 'accent');
  await expect(mark('fine')).toHaveAccessibleName('Last run done');
  await expect(mark('waiting')).toHaveAccessibleName('Active');
  await expect(mark('paused')).toHaveAccessibleName('Paused');
  // Each state has its own picture, so none is told by colour alone.
  const pictures = await Promise.all(['failed', 'running', 'fine', 'paused', 'waiting'].map((id) => mark(id).locator('svg').innerHTML()));
  expect(new Set(pictures).size).toBe(5);
  await expect(facts('paused').last()).toHaveText('Last run failed');
  // The dates are inside.
  await listed(page, 'skipped').locator('.schedule-open').click();
  await expect(listed(page, 'skipped').locator('.schedule-skipped')).toHaveText(/^Skipped .+ – .+/);
  await expect(listed(page, 'skipped').locator('.schedule-more')).not.toContainText('Skipped 3 runs');
  await listed(page, 'waiting').locator('.schedule-open').click();
  await expect(listed(page, 'waiting').locator('.schedule-more')).toContainText('Waiting to start: the run due');
});

for (const width of [1280, 390]) {
  test(`a schedule that waits for its open ticket leads there at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const at = '2026-01-15T09:00:00Z';
    const skipped_occurrences = { count: 3, first_at: at, last_at: at };
    await openRows(page, [row('held', { skipped_occurrences, open_thread_id: 'ticket-1' }), row('free', { skipped_occurrences }), row('asked'), row('closed'), row('failed', { open_thread_id: 'ticket-4' })], {
      failed: [{ occurrence_at: at, status: 'failed', state: 'failed', job_id: 'run-4', thread_id: 'ticket-4' }],
      held: [{ occurrence_at: at, status: 'succeeded', state: 'review', job_id: 'run-1', thread_id: 'ticket-1' }, { occurrence_at: at, status: 'succeeded', job_id: 'run-0' }],
      asked: [{ occurrence_at: at, status: 'succeeded', state: 'needs_you', job_id: 'run-2', thread_id: 'ticket-2' }],
      closed: [{ occurrence_at: at, status: 'failed', state: 'done', job_id: 'run-3', thread_id: 'ticket-3' }],
    });
    const mark = (id: string) => listed(page, id).locator('.schedule-mark');
    await expect(mark('held')).toHaveAccessibleName('Last run ready to review');
    await expect(mark('asked')).toHaveAccessibleName('Last run needs you');
    await expect(mark('closed')).toHaveAccessibleName('Last run done');
    await expect(listed(page, 'failed').getByRole('link', { name: 'Last run failed' })).toHaveAttribute('href', '#request/ticket-4');
    await expect(listed(page, 'free').getByText('Skipped 3 runs', { exact: true })).toBeVisible();
    await expect(listed(page, 'free').getByRole('link')).toHaveCount(0);

    // A run leads to its ticket, and one from before runs had tickets to its details.
    const timing = listed(page, 'held').locator('.schedule-when');
    const before = await timing.boundingBox();
    await listed(page, 'held').locator('.schedule-open').click();
    expect(await timing.boundingBox()).toEqual(before);
    const runs = listed(page, 'held').getByRole('listitem');
    await expect(runs.nth(0).getByRole('link', { name: /^Open ticket from / })).toHaveAttribute('href', '#request/ticket-1');
    await expect(runs.nth(0).locator('.status')).toHaveText('Ready to review');
    await expect(runs.nth(1).getByRole('link', { name: /^Open run from / })).toHaveAttribute('href', '#job-run-0');

    await expect(listed(page, 'held').locator('.schedule-next')).toHaveText('Waiting on ticket');
    const link = listed(page, 'held').getByRole('link', { name: 'Review open ticket', exact: true });
    const box = (await link.boundingBox())!;
    // The words answer a finger that lands just beside them, and never open the row instead.
    await page.mouse.click(box.x + box.width / 2, box.y - 6);
    await expect(page).toHaveURL(/#request\/ticket-1$/);
  });
}

test('a schedule Factory paused has an amber mark that says why, and the words when opened', async ({ page }) => {
  const reason = 'The owner can no longer open this project.';
  await openRows(page, [row('stopped', { status: 'paused', pause_reason: reason }), row('mine', { status: 'paused' }), row('again', { pause_reason: reason })]);
  const mark = (id: string) => listed(page, id).locator('.schedule-mark');
  await expect(mark('stopped')).toHaveAccessibleName(`Paused: ${reason}`);
  await mark('stopped').hover();
  await expect(page.getByRole('tooltip')).toHaveText(`Paused: ${reason}`);
  await expect(mark('stopped')).toHaveAttribute('data-tone', 'warn');
  await expect(mark('mine')).toHaveAccessibleName('Paused');
  expect(await mark('stopped').locator('svg').innerHTML()).not.toBe(await mark('mine').locator('svg').innerHTML());
  await expect(mark('mine')).not.toHaveAttribute('data-tone');
  await expect(mark('again')).toHaveAccessibleName('Active');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('tooltip')).toBeHidden();
  await expect(listed(page, 'stopped').getByText(reason, { exact: true })).toBeHidden();
  for (const id of ['stopped', 'mine']) await listed(page, id).locator('.schedule-open').click();
  await expect(listed(page, 'stopped').locator('.schedule-more').getByText(reason, { exact: true })).toBeVisible();
  await expect(listed(page, 'mine').locator('.schedule-more')).not.toContainText('open this project');
});

test('another person\'s schedule shows both the task and who set it up', async ({ page }) => {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'mia', name: 'Mia Chen' }] } }));
  await openRows(page, [row('theirs', { owner: 'mia', task: 'Water the plants.' }), row('stranger', { owner: 'gone' })]);
  await expect(listed(page, 'theirs').locator('h3')).toHaveText('Water the plants.');
  await expect(listed(page, 'theirs').getByText('By Mia Chen')).toBeVisible();
  await expect(listed(page, 'stranger')).toContainText('By another person');
  await listed(page, 'theirs').locator('.schedule-open').click();
  await expect(listed(page, 'theirs').locator('.schedule-task')).toHaveCount(0);
});

test('on a phone each fact stays whole and no line shows a separator at its edge', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const at = '2026-01-15T09:00:00Z';
  await openRows(page, [row('one', { needs_assignee: true, pending_occurrence_at: at, skipped_occurrences: { count: 12, first_at: at, last_at: at } })]);
  const line = listed(page, 'one').locator('.schedule-name .schedule-facts');
  await expect(line.locator('span')).toHaveCount(3);
  expect(await line.evaluate((element) => element.textContent)).toBe('Needs a new assignee · Waiting to start · Skipped 12 runs');
  const shape = await line.evaluate((element) => {
    const clip = element.getBoundingClientRect().left + parseFloat(getComputedStyle(element).clipPath.split(' ').at(-1)!);
    const pieces = [...element.querySelectorAll('bdi')].map((piece) => {
      const words = piece.querySelector('span')!;
      const mark = piece.querySelector('i')?.getBoundingClientRect();
      return { top: Math.round(piece.getBoundingClientRect().top), lines: words.getClientRects().length, hidden: !mark || mark.right <= clip + 0.5, shown: !!mark && mark.left >= clip - 0.5 };
    });
    return pieces.map((piece, index) => ({ ...piece, first: index === 0 || pieces[index - 1].top !== piece.top }));
  });
  expect(new Set(shape.map((piece) => piece.top)).size).toBeGreaterThan(1);
  for (const piece of shape) {
    expect(piece.lines).toBe(1);
    expect(piece.first ? piece.hidden : piece.shown).toBe(true);
  }
});

for (const width of [1280, 390]) {
  test(`an open row lines its run chips up with each other and keeps them inside the row at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openRows(page, [row('one')], { one: [{ occurrence_at: '2026-01-15T09:00:00Z', status: 'failed', job_id: 'run-1' }, { occurrence_at: '2026-01-14T09:00:00Z', status: 'succeeded', job_id: 'run-2' }] });
    const open = listed(page, 'one').locator('.schedule-open');
    const turn = () => open.locator('svg').evaluate((icon) => getComputedStyle(icon).transform);
    const closed = await turn();
    await open.click();
    await expect.poll(turn).not.toBe(closed);
    const right = async (selector: string) => { const box = (await listed(page, 'one').locator(selector).first().boundingBox())!; return box.x + box.width; };
    expect(Math.abs(await right('.schedule-runs li:first-child .status') - await right('.schedule-runs li:last-child .status'))).toBeLessThan(1.5);
    expect(await right('.schedule-runs li:first-child .status')).toBeLessThanOrEqual(await right('.schedule-line') + 0.5);
    const link = listed(page, 'one').locator('.schedule-run-link').first();
    await page.mouse.move(0, 0);
    await expect(link).toHaveCSS('text-decoration-line', 'none');
    const bounds = await link.evaluate((el) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return { lines: range.getClientRects().length, fits: el.scrollWidth <= el.clientWidth };
    });
    expect(bounds).toEqual({ lines: 1, fits: true });
    await link.focus();
    await page.keyboard.press('Shift+Tab');
    await page.keyboard.press('Tab');
    await expect(link).toHaveCSS('text-decoration-line', 'underline');
  });
}

test('a phone row aligns title, project and timing and keeps controls within reach', async ({ page }) => {
  await page.clock.setFixedTime(new Date(2026, 0, 15, 7));
  await page.setViewportSize({ width: 390, height: 844 });
  await openRows(page, [row('one', { task: 'Write the weekly summary' })], { one: [{ occurrence_at: '2026-01-15T09:00:00Z', status: 'failed', job_id: 'run-1' }] });
  await expect(listed(page, 'one').locator('.schedule-mark')).toHaveAccessibleName('Last run failed');
  const box = async (selector: string) => (await listed(page, 'one').locator(selector).first().boundingBox())!;
  const title = listed(page, 'one').locator('.schedule-open > span');
  await expect(title).toHaveText('Write the weekly summary');
  expect(await title.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  const [heading, when, project, menu] = [await box('.schedule-name'), await box('.schedule-when'), await box('.schedule-project'), await box('.page-more')];
  expect(when.y).toBeGreaterThanOrEqual(heading.y + heading.height - 1);
  const toggle = await box('.schedule-switch');
  const face = await box('.schedule-glance .ticket-face');
  expect(Math.abs(toggle.y + toggle.height / 2 - when.y - when.height / 2)).toBeLessThan(1);
  expect(Math.abs(project.x - when.x)).toBeLessThan(1);
  expect(Math.abs(heading.x - when.x)).toBeLessThan(1);
  expect(face.x).toBeGreaterThanOrEqual(project.x + project.width);
  expect(menu.x).toBeGreaterThanOrEqual(face.x + face.width);
  expect(Math.min(menu.width, menu.height, toggle.width, toggle.height)).toBeGreaterThanOrEqual(44);
});

test('a compact desktop row fits the title and project without wrapping or clipping', async ({ page }) => {
  await page.setViewportSize({ width: 1024, height: 800 });
  await openRows(page, [row('one', { task: 'Check the weekly stock levels', repository: 'Bakery / acme/site', cron: '0 8 * * 1' })]);
  for (const part of ['.schedule-open > span', '.schedule-project']) {
    const cell = listed(page, 'one').locator(part);
    await expect(cell).toBeVisible();
    expect(await cell.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= parseFloat(getComputedStyle(el).lineHeight))).toBe(true);
  }
});

test('a row shows a long project whole on a computer and the next date on one line on a phone', async ({ page }) => {
  // A Thursday, so the next Monday is a date and not "today" or "tomorrow".
  await page.clock.setFixedTime(new Date(2026, 0, 15, 7));
  await page.setViewportSize({ width: 1440, height: 900 });
  await openRows(page, [row('one', { cron: '0 8 * * 1', repository: 'new-kitchen-kitchen-renovation' })]);
  expect(await listed(page, 'one').locator('.schedule-project').evaluate((cell) => cell.scrollWidth <= cell.clientWidth)).toBe(true);
  await page.setViewportSize({ width: 390, height: 844 });
  const next = listed(page, 'one').locator('.schedule-next');
  await expect(next).toHaveText(/^Next: Mon/);
  expect((await next.boundingBox())!.height).toBeLessThan(28);
});

test('on a phone the skipped dates are as wide as the runs', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openRows(page, [row('one', { skipped_occurrences: { count: 3, first_at: '2026-01-12T09:00:00Z', last_at: '2026-01-14T09:00:00Z' } })], { one: [{ occurrence_at: '2026-01-15T09:00:00Z', status: 'succeeded', job_id: 'run-1' }] });
  await listed(page, 'one').locator('.schedule-open').click();
  const edge = (selector: string) => listed(page, 'one').locator(selector).first().evaluate((element) => element.getBoundingClientRect().right - parseFloat(getComputedStyle(element).paddingRight));
  expect(Math.abs(await edge('.schedule-skipped') - await edge('.schedule-runs'))).toBeLessThan(1.5);
});

test('a save answered after its sheet was closed leaves the next sheet alone', async ({ page }) => {
  const state = await openRows(page, [row('one')]);
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/schedules/one', async (route) => { if (route.request().method() === 'PATCH') await held; await route.fallback(); });
  const first = await openEdit(page, 'one');
  await first.getByLabel('Ticket', { exact: true }).fill('My first wording.');
  Object.assign(state.store.get('one')!, { task: 'Their wording', revision: 2 });
  await first.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await page.keyboard.press('Escape');
  await expect(first).toHaveCount(0);

  const second = await openEdit(page, 'one');
  await second.getByLabel('Ticket', { exact: true }).fill('My second wording.');
  release();
  await expect(page.locator('main').getByText('This schedule changed while you were editing, so your changes were not saved.')).toBeVisible();
  await expect(second.locator('.schedule-conflict')).toHaveCount(0);
  await expect(second.getByLabel('Ticket', { exact: true })).toHaveValue('My second wording.');
  await second.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(second).toHaveCount(0);
  expect(state.store.get('one')!.task).toBe('My second wording.');
});

test('a newer version that cannot be read keeps the old name and offers Try again', async ({ page }) => {
  await page.clock.install();
  const state = await openRows(page, [row('one')]);
  await expect(listed(page, 'one').locator('h3')).toHaveText('Task of one');
  await listed(page, 'one').locator('.schedule-open').click();
  await stopClock(page);
  state.failReads = true;
  Object.assign(state.store.get('one')!, { task: 'Their wording', revision: 2 });
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(listed(page, 'one')).toContainText('This schedule changed, and Factory could not load the newer schedule.');
  await expect(listed(page, 'one').locator('h3')).toHaveText('Task of one');
  state.failReads = false;
  await listed(page, 'one').getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(listed(page, 'one').locator('h3')).toHaveText('Their wording');
  await expect(listed(page, 'one').getByRole('button', { name: 'Try again', exact: true })).toHaveCount(0);
});

test('Pause works when another refresh overtakes its own, and tells a failed read from a removed schedule', async ({ page }) => {
  await page.clock.install();
  const state = await openRows(page, [row('one')]);
  await stopClock(page);
  const choose = async (name: 'Pause' | 'Resume') => {
    await listed(page, 'one').getByRole('button', { name: /^More for / }).click();
    await page.getByRole('button', { name, exact: true }).click();
  };
  let mode: 'hold' | 'fail' | 'gone' | '' = 'fail';
  let asked = () => {};
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/schedules', async (route) => {
    const now = mode;
    if (now === 'fail') return route.fulfill({ status: 500, json: { error: { message: 'Failed.' } } });
    if (now === 'gone') return route.fulfill({ json: { schedules: [] } });
    if (now === 'hold') { mode = ''; asked(); await held; }
    return route.fallback();
  });
  await choose('Pause');
  await expect(page.locator('main').getByText('Factory could not read your schedules, so nothing was done. Try again.')).toBeVisible();
  expect(state.saves).toHaveLength(0);

  // Pause waits for its own read of the list while Refresh starts and finishes a later one.
  const waiting = new Promise<void>((resolve) => { asked = resolve; });
  mode = 'hold';
  await choose('Pause');
  await waiting;
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(page.locator('.schedules-panel')).not.toContainText('Factory could not load your schedules.');
  release();
  await expect.poll(() => state.saves.map((save) => save.body.action)).toEqual(['pause']);
  await expect(listed(page, 'one').locator('.schedule-mark')).toHaveAccessibleName('Paused');
  await expect(page.locator('main').getByText('Schedule is no longer available.', { exact: false })).toHaveCount(0);

  mode = 'gone';
  await choose('Resume');
  await expect(page.locator('main').getByText('Schedule is no longer available. The list has been refreshed.')).toBeVisible();
});

async function schedulePeople(page: Page, name = 'Mia Chen', agents = [{ name: 'claude', label: 'Claude', ready: true }]) {
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'mia', name }] } }));
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), agents } });
    });
  }
}

test('one column names the assignee in the opened row, where the face has no tooltip', async ({ page }) => {
  await schedulePeople(page);
  await openRows(page, [row('one', { assignee: { kind: 'person', owner: 'mia' } })]);
  const who = listed(page, 'one').locator('.schedule-more').getByText('Mia Chen', { exact: true });
  await listed(page, 'one').locator('.schedule-open').click();
  await expect(listed(page, 'one').getByRole('heading', { name: 'Recent runs' })).toBeVisible();
  await expect(who).toBeHidden();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(who).toBeVisible();
});

test('the schedule form chooses a person or an agent', async ({ page }) => {
  await schedulePeople(page);
  const state = await openRows(page, [row('one', { assignee: { kind: 'person', owner: 'mia' } })]);
  const item = listed(page, 'one');
  const face = item.locator('.schedule-glance').getByRole('link');
  await expect(face).toHaveAttribute('href', '#users/mia');
  await expect(face).toHaveAccessibleName('Mia Chen');
  const edit = await openEdit(page, 'one');
  await edit.getByRole('button', { name: 'Assignee: Mia Chen' }).click();
  await expect(page.getByRole('menuitemradio')).toHaveText([/Mia Chen/, /Claude/]);
  await page.getByRole('menuitemradio', { name: 'Claude' }).click();
  await edit.getByRole('button', { name: 'Save schedule' }).click();
  await expect(face).toHaveAccessibleName('Claude');
  await expect(face).toHaveAttribute('href', '#agents/claude');
  expect(state.saves[0].body.assignee).toEqual({ kind: 'agent', agent: 'claude' });
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  await page.locator('#schedule-task').fill('Count stock');
  await page.getByRole('button', { name: 'Assignee: Claude' }).click();
  await page.getByRole('menuitemradio', { name: 'Mia Chen' }).click();
  const posted = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/schedules'));
  await page.getByRole('button', { name: 'Create schedule' }).click();
  expect((await posted).postDataJSON().assignee).toEqual({ kind: 'person', owner: 'mia' });
});

test('a new schedule starts with an agent that is ready, and Any agent stays only where it already was', async ({ page }) => {
  await schedulePeople(page, 'Mia Chen', [{ name: 'codex', label: 'Codex', ready: false }, { name: 'claude', label: 'Claude', ready: true }]);
  const state = await openRows(page, [row('old', { assignee: { kind: 'automatic' } })]);
  await expect(listed(page, 'old').locator('.schedule-glance').getByRole('img').last()).toHaveAccessibleName('Any agent');
  const edit = await openEdit(page, 'old');
  await expect(edit.getByRole('button', { name: 'Assignee: Any agent' })).toBeVisible();
  await edit.getByRole('button', { name: 'Save schedule' }).click();
  await expect(edit).toHaveCount(0);
  expect(state.saves[0].body).not.toHaveProperty('assignee');

  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  await page.locator('#schedule-task').fill('Count stock');
  await page.getByRole('button', { name: 'Assignee: Claude' }).click();
  await expect(page.getByRole('menuitemradio')).toHaveText([/Mia Chen/, /Codex \(not ready\)/, /Claude/]);
  await page.keyboard.press('Escape');
  const posted = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/schedules'));
  await page.getByRole('button', { name: 'Create schedule' }).click();
  expect((await posted).postDataJSON().assignee).toEqual({ kind: 'agent', agent: 'claude' });
});

test.describe('removed schedules', () => {
  const last = { occurrence_at: '2026-01-15T09:00:00Z', status: 'succeeded', job_id: 'run-1' };

  test('the Removed fold marks its rows as removed, and never as active', async ({ page }) => {
    await openRows(page, [row('kept'), row('gone', { status: 'removed', needs_assignee: true })], { gone: [last] });
    await expect(listed(page, 'gone')).toHaveCount(0);
    await page.getByText('Removed (1)', { exact: true }).click();
    const gone = listed(page, 'gone');
    await expect(gone.locator('.schedule-mark')).toHaveAccessibleName('Removed');
    await expect(gone.locator('h3')).toHaveText('Task of gone');
    await expect(gone.getByRole('button', { name: /^More for / })).toHaveCount(0);
    await expect(gone).not.toContainText('Needs a new assignee');
    await expect(listed(page, 'kept').locator('.schedule-mark')).toHaveAccessibleName('Active');
  });

  test('a schedule removed while its sheet is open is marked as removed at once and folds away when the sheet closes', async ({ page }) => {
    const state = await openRows(page, [row('one'), row('two')], { one: [last] });
    await expect(listed(page, 'one').locator('.schedule-mark')).toHaveAccessibleName('Last run done');
    const sheet = await openEdit(page, 'one');
    Object.assign(state.store.get('one')!, { status: 'removed', revision: 2 });
    await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
    await expect(sheet.locator('.schedule-conflict')).toBeVisible();
    // The row stays behind the sheet, so its picture is read by its label, not by role.
    await expect(listed(page, 'one').locator('.schedule-mark')).toHaveAttribute('aria-label', 'Removed');
    await sheet.getByRole('button', { name: 'Close', exact: true }).last().click();
    await expect(sheet).toHaveCount(0);
    await expect(listed(page, 'one')).toHaveCount(0);
    await page.getByText('Removed (1)', { exact: true }).click();
    await expect(listed(page, 'one').locator('.schedule-mark')).toHaveAccessibleName('Removed');
  });
});

test('a missing teammate leaves a warning and Run now links to the ticket', async ({ page }) => {
  const run = { thread_id: 'ticket1', status: 'ticket', occurrence_at: '2026-04-01T09:00:00Z' };
  const runs: Run[] = [];
  await page.route('**/ui/api/v1/schedules/one/run', (route) => {
    runs.push(run);
    return route.fulfill({ status: 201, json: run });
  });
  const state = await openRows(page, [row('one', { assignee: { kind: 'person', owner: 'gone' }, needs_assignee: true })], { one: runs });
  const item = listed(page, 'one');
  await expect(item.locator('.schedule-line [data-tone="warn"]')).toHaveText('Needs a new assignee');
  await item.getByRole('button', { name: /^More for / }).click();
  await page.getByRole('button', { name: 'Run now' }).click();
  await expect(item.getByRole('link', { name: /Open ticket from/ })).toHaveAttribute('href', '#request/ticket1');
  await expect(item.getByText('New tickets have no assignee.', { exact: true })).toBeVisible();
  await expect(page.locator('.action-toast')).toHaveText('Ticket created.');
  await expect(item).not.toContainText('gone');
  // The server refuses the removed teammate, so a change to the text alone does not send them again.
  await item.getByRole('button', { name: 'Assign', exact: true }).click();
  const edit = page.getByRole('dialog', { name: 'Edit schedule' });
  await expect(edit.getByRole('button', { name: 'Assignee: Choose who' })).toBeFocused();
  await edit.locator('textarea').fill('Count stock twice');
  await edit.getByRole('button', { name: 'Save schedule' }).click();
  await expect(edit).toBeHidden();
  expect(state.saves[0].body).toMatchObject({ task: 'Count stock twice' });
  expect(state.saves[0].body).not.toHaveProperty('assignee');
});

test('a queued run says which agent it waits for', async ({ page }) => {
  await schedulePeople(page);
  const waiting = 'Claude is not available right now. This starts when it is back.';
  await openRows(page, [row('one', { assignee: { kind: 'agent', agent: 'claude' } })], { one: [{ job_id: 'job1', status: 'queued', occurrence_at: '2026-04-01T09:00:00Z', waiting }] });
  const item = listed(page, 'one');
  await item.locator('.schedule-open').click();
  await expect(item.getByText(waiting)).toBeVisible();
});

test('a long teammate name stays inside the schedule form', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await schedulePeople(page, 'Mia Chen with an exceptionally long display name for checking that the form keeps its width');
  await openRows(page, [row('one', { assignee: { kind: 'person', owner: 'mia' } })]);
  const edit = await openEdit(page, 'one');
  const right = async (selector: string) => { const box = (await edit.locator(selector).boundingBox())!; return box.x + box.width; };
  const limit = await right('textarea');
  expect(await right('.assignee-trigger')).toBeLessThanOrEqual(limit);
  expect(await right('.schedule-where')).toBeLessThanOrEqual(limit);
});
