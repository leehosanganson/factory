import { chooseOption, nativeField } from './controls.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Schedules are chosen as a sentence in the viewer's own time and stored as UTC cron.
async function openSchedules(page: Page, listed: object[]) {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const posted: string[] = [];
  await page.route('**/ui/api/v1/schedules', (route) => {
    if (route.request().method() === 'POST') {
      posted.push(JSON.parse(route.request().postData() || '{}').cron);
      return route.fulfill({ status: 201, json: { schedule: { id: `made-${posted.length}` } } });
    }
    return route.fulfill({ json: { schedules: listed } });
  });
  await page.route('**/ui/api/v1/schedules/*', (route) => {
    const id = new URL(route.request().url()).pathname.split('/').pop();
    const found = (listed as { id: string; cron: string }[]).find((item) => item.id === id);
    if (!found) return route.fulfill({ status: 404, json: {} });
    return route.fulfill({ headers: { ETag: '"1"' }, json: { ...found, repository: 'fixture', task: 'Check the links.' } });
  });
  await page.route('**/ui/api/v1/schedules/*/runs?*', (route) => route.fulfill({ json: { runs: [] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  return posted;
}

async function newSchedule(page: Page) {
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'New schedule', exact: true });
  await expect(sheet).toBeVisible();
  return sheet;
}

async function create(page: Page) {
  await chooseOption(page.locator('#schedule-repository'), 'fixture');
  await page.locator('#schedule-task').fill('Check the links on the site.');
  await page.getByRole('button', { name: 'Create schedule' }).click();
  await expect(page.getByRole('dialog', { name: 'New schedule', exact: true })).toBeHidden();
  await expect(page.getByText(/^Schedule created\. It runs .+\.$/)).toBeVisible();
}

const row = (cron: string, id = 'listed', next_run_at?: string) => ({ id, status: 'active', cron, revision: 1, next_run_at });

test.describe('in New York in winter', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });

  test('plain choices become UTC cron, and stored cron reads in local time', async ({ page }) => {
    // Thursday, 7:00 AM in New York.
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 14 * * 1-5'), row('0 2 * * 2', 'weekly'), row('*/15 * * * *', 'custom'), row('0 * * * 1-5', 'hourly-weekdays'), row('20 * * * *', 'hourly')]);
    const sheet = await newSchedule(page);
    await expect(nativeField(sheet.getByLabel('How often'))).toHaveValue('weekdays');
    await expect(sheet.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await expect(sheet.locator('.schedule-preview')).toHaveText('First run today at 9:00 AM, your time (America/New_York). After a daylight-saving change it runs an hour earlier or later.');
    await create(page);
    await newSchedule(page);
    await chooseOption(sheet.getByLabel('How often'), 'weekly');
    await chooseOption(sheet.getByLabel('Day', { exact: true }), 'Monday');
    await sheet.getByLabel('Time', { exact: true }).fill('21:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Mon, Jan 19 at 9:00 PM, your time (America/New_York).');
    await create(page);
    await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('21:00');
    await create(page);
    expect(posted).toEqual(['0 14 * * 1-5', '0 2 * * 2', '0 2 * * 2-6']);

    const facts = page.locator('.schedules-panel .schedule-facts');
    await expect(facts.nth(0).locator('span')).toHaveText(['Every weekday at 9:00 AM', 'fixture', 'next today']);
    await expect(facts.nth(1).locator('span')).toHaveText(['Every Monday at 9:00 PM', 'fixture', 'next Mon, Jan 19']);
    // This server sends no next run, and the page does not guess one for timing it cannot reckon.
    await expect(facts.nth(2).locator('span')).toHaveText(['Every 15 minutes', 'fixture']);
    await expect(facts.nth(3).locator('span')).toHaveText(['Custom timing', 'fixture']);
    await expect(facts.nth(4).locator('span')).toHaveText(['Every hour, at 20 minutes past', 'fixture', 'next at 7:20 AM']);
    const rows = page.locator('.schedules-panel .schedule-row');
    // The stored cron is inside the row, and only where the sheet has no plain choice for it.
    await rows.nth(0).locator('.schedule-open').click();
    await expect(rows.nth(0).getByRole('heading', { name: 'Recent runs' })).toBeVisible();
    await expect(rows.nth(0).locator('code')).toHaveCount(0);
    await rows.nth(3).locator('.schedule-open').click();
    await expect(rows.nth(3).locator('.schedule-more')).toContainText('Set as cron, in UTC: 0 * * * 1-5');

    // Edit opens on the plain choice that matches the stored cron, or on custom cron.
    const edit = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
    const opened = async (index: number) => {
      await rows.nth(index).getByRole('button', { name: /^More for / }).click();
      await page.getByRole('button', { name: 'Edit', exact: true }).click();
      await expect(edit).toBeVisible();
    };
    const close = async () => { await edit.getByRole('button', { name: 'Cancel', exact: true }).click(); await expect(edit).toHaveCount(0); };
    await opened(0);
    await expect(nativeField(edit.getByLabel('How often'))).toHaveValue('weekdays');
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await expect(edit.locator('.schedule-preview')).toContainText('Next run today at 9:00 AM');
    await close();
    await opened(1);
    await expect(nativeField(edit.getByLabel('How often'))).toHaveValue('weekly');
    await expect(nativeField(edit.getByLabel('Day', { exact: true }))).toHaveValue('1');
    await expect(edit.getByLabel('Time', { exact: true })).toHaveValue('21:00');
    await close();
    await opened(3);
    await expect(nativeField(edit.getByLabel('How often'))).toHaveValue('custom');
    await expect(edit.getByLabel('Cron (UTC)')).toHaveValue('0 * * * 1-5');
  });
});

test.describe('in New York, with the next run the server sends', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });

  test('every running schedule says when it runs next, in the reader\'s time', async ({ page }) => {
    // Thursday, 7:00 AM in New York.
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    await openSchedules(page, [
      row('0 14 * * 1-5', 'named', '2026-01-15T14:00:00Z'),
      row('0 14 * * *', 'moved', '2026-01-16T15:00:00Z'),
      row('20 * * * *', 'hourly', '2026-01-15T12:20:00Z'),
      row('20 19 1 * *', 'monthly', '2026-02-01T19:20:00Z'),
      row('*/20 14-17 * * 1-5', 'often', '2026-01-15T14:00:00Z'),
      row('*/7 * * * *', 'uneven', '2026-01-15T12:07:00Z'),
      // A time that has passed is never called next: the page reckons its own, or says nothing.
      row('0 14 * * *', 'late', '2026-01-15T11:00:00Z'),
      row('5 4 1 * *', 'late-custom', '2026-01-15T11:00:00Z'),
      { ...row('*/20 14-17 * * 1-5', 'paused'), status: 'paused' },
    ]);
    const facts = page.locator('.schedules-panel .schedule-facts');
    const reads = (index: number, words: string[]) => expect(facts.nth(index).locator('span')).toHaveText(words);
    await reads(0, ['Every weekday at 9:00 AM', 'fixture', 'next today']);
    await reads(1, ['Every day at 9:00 AM', 'fixture', 'next tomorrow at 10:00 AM']);
    await reads(2, ['Every hour, at 20 minutes past', 'fixture', 'next at 7:20 AM']);
    await reads(3, ['Custom timing', 'fixture', 'next Sun, Feb 1 at 2:20 PM']);
    await reads(4, ['Every weekday, every 20 minutes from 9:00 AM to 12:40 PM', 'fixture', 'next today at 9:00 AM']);
    await reads(5, ['Custom timing', 'fixture', 'next today at 7:07 AM']);
    await reads(6, ['Every day at 9:00 AM', 'fixture', 'next today']);
    await reads(7, ['Custom timing', 'fixture']);
    await reads(8, ['Every weekday, every 20 minutes from 9:00 AM to 12:40 PM', 'fixture']);
  });

  test('no closed row shows cron, and only certain timing gets words', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const said: [string, string][] = [
      ['* * * * *', 'Every minute'], ['*/30 * * * *', 'Every 30 minutes'], ['*/10 0-23 * * *', 'Every 10 minutes'],
      ['*/15 13-13 * * *', 'Every 15 minutes from 8:00 AM to 8:45 AM'],
      // Weekdays in UTC start and end on another day in New York.
      ['*/15 * * * 1-5', 'Custom timing'], ['*/15 2-6 * * 1-5', 'Custom timing'],
      // The first UTC hours of Tuesday to Saturday are the New York evenings of Monday to Friday.
      ['*/15 1-2 * * 2-6', 'Every weekday, every 15 minutes from 8:00 PM to 9:45 PM'],
      ['*/45 * * * *', 'Custom timing'], ['*/20 6,9 * * 1-5', 'Custom timing'], ['*/20 6-9 1 * *', 'Custom timing'], ['*/20 9-6 * * *', 'Custom timing'], ['0 9 * 1 *', 'Custom timing'],
    ];
    await openSchedules(page, said.map(([cron], index) => row(cron, `said-${index}`)));
    await expect(page.locator('.schedules-panel .schedule-facts bdi:first-child')).toHaveText(said.map(([, words]) => words));
    const panel = page.getByRole('region', { name: 'Schedules', exact: true });
    await expect(panel).not.toContainText('*');
    await expect(panel.locator('[title*="*"]')).toHaveCount(0);
  });
});

test.describe('in Los Angeles, when the UTC day is already the next one', () => {
  test.use({ timezoneId: 'America/Los_Angeles', locale: 'en-US' });

  test('days are the viewer\'s own, and midnight belongs to the day it starts', async ({ page }) => {
    // Thursday, 6:00 PM in Los Angeles; already Friday in UTC.
    await page.clock.setFixedTime(new Date('2026-01-16T02:00:00Z'));
    const posted = await openSchedules(page, [row('0 4 * * 2-6'), row('0 1 * * 2-6', 'over'), row('0 8 * * 1-5', 'midnight'), row('0 8 * * 5', 'friday')]);
    const facts = page.locator('.schedules-panel .schedule-facts');
    await expect(facts.nth(0).locator('span')).toHaveText(['Every weekday at 8:00 PM', 'fixture', 'next today']);
    await expect(facts.nth(1).locator('span')).toHaveText(['Every weekday at 5:00 PM', 'fixture', 'next tomorrow']);
    await expect(facts.nth(2).locator('span')).toHaveText(['Every weekday at 12:00 AM', 'fixture', 'next tomorrow']);
    await expect(facts.nth(3).locator('span')).toHaveText(['Every Friday at 12:00 AM', 'fixture', 'next tomorrow']);
    const sheet = await newSchedule(page);
    await chooseOption(sheet.getByLabel('How often'), 'weekly');
    await chooseOption(sheet.getByLabel('Day', { exact: true }), 'Saturday');
    await sheet.getByLabel('Time', { exact: true }).fill('20:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run Sat, Jan 17 at 8:00 PM, your time (America/Los_Angeles).');
    await create(page);
    await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('00:00');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run tomorrow at 12:00 AM');
    await create(page);
    expect(posted).toEqual(['0 4 * * 0', '0 8 * * 1-5']);
  });
});

test.describe('in New York around a daylight-saving change', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });

  test('the next run after the change is given in the new local time', async ({ page }) => {
    // Friday noon; clocks go forward on Sunday, March 8.
    await page.clock.setFixedTime(new Date('2026-03-06T17:00:00Z'));
    await openSchedules(page, []);
    const sheet = await newSchedule(page);
    await chooseOption(sheet.getByLabel('How often'), 'weekly');
    await chooseOption(sheet.getByLabel('Day', { exact: true }), 'Monday');
    // 9:00 AM is stored with today's offset, so Monday's run comes an hour later on the clock, as the sheet says.
    await expect(sheet.locator('.schedule-preview')).toHaveText('First run Mon, Mar 9 at 10:00 AM, your time (America/New_York). After a daylight-saving change it runs an hour earlier or later.');
  });

  test('the short day of the change still has a tomorrow', async ({ page }) => {
    // Sunday noon, a day of 23 hours.
    await page.clock.setFixedTime(new Date('2026-03-08T16:00:00Z'));
    await openSchedules(page, [row('0 13 * * *')]);
    await expect(page.locator('.schedules-panel .schedule-facts span')).toHaveText(['Every day at 9:00 AM', 'fixture', 'next tomorrow']);
  });
});

test.describe('in India, with a half-hour offset and no daylight saving', () => {
  test.use({ timezoneId: 'Asia/Kolkata', locale: 'en-US' });

  test('an early local time moves to the previous UTC day', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('*/20 6-9 * * *', 'range', '2026-01-16T06:00:00Z'), row('*/20 * * * *', 'all')]);
    // UTC hours start at half past here, so a range of them has no plain reading; every 20 minutes is the same anywhere.
    const facts = page.locator('.schedules-panel .schedule-facts');
    await expect(facts.nth(0).locator('span')).toHaveText(['Custom timing', 'fixture', 'next tomorrow at 11:30 AM']);
    await expect(facts.nth(1).locator('span')).toHaveText(['Every 20 minutes', 'fixture']);
    const sheet = await newSchedule(page);
    await sheet.getByLabel('Time', { exact: true }).fill('03:00');
    await expect(sheet.locator('.schedule-preview')).toHaveText(/^First run tomorrow at 3:00 AM, your time \(Asia\/(Kolkata|Calcutta)\)\.$/);
    await create(page);
    await newSchedule(page);
    await chooseOption(sheet.getByLabel('How often'), 'hourly');
    await expect(sheet.locator('.schedule-preview')).toContainText('First run today at 6:00 PM');
    await create(page);
    await newSchedule(page);
    await chooseOption(sheet.getByLabel('How often'), 'custom');
    await sheet.getByLabel('Cron (UTC)').fill('*/15 * * * *');
    await expect(sheet.locator('.schedule-preview')).toHaveCount(0);
    await create(page);
    expect(posted).toEqual(['30 21 * * 0-4', '30 * * * *', '*/15 * * * *']);
  });
});

test.describe('in UTC', () => {
  test.use({ timezoneId: 'UTC', locale: 'en-US' });

  // A browser set to UTC still reads UTC as the person's own zone, not as a server convention.
  test('the sheet names UTC as your time, and the saved result says when it runs', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-16T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 9 * * 1-5'), row('*/15 * * * 1-5', 'often')]);
    await expect(page.locator('.schedules-panel .schedule-facts').nth(1)).toContainText('Every weekday, every 15 minutes');
    // It is Friday afternoon, so the next weekday run is on Monday.
    await expect(page.locator('.schedules-panel .schedule-facts').first()).toContainText('next Mon, Jan 19');
    const sheet = await newSchedule(page);
    await expect(sheet.locator('.schedule-preview')).toHaveText('First run Mon, Jan 19 at 9:00 AM, your time (UTC).');
    await create(page);
    await expect(page.getByText('Schedule created. It runs every weekday at 9:00 AM.', { exact: true })).toBeVisible();
    expect(posted).toEqual(['0 9 * * 1-5']);
  });

  test('New schedule keeps what was typed when it is closed or the server refuses it', async ({ page }) => {
    await openSchedules(page, []);
    await expect(page.getByText('Nothing repeats yet.', { exact: false })).toBeVisible();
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
