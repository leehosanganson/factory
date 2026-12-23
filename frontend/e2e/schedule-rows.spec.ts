import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Schedule rows and their Edit sheet, against a small in-memory schedule store served by mocked calls.
type Row = { id: string; status: string; cron: string; revision: number; repository: string; task: string; owner?: string; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type Run = { occurrence_at: string; status: string; job_id: string };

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
    Object.assign(item, { cron: body.cron, repository: body.repository, task: body.task, revision: item.revision + 1 });
    return route.fulfill({ json: item });
  });
  await page.route('**/ui/api/v1/schedules/*/runs?*', (route) => route.fulfill({ json: { runs: runs[new URL(route.request().url()).pathname.split('/').at(-2)!] ?? [] } }));
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.goto(`${fixture.url}/ui#operations`);
  await expect(page.locator('.schedules-panel .schedule-row').first()).toBeVisible();
  return state;
}

const listed = (page: Page, id: string) => page.locator('.schedule-row').filter({ has: page.locator(`.schedule-id[title="${id}"]`) });

async function openEdit(page: Page, id: string) {
  await listed(page, id).getByRole('button', { name: /^More for / }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
  await expect(sheet).toBeVisible();
  return sheet;
}

test('a request that could not be read is read again by Refresh and by Try again', async ({ page }) => {
  // The page also reads its lists on a timer; a stopped clock leaves only the clicks below to retry.
  await page.clock.install();
  const state = await openRows(page, [row('one'), row('two')], {}, true);
  await expect(listed(page, 'one').locator('h3')).toHaveText('Schedule');
  await page.clock.pauseAt(new Date(Date.now() + 60_000));

  await listed(page, 'one').locator('.schedule-open').click();
  const retry = listed(page, 'one').getByRole('button', { name: 'Try again', exact: true });
  await expect(listed(page, 'one')).toContainText('Factory could not load this request.');
  state.failReads = false;
  await retry.click();
  await expect(listed(page, 'one').locator('h3')).toHaveText('Task of one');
  await expect(retry).toHaveCount(0);
  await expect(listed(page, 'one').locator('.schedule-open')).toBeFocused();
  await expect(listed(page, 'two').locator('h3')).toHaveText('Schedule');

  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(listed(page, 'two').locator('h3')).toHaveText('Task of two');
});

test('an edit in the way of a newer version keeps the text, and saves over it only on a second yes', async ({ page }) => {
  const state = await openRows(page, [row('one')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Request', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { task: 'Their wording', cron: '0 * * * *', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();

  const message = sheet.locator('.schedule-conflict');
  await expect(message).toHaveText('This schedule changed while you were editing. Your changes are not saved. It now reads “Their wording”, every hour, on the hour, in fixture.');
  await expect(sheet.getByLabel('Request', { exact: true })).toHaveValue('My longer wording.');
  await expect(sheet.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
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

test('cancelling after a conflict keeps the newer version and returns to the row', async ({ page }) => {
  const state = await openRows(page, [row('one')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Request', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { task: 'Their wording', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(sheet.locator('.schedule-conflict')).toBeVisible();
  await sheet.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(sheet).toHaveCount(0);
  await expect(listed(page, 'one').locator('h3')).toHaveText('Their wording');
  await expect(listed(page, 'one').getByRole('button', { name: /^More for / })).toBeFocused();
  expect(state.saves).toHaveLength(1);
});

test('a schedule removed during an edit keeps the typed text until the sheet closes', async ({ page }) => {
  const state = await openRows(page, [row('one'), row('two')]);
  const sheet = await openEdit(page, 'one');
  await sheet.getByLabel('Request', { exact: true }).fill('My longer wording.');
  Object.assign(state.store.get('one')!, { status: 'removed', revision: 2 });
  await sheet.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(sheet.locator('.schedule-conflict')).toHaveText('This schedule was removed while you were editing, so your changes cannot be saved.');
  await expect(page.locator('.schedules-panel > .schedule-row')).toHaveCount(2);
  await expect(sheet.getByLabel('Request', { exact: true })).toHaveValue('My longer wording.');
  await expect(sheet.getByRole('button', { name: /^(Save|Replace)/ })).toHaveCount(0);
  await sheet.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.locator('.schedules-panel > .schedule-row')).toHaveCount(1);
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeFocused();
});

test('focus returns to the row menu when Edit is cancelled, and a paused schedule is promised no next run', async ({ page }) => {
  await openRows(page, [row('one'), row('still', { status: 'paused' })]);
  let sheet = await openEdit(page, 'one');
  await expect(sheet.locator('.schedule-preview')).toContainText('Next run');
  await page.keyboard.press('Escape');
  await expect(sheet).toHaveCount(0);
  await expect(listed(page, 'one').getByRole('button', { name: /^More for / })).toBeFocused();
  sheet = await openEdit(page, 'still');
  await expect(sheet.locator('.schedule-preview')).toContainText('Paused, so nothing runs until you resume it.');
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
  const chip = (id: string) => listed(page, id).locator('.schedule-line .status');
  await expect(facts('skipped').last()).toHaveText('skipped 3 runs');
  await expect(facts('waiting').last()).toHaveText('waiting to start');
  await expect(chip('failed')).toHaveText('Last run failed');
  await expect(chip('failed')).toHaveAttribute('data-tone', 'bad');
  await expect(chip('running')).toHaveText('Running now');
  await expect(chip('running')).toHaveAttribute('data-tone', 'accent');
  await expect(chip('fine')).toHaveCount(0);
  await expect(chip('paused')).toHaveText('Paused');
  await expect(facts('paused').last()).toHaveText('last run failed');
  // The dates are inside.
  await listed(page, 'skipped').locator('.schedule-open').click();
  await expect(listed(page, 'skipped').locator('.schedule-more')).toContainText(/Skipped 3 runs, from .+ to .+/);
  await listed(page, 'waiting').locator('.schedule-open').click();
  await expect(listed(page, 'waiting').locator('.schedule-more')).toContainText('Waiting to start: the run due');
});

test('another person\'s schedule is named by who set it up', async ({ page }) => {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'mia', name: 'Mia Chen' }] } }));
  await openRows(page, [row('theirs', { owner: 'mia', task: 'Water the plants.' }), row('stranger', { owner: 'gone' })]);
  await expect(listed(page, 'theirs').locator('h3')).toHaveText('Schedule by Mia Chen');
  await expect(listed(page, 'stranger').locator('h3')).toHaveText('Schedule by another person');
  await listed(page, 'theirs').locator('.schedule-open').click();
  await expect(listed(page, 'theirs').locator('.schedule-task')).toHaveText('Water the plants.');
});

test('on a phone each fact stays whole and no line shows a separator at its edge', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const at = '2026-01-15T09:00:00Z';
  await openRows(page, [row('one', { pending_occurrence_at: at, skipped_occurrences: { count: 12, first_at: at, last_at: at } })]);
  const line = listed(page, 'one').locator('.schedule-facts');
  await expect(line.locator('span')).toHaveCount(5);
  expect(await line.evaluate((element) => element.textContent)).toMatch(/^Every day at .+ · fixture · next .+ · waiting to start · skipped 12 runs$/);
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
  test(`an open row lines its run chips up with its own chip at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openRows(page, [row('one')], { one: [{ occurrence_at: '2026-01-15T09:00:00Z', status: 'failed', job_id: 'run-1' }, { occurrence_at: '2026-01-14T09:00:00Z', status: 'succeeded', job_id: 'run-2' }] });
    const open = listed(page, 'one').locator('.schedule-open');
    const turn = () => open.locator('svg').evaluate((icon) => getComputedStyle(icon).transform);
    const closed = await turn();
    await open.click();
    await expect.poll(turn).not.toBe(closed);
    const right = async (selector: string) => { const box = (await listed(page, 'one').locator(selector).first().boundingBox())!; return box.x + box.width; };
    expect(Math.abs(await right('.schedule-runs li:first-child .status') - await right('.schedule-line .status'))).toBeLessThan(1.5);
    expect(Math.abs(await right('.schedule-runs li:last-child .status') - await right('.schedule-line .status'))).toBeLessThan(1.5);
    const link = listed(page, 'one').locator('.schedule-run-link').first();
    await page.mouse.move(0, 0);
    await expect(link).toHaveCSS('text-decoration-line', 'none');
    await link.focus();
    await page.keyboard.press('Shift+Tab');
    await page.keyboard.press('Tab');
    await expect(link).toHaveCSS('text-decoration-line', 'underline');
  });
}
