import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Repeat on a schedule: a finished request carries its project and first task to the schedule form.
// The thread and job responses are mocked so the result is fixed; the schedule create call is caught.
const threadID = 'repeat-schedule-thread';
const created = '2026-01-01T12:00:00Z';
const firstTask = 'Write a short summary of this week\'s changes in notes/weekly.md.';

async function openResult(page: Page, testInfo: { config: { metadata: Record<string, unknown> } }, role: 'operator' | 'submitter', jobs: Record<string, unknown>[]) {
  const runtimeFile = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

test.describe('in London in summer', () => {
  test.use({ timezoneId: 'Europe/London', locale: 'en-US' });

  // The saved result reads in the person's own time; the server still receives UTC cron.
  test('the operator repeats a finished request on a schedule from its result', async ({ page }, testInfo) => {
    await page.clock.setFixedTime(new Date('2026-07-01T12:00:00Z'));
    await openResult(page, testInfo, 'operator', [
      { specification: { repository: 'fixture', task: firstTask } },
      { specification: { repository: 'fixture', task: 'Make it shorter.' } },
    ]);
    await page.getByRole('button', { name: 'Repeat on a schedule', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Tasks and schedules', exact: true })).toBeVisible();
    await expect(page.getByText('Filled in from your request. Choose how often it runs, then select Create schedule.', { exact: true })).toBeVisible();
    await expect(page.locator('#schedule-repeat')).toBeFocused();
    await expect(page.locator('#schedule-repository')).toHaveValue('fixture');
    await expect(page.locator('#schedule-task')).toHaveValue(firstTask);

    let posted: { cron?: string; repository?: string; task?: string } = {};
    await page.route('**/ui/api/v1/schedules', (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      posted = route.request().postDataJSON() as typeof posted;
      return route.fulfill({ json: { schedule: { id: 'repeat-schedule' } } });
    });
    await page.locator('#schedule-repeat').selectOption('daily');
    await expect(page.getByLabel('Time (your time zone: Europe/London)')).toHaveValue('09:00');
    await page.getByRole('button', { name: 'Create schedule', exact: true }).click();
    await expect(page.getByText('Schedule created. It runs every day at 9:00 AM (your time zone: Europe/London).', { exact: true })).toBeVisible();
    expect(posted.repository).toBe('fixture');
    expect(posted.task).toBe(firstTask);
    expect(posted.cron).toBe('0 8 * * *');
    await expect(page.locator('.schedule-prefill')).toHaveCount(0);
    await expect(page.locator('#schedule-task')).toHaveValue('');
  });
});

test('a teammate does not see Repeat on a schedule', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'submitter', [{ specification: { repository: 'fixture', task: firstTask } }]);
  await expect(page.getByRole('button', { name: 'Save for reuse', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Repeat on a schedule', exact: true })).toHaveCount(0);
});

test('a failed request has no Repeat on a schedule', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', [{ status: 'failed', specification: { repository: 'fixture', task: firstTask } }]);
  await expect(page.getByRole('button', { name: 'Repeat on a schedule', exact: true })).toHaveCount(0);
});
