import { chooseOption, nativeField } from './controls.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Schedules are chosen in plain words in the viewer's own time and stored as UTC cron.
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

async function create(page: Page) {
  await chooseOption(page.getByLabel('Project', { exact: true }).last(), 'fixture');
  await page.locator('#schedule-task').fill('Check the links on the site.');
  await page.getByRole('button', { name: 'Create schedule' }).click();
  await expect(page.getByText(/^Schedule created\. It runs .+\.$/)).toBeVisible();
  // The toast from an earlier create may still show, so wait for this create to reset the form.
  await expect(page.locator('#schedule-task')).toHaveValue('');
}

const row = (cron: string, id = 'listed') => ({ id, status: 'active', cron, revision: 1 });

test.describe('in New York in winter', () => {
  test.use({ timezoneId: 'America/New_York', locale: 'en-US' });

  test('plain choices become UTC cron, and stored cron reads in local time', async ({ page }, testInfo) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 14 * * 1-5'), row('0 2 * * 2', 'weekly'), row('*/15 * * * *', 'custom'), row('0 * * * 1-5', 'hourly-weekdays')]);
    const form = page.locator('.schedule-form').first();
    await expect(nativeField(form.getByLabel('How often'))).toHaveValue('weekdays');
    await expect(form.getByLabel('Time (your time zone: America/New_York)')).toHaveValue('09:00');
    await expect(form.locator('.schedule-preview')).toContainText('Runs: Every weekday (Monday to Friday) at 9:00 AM (your time zone: America/New_York).');
    await expect(form.locator('.schedule-preview')).toContainText('after a daylight-saving change');
    await create(page);
    await chooseOption(form.getByLabel('How often'), 'weekly');
    await chooseOption(form.getByLabel('Day'), 'Monday');
    await form.getByLabel('Time (your time zone: America/New_York)').fill('21:00');
    await create(page);
    await form.getByLabel('Time (your time zone: America/New_York)').fill('21:00');
    await create(page);
    expect(posted).toEqual(['0 14 * * 1-5', '0 2 * * 2', '0 2 * * 2-6']);

    const rows = page.locator('.schedule-row');
    await expect(rows.nth(0)).toContainText('Every weekday (Monday to Friday) at 9:00 AM (your time zone: America/New_York)');
    await expect(rows.nth(1)).toContainText('Every Monday at 9:00 PM (your time zone: America/New_York)');
    await expect(rows.nth(2)).toContainText('Custom timing');
    await expect(rows.nth(2).locator('h3')).toHaveAttribute('title', 'Stored as */15 * * * * (UTC)');
    await expect(page.getByText('Cron (UTC)')).toHaveCount(0);
    await expect(rows.nth(3)).toContainText('Custom timing');
    await expect(rows.nth(3).locator('h3')).toHaveAttribute('title', 'Stored as 0 * * * 1-5 (UTC)');
    await page.getByRole('region', { name: 'Schedules' }).screenshot({ path: testInfo.outputPath('schedules.png') });
    await chooseOption(form.getByLabel('How often'), 'weekly');
    await form.screenshot({ path: testInfo.outputPath('schedule-form-weekly.png') });
    await chooseOption(form.getByLabel('How often'), 'weekdays');

    // Edit opens on the plain choice that matches the stored cron, or on custom cron.
    const opened = async (index: number) => { await rows.nth(index).getByRole('button', { name: 'Edit' }).click(); return rows.nth(index).getByRole('form'); };
    const weekdays = await opened(0);
    await expect(nativeField(weekdays.getByLabel('How often'))).toHaveValue('weekdays');
    await expect(weekdays.getByLabel('Time (your time zone: America/New_York)')).toHaveValue('09:00');
    const weekly = await opened(1);
    await expect(nativeField(weekly.getByLabel('How often'))).toHaveValue('weekly');
    await expect(nativeField(weekly.getByLabel('Day'))).toHaveValue('1');
    await expect(weekly.getByLabel('Time (your time zone: America/New_York)')).toHaveValue('21:00');
    const hourlyWeekdays = await opened(3);
    await expect(nativeField(hourlyWeekdays.getByLabel('How often'))).toHaveValue('custom');
    await expect(hourlyWeekdays.getByLabel('Cron (UTC)')).toHaveValue('0 * * * 1-5');
  });
});

test.describe('in India, with a half-hour offset and no daylight saving', () => {
  test.use({ timezoneId: 'Asia/Kolkata', locale: 'en-US' });

  test('an early local time moves to the previous UTC day', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, []);
    const form = page.locator('.schedule-form').first();
    await form.getByLabel(/^Time \(your time zone: Asia\/(Kolkata|Calcutta)\)$/).fill('03:00');
    await expect(form.locator('.schedule-preview')).toHaveText(/^Runs: Every weekday \(Monday to Friday\) at 3:00 AM \(your time zone: Asia\/(Kolkata|Calcutta)\)\.$/);
    await create(page);
    await chooseOption(form.getByLabel('How often'), 'hourly');
    await expect(form.locator('.schedule-preview')).toHaveText('Runs: Every hour, on the hour.');
    await create(page);
    await chooseOption(form.getByLabel('How often'), 'custom');
    await form.getByLabel('Cron (UTC)').fill('*/15 * * * *');
    await create(page);
    expect(posted).toEqual(['30 21 * * 0-4', '30 * * * *', '*/15 * * * *']);
  });
});

test.describe('in UTC', () => {
  test.use({ timezoneId: 'UTC', locale: 'en-US' });

  // A browser set to UTC still reads UTC as the person's own zone, not as a server convention.
  test('the label, the run description and the saved result name UTC as your time zone', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-01-15T12:00:00Z'));
    const posted = await openSchedules(page, [row('0 9 * * 1-5')]);
    const form = page.locator('.schedule-form').first();
    await expect(form.getByLabel('Time (your time zone: UTC)')).toHaveValue('09:00');
    await expect(form.locator('.schedule-preview')).toHaveText('Runs: Every weekday (Monday to Friday) at 9:00 AM (your time zone: UTC).');
    await expect(page.locator('.schedule-row').first()).toContainText('Every weekday (Monday to Friday) at 9:00 AM (your time zone: UTC)');
    await create(page);
    await expect(page.getByText('Schedule created. It runs every weekday (Monday to Friday) at 9:00 AM (your time zone: UTC).', { exact: true })).toBeVisible();
    expect(posted).toEqual(['0 9 * * 1-5']);
  });
});
