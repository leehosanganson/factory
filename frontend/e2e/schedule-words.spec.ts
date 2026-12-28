import { chooseOption } from './controls.js';
import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

type Saved = { cron: string; time_zone: string };

// A schedule is days and a time on the clock of its own zone. A new one takes the viewer's zone. The list that comes back
// holds every cron and zone the page saved, whether new or edited.
async function openSchedules(page: Page, listed: object[]) {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const posted: Saved[] = [];
  const keep = (body: string | null) => { const { cron, time_zone } = JSON.parse(body || '{}') as Saved; posted.push({ cron, time_zone }); };
  await page.route('**/ui/api/v1/schedules', (route) => {
    if (route.request().method() === 'POST') {
      keep(route.request().postData());
      return route.fulfill({ status: 201, json: { schedule: { id: `made-${posted.length}` } } });
    }
    return route.fulfill({ json: { schedules: listed } });
  });
  await page.route('**/ui/api/v1/schedules/*', (route) => {
    const id = new URL(route.request().url()).pathname.split('/').pop();
    const found = (listed as { id: string; cron: string }[]).find((item) => item.id === id);
    if (!found) return route.fulfill({ status: 404, json: {} });
    if (route.request().method() === 'PATCH') keep(route.request().postData());
    return route.fulfill({ headers: { ETag: '"1"' }, json: { ...found, repository: 'fixture', task: 'Check the links.' } });
  });
  await page.route('**/ui/api/v1/schedules/*/runs?*', (route) => route.fulfill({ json: { runs: [] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  return posted;
}

async function newSchedule(page: Page) {
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'New schedule', exact: true });
  await expect(sheet).toBeVisible();
  return sheet;
}

// pickDays leaves exactly these days pressed; the last pressed day cannot be let go, so the wanted ones go first.
async function pickDays(sheet: Locator, days: string[]) {
  const buttons = sheet.getByRole('group', { name: 'Days', exact: true }).getByRole('button');
  const names = await buttons.evaluateAll((all) => all.map((button) => button.getAttribute('aria-label')!));
  for (const wanted of [true, false]) {
    for (const name of names.filter((item) => days.includes(item) === wanted)) {
      const day = sheet.getByRole('button', { name, exact: true });
      if ((await day.getAttribute('aria-pressed') === 'true') !== wanted) await day.click();
    }
  }
}

const workdays = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday'];
const picked = (sheet: Locator) => sheet.locator('.day-picks [aria-pressed="true"]').evaluateAll((all) => all.map((button) => button.getAttribute('aria-label')));
const kind = (sheet: Locator, name: string) => sheet.getByRole('radiogroup', { name: 'How often' }).getByRole('radio', { name, exact: true });
// The closed row draws when a schedule runs; the picture says the same in words.
const when = (page: Page) => page.locator('.schedules-panel .schedule-when');

async function create(page: Page) {
  await chooseOption(page.locator('#schedule-repository'), 'fixture');
  await page.locator('#schedule-task').fill('Check the links on the site.');
  await page.getByRole('button', { name: 'Create schedule' }).click();
  await expect(page.getByRole('dialog', { name: 'New schedule', exact: true })).toBeHidden();
  await expect(page.getByText(/^Schedule created\. It runs .+\.$/)).toBeVisible();
}

const inZone = (time_zone: string) => (cron: string, id = 'listed', next_run_at?: string) => ({ id, status: 'active', cron, time_zone, revision: 1, next_run_at });

async function openEdit(page: Page, index: number) {
  await page.locator('.schedules-panel .schedule-row').nth(index).getByRole('button', { name: /^More for / }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  const edit = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
  await expect(edit).toBeVisible();
  return edit;
}

async function save(edit: Locator) {
  await edit.getByRole('button', { name: 'Save schedule', exact: true }).click();
  await expect(edit).toHaveCount(0);
}

test.describe('in New York in winter', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });
  const row = inZone('America/New_York');

  for (const width of [800, 1133]) test('schedule actions and choices use the same height at ' + width, async ({ page }) => {
    await openSchedules(page, [row('0 14 * * *')]);
    await page.setViewportSize({ width, height: 800 });
    await page.getByRole('button', { name: /^More for / }).first().click();
    const edit = page.getByRole('button', { name: 'Edit', exact: true });
    const height = width === 800 ? '44px' : '30px';
    await expect.soft(edit).toHaveCSS('height', height);
    await edit.click();
    const group = page.getByRole('radiogroup', { name: 'How often' });
    await expect(group.getByRole('radio').first()).toHaveCSS('height', height);
    await expect(group).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await page.setViewportSize({ width: 390, height: 800 });
    const nextRun = page.locator('.schedule-sheet .schedule-preview time').filter({ visible: true });
    expect((await nextRun.boundingBox())!.height, 'the next run stays on one line on a phone').toBeLessThan(30);
    const day = (await page.locator('.schedule-sheet .day-picks button').first().boundingBox())!;
    expect(day.width).toBe(day.height);
  });

  test('only rows with day marks show weekday initials', async ({ page }) => {
    await openSchedules(page, [row('0 14 1 * *', 'monthly')]);
    await expect(when(page)).toHaveAccessibleName(/^Every month on day 1/);
    await expect(page.locator('.day-marks')).toBeHidden();
  });

  test('each row names its days', async ({ page }) => {
    await openSchedules(page, [row('0 14 1 * *', 'monthly'), row('0 14 * * 1', 'weekly')]);
    await expect(when(page).nth(1)).toHaveAccessibleName(/^Every Monday/);
    await expect(when(page).nth(1).locator('.day-marks')).toBeVisible();
  });

  test('plain choices become cron in the viewer\'s zone, and stored cron reads back the same', async ({ page }) => {
    // Thursday, 7:00 AM in New York.
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 9 * * 1-5'), row('0 21 * * 1', 'weekly'), row('*/15 * * * *', 'custom'), row('0 * * * 1-5', 'hourly-weekdays'), row('20 * * * *', 'hourly')]);
    const sheet = await newSchedule(page);
    await expect(kind(sheet, 'Days')).toBeChecked();
    expect(await picked(sheet)).toEqual(workdays);
    await expect(sheet.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Today');
    await sheet.getByRole('button', { name: 'Time zone', exact: true }).click();
    await expect(sheet.locator('#schedule-zone')).toBeVisible();
    await expect(sheet.locator('#schedule-zone')).toHaveText('America/New_York');
    // The zone is the viewer's own, so it is not named beside the time.
    await expect(sheet.locator('#schedule-clock')).toHaveCount(0);
    await create(page);
    await newSchedule(page);
    await pickDays(sheet, ['Monday']);
    // One day always stays pressed, so there is always a next run.
    await sheet.getByRole('button', { name: 'Monday', exact: true }).click();
    expect(await picked(sheet)).toEqual(['Monday']);
    await sheet.getByLabel('Time', { exact: true }).fill('21:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Mon, Jan 19');
    await create(page);
    await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('21:00');
    await create(page);
    await newSchedule(page);
    await pickDays(sheet, ['Monday', 'Wednesday', 'Friday']);
    await create(page);
    await expect(page.getByText('Schedule created. It runs every Monday, Wednesday and Friday at 9:00 AM.', { exact: true })).toBeVisible();
    expect(posted).toEqual(['0 9 * * 1-5', '0 21 * * 1', '0 21 * * 1-5', '0 9 * * 1,3,5'].map((cron) => ({ cron, time_zone: 'America/New_York' })));

    await expect(when(page).nth(0)).toHaveAccessibleName('Every weekday at 9:00 AM, next today');
    await expect(when(page).nth(0)).toHaveText('MTWTFSS9:00 AMNext: today');
    await expect(when(page).nth(0).locator('.day-marks i')).toHaveCount(7);
    const centers = (selector: string) => page.locator(selector).evaluateAll(items => items.map(item => {
      const { x, width } = item.getBoundingClientRect();
      return x + width / 2;
    }));
    expect(await centers('.schedule-row:first-of-type .day-marks i')).toEqual(await centers('.schedule-row:nth-of-type(2) .day-marks i'));
    await expect(when(page).nth(0).locator('.day-marks i[data-on]')).toHaveCount(5);
    await expect(when(page).nth(1)).toHaveAccessibleName('Every Monday at 9:00 PM, next Mon, Jan 19');
    await expect(when(page).nth(1).locator('.day-marks i').first()).toHaveAttribute('data-on', 'true');
    await expect(when(page).nth(1).locator('.day-marks i[data-on]')).toHaveCount(1);
    // This server sends no next run, and the page does not guess one for timing it cannot reckon.
    await expect(when(page).nth(2)).toHaveAccessibleName('Every 15 minutes');
    await expect(when(page).nth(3)).toHaveAccessibleName('Custom timing');
    await expect(when(page).nth(4)).toHaveAccessibleName('Every hour, at 20 minutes past, next at 7:20 AM');
    await expect(page.locator('.schedules-panel .schedule-project')).toHaveText(Array(5).fill('fixture'));
    const rows = page.locator('.schedules-panel .schedule-row');
    await expect(rows.nth(0).getByText('Next: today', { exact: true })).toBeVisible();
    await expect(rows.nth(1).getByText('Next: Mon, Jan 19')).toBeVisible();
    // The stored cron is inside the row, and only where the sheet has no plain choice for it.
    await rows.nth(0).locator('.schedule-open').click();
    await expect(rows.nth(0).getByRole('heading', { name: 'Recent runs' })).toBeVisible();
    // The open row does not repeat the time.
    expect(await rows.nth(0).locator('.schedule-more').innerText()).not.toMatch(/9:00 AM|fixture|Any agent/);
    await expect(rows.nth(0).locator('code')).toHaveCount(0);
    await rows.nth(3).locator('.schedule-open').click();
    const cron = rows.nth(3).locator('.schedule-cron');
    await expect(cron.locator('code')).toBeHidden();
    await cron.locator('summary').press('Enter');
    await expect(cron.locator('code')).toBeVisible();
    await expect(cron.locator('code')).toHaveText('0 * * * 1-5');

    // Edit opens on the plain choice that matches the stored cron, or on custom cron.
    const edit = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
    const close = async () => { await edit.getByRole('button', { name: 'Cancel', exact: true }).click(); await expect(edit).toHaveCount(0); };
    await openEdit(page, 0);
    await expect(kind(edit, 'Days')).toBeChecked();
    expect(await picked(edit)).toEqual(workdays);
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await expect(edit.locator('.schedule-preview')).toContainText('Next run Today');
    await close();
    await openEdit(page, 1);
    expect(await picked(edit)).toEqual(['Monday']);
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('21:00');
    await close();
    await openEdit(page, 3);
    await expect(kind(edit, 'Custom')).toBeChecked();
    await expect(edit.getByLabel('Cron', { exact: true })).toHaveValue('0 * * * 1-5');
  });
});

test.describe('in New York, with the next run the server sends', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });
  const row = inZone('America/New_York');

  test('every running schedule says when it runs next, in the reader\'s time', async ({ page }) => {
    // Thursday, 7:00 AM in New York.
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    await openSchedules(page, [
      row('0 9 * * 1-5', 'named', '2026-01-15T14:00:00Z'),
      row('0 9 * * *', 'moved', '2026-01-16T15:00:00Z'),
      row('20 * * * *', 'hourly', '2026-01-15T12:20:00Z'),
      row('20 14 1 * *', 'monthly', '2026-02-01T19:20:00Z'),
      row('*/20 9-12 * * 1-5', 'often', '2026-01-15T14:00:00Z'),
      row('*/7 * * * *', 'uneven', '2026-01-15T12:07:00Z'),
      // A time that has passed is never called next: the page reckons its own, or says nothing.
      row('0 9 * * *', 'late', '2026-01-15T11:00:00Z'),
      row('5 4 31 * *', 'late-custom', '2026-01-15T11:00:00Z'),
      { ...row('*/20 9-12 * * 1-5', 'paused'), status: 'paused' },
    ]);
    const reads = (index: number, words: string) => expect(when(page).nth(index)).toHaveAccessibleName(words);
    await reads(0, 'Every weekday at 9:00 AM, next today');
    await reads(1, 'Every day at 9:00 AM, next tomorrow at 10:00 AM');
    await reads(2, 'Every hour, at 20 minutes past, next at 7:20 AM');
    await reads(3, 'Every month on day 1 at 2:20 PM, next Sun, Feb 1 at 2:20 PM');
    await expect(when(page).nth(3)).toHaveText('1Monthly2:20 PMNext: Sun, Feb 1');
    await reads(4, 'Every weekday, every 20 minutes from 9:00 AM to 12:40 PM, next today at 9:00 AM');
    await reads(5, 'Custom timing, next today at 7:07 AM');
    await expect(when(page).nth(5)).toHaveText('Today at 7:07 AM');
    await reads(6, 'Every day at 9:00 AM, next today');
    await reads(7, 'Custom timing');
    await reads(8, 'Every weekday, every 20 minutes from 9:00 AM to 12:40 PM');
  });

  test('no closed row shows cron, and only certain timing gets words', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const said: [string, string][] = [
      ['* * * * *', 'Every minute'], ['*/30 * * * *', 'Every 30 minutes'], ['*/10 0-23 * * *', 'Every 10 minutes'],
      ['*/15 13-13 * * *', 'Every 15 minutes from 1:00 PM to 1:45 PM'],
      ['*/15 * * * 1-5', 'Every weekday, every 15 minutes'], ['*/15 2-6 * * 1-5', 'Every weekday, every 15 minutes from 2:00 AM to 6:45 AM'],
      ['*/15 1-2 * * 2-6', 'Custom timing'],
      ['*/45 * * * *', 'Custom timing'], ['*/20 6,9 * * 1-5', 'Custom timing'], ['*/20 6-9 1 * *', 'Custom timing'], ['*/20 9-6 * * *', 'Custom timing'], ['0 9 * 1 *', 'Custom timing'],
      // A day of the month is named only where every month has it.
      ['0 14 1 * *', 'Every month on day 1 at 2:00 PM'], ['0 2 1 * *', 'Every month on day 1 at 2:00 AM'], ['0 14 31 * *', 'Custom timing'],
      ['0 9 * * 1,3,5', 'Every Monday, Wednesday and Friday at 9:00 AM'], ['0 9 * * 1,3-5', 'Every Monday, Wednesday, Thursday and Friday at 9:00 AM'],
    ];
    await openSchedules(page, said.map(([cron], index) => row(cron, `said-${index}`)));
    await expect(when(page)).toHaveCount(said.length);
    for (const [index, [, words]] of said.entries()) await expect(when(page).nth(index)).toHaveAccessibleName(new RegExp(`^${words}(, next .+)?$`));
    const panel = page.getByRole('region', { name: 'Schedules', exact: true });
    await expect(panel).not.toContainText('*');
    await expect(panel.locator('[title*="*"]')).toHaveCount(0);
  });
});

test.describe('in Los Angeles, when the UTC day is already the next one', () => {
  test.use({ timezoneId: 'America/Los_Angeles', locale: 'en-US' });
  const row = inZone('America/Los_Angeles');

  test('days are the viewer\'s own, and midnight belongs to the day it starts', async ({ page }) => {
    // Thursday, 6:00 PM in Los Angeles; already Friday in UTC.
    await page.clock.setFixedTime(new Date('2026-01-16T02:00:00Z'));
    const posted = await openSchedules(page, [row('0 20 * * 1-5'), row('0 17 * * 1-5', 'over'), row('0 0 * * 1-5', 'midnight'), row('0 0 * * 5', 'friday')]);
    await expect(when(page).nth(0)).toHaveAccessibleName('Every weekday at 8:00 PM, next today');
    await expect(when(page).nth(1)).toHaveAccessibleName('Every weekday at 5:00 PM, next tomorrow');
    await expect(when(page).nth(2)).toHaveAccessibleName('Every weekday at 12:00 AM, next tomorrow');
    await expect(when(page).nth(3)).toHaveAccessibleName('Every Friday at 12:00 AM, next tomorrow');
    const sheet = await newSchedule(page);
    await pickDays(sheet, ['Saturday']);
    await sheet.getByLabel('Time', { exact: true }).fill('20:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Sat, Jan 17');
    await create(page);
    await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('00:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Tomorrow');
    await create(page);
    expect(posted.map(({ cron }) => cron)).toEqual(['0 20 * * 6', '0 0 * * 1-5']);
  });
});

test.describe('in New York around a daylight-saving change', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });
  const row = inZone('America/New_York');

  test('annual times use the offset on the day they run, including a change of year', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-07-01T12:00:00Z'));
    const utc = inZone('UTC');
    await openSchedules(page, [utc('0 0 1 1 *'), utc('0 0 31 4 *', 'invalid')]);
    await expect(when(page).first()).toHaveAccessibleName('Every year, Dec 31 at 7:00 PM');
    await expect(when(page).last()).toHaveAccessibleName('Custom timing (UTC)');
  });

  test('a time stays the same on the clock after the change', async ({ page }) => {
    // Friday noon; clocks go forward on Sunday, March 8.
    await page.clock.setFixedTime(new Date('2026-03-06T17:00:00Z'));
    const posted = await openSchedules(page, [row('0 9 * * 1', 'monday', '2026-03-09T13:00:00Z')]);
    await expect(when(page)).toHaveAccessibleName('Every Monday at 9:00 AM, next Mon, Mar 9');
    const sheet = await newSchedule(page);
    await pickDays(sheet, ['Monday']);
    const first = sheet.locator('.schedule-preview time');
    await expect(first).toHaveText('Mon, Mar 9');
    await expect(first).toHaveAttribute('datetime', '2026-03-09T13:00:00.000Z');
    // 2:30 AM does not come that Sunday, so the run is at the first moment that does.
    await pickDays(sheet, ['Sunday']);
    await sheet.getByLabel('Time', { exact: true }).fill('02:30');
    await expect(first).toHaveText('Sun, Mar 8, 3:00 AM');
    await expect(first).toHaveAttribute('datetime', '2026-03-08T07:00:00.000Z');
    await pickDays(sheet, ['Monday']);
    await sheet.getByLabel('Time', { exact: true }).fill('09:00');
    await create(page);
    expect(posted).toEqual([{ cron: '0 9 * * 1', time_zone: 'America/New_York' }]);
  });

  test('a time that comes twice is promised once, the first time', async ({ page }) => {
    // Saturday noon; clocks go back on Sunday, November 1.
    await page.clock.setFixedTime(new Date('2026-10-31T16:00:00Z'));
    await openSchedules(page, []);
    const sheet = await newSchedule(page);
    await pickDays(sheet, ['Sunday']);
    await sheet.getByLabel('Time', { exact: true }).fill('01:30');
    await expect(sheet.locator('.schedule-preview time')).toHaveText('Tomorrow');
    await expect(sheet.locator('.schedule-preview time')).toHaveAttribute('datetime', '2026-11-01T05:30:00.000Z');
    // Between the two, the next one is a week away.
    await page.clock.setFixedTime(new Date('2026-11-01T06:15:00Z'));
    await sheet.getByLabel('Time', { exact: true }).fill('01:31');
    await expect(sheet.locator('.schedule-preview time')).toHaveText('Sun, Nov 8');
  });

  test('the short day of the change still has a tomorrow', async ({ page }) => {
    // Sunday noon, a day of 23 hours.
    await page.clock.setFixedTime(new Date('2026-03-08T16:00:00Z'));
    await openSchedules(page, [row('0 9 * * *')]);
    await expect(when(page)).toHaveAccessibleName('Every day at 9:00 AM, next tomorrow');
  });
});

test.describe('in New York, with schedules of other zones', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });

  test('a row and its form keep the schedule\'s own time and name its zone', async ({ page }) => {
    // Wednesday, 8:00 AM in New York and 9:00 PM in Tokyo.
    await page.clock.setFixedTime(new Date('2026-07-01T12:00:00Z'));
    const tokyo = inZone('Asia/Tokyo');
    const posted = await openSchedules(page, [tokyo('0 9 * * 1-5', 'daily', '2026-07-02T00:00:00Z'), tokyo('0 9 * 1 *', 'custom', '2027-01-01T00:00:00Z'), inZone('America/New_York')('0 9 * * *', 'own')]);
    await expect(when(page).nth(0)).toHaveAccessibleName('Every weekday at 9:00 AM (Tokyo), next tomorrow');
    await expect(when(page).nth(0)).toHaveText('MTWTFSS9:00 AM TokyoNext: tomorrow');
    await expect(when(page).nth(1)).toHaveText('Fri, Jan 1 at 9:00 AM Tokyo');
    await expect(when(page).nth(2)).toHaveText('MTWTFSS9:00 AMNext: today');
    await page.locator('.schedules-panel .schedule-open').nth(1).click();
    await page.locator('.schedule-cron summary').click();
    await expect(page.locator('.schedule-cron')).toContainText('0 9 * 1 * (Tokyo)');

    const edit = await openEdit(page, 0);
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await expect(edit.getByLabel('Time', { exact: true })).toHaveAccessibleDescription('Tokyo');
    expect(await picked(edit)).toEqual(workdays);
    await expect(edit.locator('.schedule-preview time')).toHaveText('Tomorrow');
    await expect(edit.locator('.schedule-preview time')).toHaveAttribute('datetime', '2026-07-02T00:00:00.000Z');
    await edit.getByLabel('Time', { exact: true }).fill('09:30');
    await save(edit);
    // A new schedule is the viewer's own.
    await newSchedule(page);
    await create(page);
    expect(posted).toEqual([{ cron: '30 9 * * 1-5', time_zone: 'Asia/Tokyo' }, { cron: '0 9 * * 1-5', time_zone: 'America/New_York' }]);
  });

  test('an old UTC schedule reads and opens at the viewer\'s time and is saved with their zone', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-07-01T12:00:00Z'));
    const utc = inZone('UTC');
    const posted = await openSchedules(page, [utc('0 2 * * 2-6'), utc('0 9 31 * *', 'custom'), utc('0 14 * * *', 'plain'), utc('0 2 5 * *', 'monthly'), utc('0 2 1 * *', 'month-end')]);
    await expect(when(page).nth(0)).toHaveAccessibleName('Every weekday at 10:00 PM, next today');
    await expect(when(page).nth(2)).toHaveText('MTWTFSS10:00 AMNext: today');
    await expect(when(page).nth(3)).toHaveText('4Monthly10:00 PM');
    // The evening before day 1 is another date each month, so this one keeps its clock.
    await expect(when(page).nth(4)).toHaveText('1Monthly2:00 AM UTC');
    const edit = await openEdit(page, 0);
    // 2:00 AM on Tuesday to Saturday in UTC is the evening before in New York.
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('22:00');
    expect(await picked(edit)).toEqual(workdays);
    await expect(edit).not.toContainText('UTC');
    await expect(edit.locator('.schedule-preview time')).toHaveText('Today');
    await save(edit);
    // Custom cron cannot be moved, so it stays in UTC and says so.
    await openEdit(page, 1);
    await expect(edit.getByLabel('Cron', { exact: true })).toHaveValue('0 9 31 * *');
    await expect(edit.locator('.schedule-times')).toContainText('UTC');
    await save(edit);
    // A plain choice made in its place is on the viewer's own clock.
    await openEdit(page, 1);
    await kind(edit, 'Days').check();
    await expect(edit).not.toContainText('UTC');
    await save(edit);
    expect(posted).toEqual([{ cron: '0 22 * * 1-5', time_zone: 'America/New_York' }, { cron: '0 9 31 * *', time_zone: 'UTC' }, { cron: '0 9 * * 1-5', time_zone: 'America/New_York' }]);
  });
});

test.describe('in India, with a half-hour offset and no daylight saving', () => {
  test.use({ timezoneId: 'Asia/Kolkata', locale: 'en-US' });
  const row = inZone('Asia/Kolkata');

  test('a zone half an hour off keeps its own hours', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('*/20 6-9 * * *', 'range', '2026-01-16T00:30:00Z'), row('*/20 * * * *', 'all')]);
    await expect(when(page).nth(0)).toHaveAccessibleName('Every 20 minutes from 6:00 AM to 9:40 AM, next tomorrow at 6:00 AM');
    await expect(when(page).nth(1)).toHaveAccessibleName('Every 20 minutes');
    const sheet = await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('03:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Tomorrow');
    await expect(sheet.locator('#schedule-zone')).toHaveText(/^Asia\/(Kolkata|Calcutta)$/);
    await create(page);
    await newSchedule(page);
    await kind(sheet, 'Hourly').check();
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Today, 6:00 PM');
    await create(page);
    await newSchedule(page);
    await kind(sheet, 'Custom').check();
    await sheet.getByLabel('Cron', { exact: true }).fill('*/15 * * * *');
    await expect(sheet.locator('.schedule-preview')).toContainText('Every 15 minutes');
    await expect(sheet.locator('.schedule-preview')).not.toContainText('First run');
    // Timing with no plain reading gets no promise at all.
    await sheet.getByLabel('Cron', { exact: true }).fill('*/45 * * * *');
    await expect(sheet.locator('.schedule-preview')).toHaveCount(0);
    await sheet.getByLabel('Cron', { exact: true }).fill('*/15 * * * *');
    await create(page);
    expect(posted.map(({ cron }) => cron)).toEqual(['0 3 * * 1-5', '0 * * * *', '*/15 * * * *']);
    for (const { time_zone } of posted) expect(time_zone).toMatch(/^Asia\/(Kolkata|Calcutta)$/);
  });
});

test.describe('in UTC', () => {
  test.use({ timezoneId: 'UTC', locale: 'en-US' });
  const row = inZone('UTC');

  test('the sheet names UTC, and the saved result says when it runs', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-16T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 9 * * 1-5'), row('*/15 * * * 1-5', 'often')]);
    await expect(when(page).nth(1)).toHaveAccessibleName(/^Every weekday, every 15 minutes/);
    // It is Friday afternoon, so the next weekday run is on Monday.
    await expect(when(page).first()).toHaveAccessibleName(/next Mon, Jan 19$/);
    const sheet = await newSchedule(page);
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Mon, Jan 19');
    await expect(sheet.locator('#schedule-zone')).toHaveText('UTC');
    await create(page);
    await expect(page.getByText('Schedule created. It runs every weekday at 9:00 AM.', { exact: true })).toBeVisible();
    expect(posted).toEqual([{ cron: '0 9 * * 1-5', time_zone: 'UTC' }]);
  });

  test('New schedule keeps what was typed when it is closed or the server refuses it', async ({ page }) => {
    await openSchedules(page, []);
    await expect(page.getByText('Nothing repeats yet.', { exact: false })).toBeVisible();
    await expect(page.getByRole('region', { name: 'Schedules', exact: true }).getByRole('button', { name: 'New schedule' })).toBeVisible();
    const sheet = await newSchedule(page);
    await expect(page.locator('#schedule-task')).toBeFocused();
    await page.locator('#schedule-task').fill('Check the links.');
    await page.keyboard.press('Escape');
    await expect(sheet).toBeHidden();
    await expect(page.getByRole('button', { name: 'New schedule', exact: true })).toBeFocused();
    await newSchedule(page);
    await expect(page.locator('#schedule-task')).toHaveValue('Check the links.');

    await page.route('**/ui/api/v1/schedules', (route) => route.request().method() === 'POST'
      ? route.fulfill({ status: 400, json: { error: { code: 'invalid', message: 'This project cannot run on a schedule.' } } }) : route.fallback());
    await chooseOption(page.locator('#schedule-repository'), 'fixture');
    await sheet.getByRole('button', { name: 'Create schedule' }).click();
    await expect(sheet.locator('[data-message="error"]')).toHaveText('This project cannot run on a schedule.');
    await expect(page.locator('#schedule-task')).toHaveValue('Check the links.');
  });

  test('a list that cannot be read says so instead of saying nothing repeats, and Try again reads it', async ({ page }) => {
    await openSchedules(page, [row('0 9 * * 1-5')]);
    const panel = page.getByRole('region', { name: 'Schedules', exact: true });
    await expect(panel.locator('.schedule-row')).toHaveCount(1);
    let failing = true;
    await page.route('**/ui/api/v1/schedules', (route) => failing ? route.fulfill({ status: 500, json: { error: { message: 'private diagnostic' } } }) : route.fallback());
    await page.getByRole('button', { name: 'Refresh', exact: true }).click();
    await expect(panel.getByText('Factory could not load your schedules.')).toBeVisible();
    await expect(page.locator('main')).not.toContainText('private diagnostic');
    await expect(panel.getByText('Nothing repeats yet.', { exact: false })).toHaveCount(0);
    failing = false;
    await panel.getByRole('button', { name: 'Try again', exact: true }).click();
    await expect(panel.getByText('Factory could not load your schedules.')).toHaveCount(0);
    await expect(panel.locator('.schedule-row')).toHaveCount(1);
  });
});
