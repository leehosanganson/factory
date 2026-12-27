import { nativeField } from './controls.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Repeat on a schedule: a finished request carries its project and first task to New schedule.
// The thread and job responses are mocked so the result is fixed; the schedule create call is caught.
const threadID = 'repeat-schedule-thread';
const created = '2026-01-01T12:00:00Z';
const firstTask = 'Write a short summary of this week\'s changes in notes/weekly.md.';

async function openResult(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }, role: 'operator' | 'submitter', jobs: Record<string, unknown>[]) {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const full = jobs.map((job, index) => ({ id: `repeat-job-${index}`, status: 'succeeded', created_at: created, updated_at: created, reply: 'Done.', verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] }, ...job }));
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: full } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const card = page.locator(`[data-thread-id="${threadID}"]`);
  await expect(card).toBeVisible();
  await card.click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

test.describe('in London in summer', () => {
  test.use({ timezoneId: 'Europe/London', locale: 'en-US' });

  // The schedule is kept at the person's own time, with their zone.
  test('the operator repeats a finished request on a schedule from its result', async ({ page }, testInfo) => {
    await page.clock.setFixedTime(new Date('2026-07-01T12:00:00Z'));
    await openResult(page, testInfo, 'operator', [
      { specification: { repository: 'fixture', task: firstTask } },
      { specification: { repository: 'fixture', task: 'Make it shorter.' } },
    ]);
    await page.locator('.peek-actions').getByRole('button', { name: 'More actions', exact: true }).click();
    await page.getByRole('button', { name: 'Repeat on a schedule', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
    const sheet = page.getByRole('dialog', { name: 'New schedule', exact: true });
    await expect(sheet).toBeVisible();
    await expect(page.locator('#schedule-repeat').getByRole('radio', { name: 'Days', exact: true })).toBeFocused();
    await expect(nativeField(page.locator('#schedule-repository'))).toHaveValue('fixture');
    await expect(page.locator('#schedule-task')).toHaveValue(firstTask);
    await expect(sheet.getByRole('group', { name: 'Days', exact: true }).getByRole('button', { pressed: true })).toHaveCount(5);

    let posted: { cron?: string; time_zone?: string; repository?: string; task?: string } = {};
    await page.route('**/ui/api/v1/schedules', (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      posted = route.request().postDataJSON() as typeof posted;
      return route.fulfill({ json: { schedule: { id: 'repeat-schedule' } } });
    });
    for (const day of ['Saturday', 'Sunday']) await sheet.getByRole('button', { name: day, exact: true }).click();
    await expect(sheet.getByLabel('Time', { exact: true })).toHaveValue('09:00');
    await page.getByRole('button', { name: 'Create schedule', exact: true }).click();
    await expect(page.getByText('Schedule created. It runs every day at 9:00 AM.', { exact: true })).toBeVisible();
    expect(posted.repository).toBe('fixture');
    expect(posted.task).toBe(firstTask);
    expect(posted.cron).toBe('0 9 * * *');
    expect(posted.time_zone).toBe('Europe/London');
    await expect(sheet).toBeHidden();
    // The request was used once, so the next schedule starts empty.
    await page.getByRole('button', { name: 'New schedule', exact: true }).click();
    await expect(page.locator('#schedule-task')).toHaveValue('');
  });
});

test('a teammate does not see Repeat on a schedule', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'submitter', [{ specification: { repository: 'fixture', task: firstTask } }]);
  await page.locator('.peek-actions').getByRole('button', { name: 'More actions', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Save for reuse', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Repeat on a schedule', exact: true })).toHaveCount(0);
});

test('a failed request has no Repeat on a schedule', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', [{ status: 'failed', specification: { repository: 'fixture', task: firstTask } }]);
  await page.locator('.peek-actions').getByRole('button', { name: 'More actions', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Close ticket', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Repeat on a schedule', exact: true })).toHaveCount(0);
});
