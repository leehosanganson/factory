import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const scheduleID = 'fixture-schedule-run';
const occurrence = '2025-01-01T00:00:00Z';

test('a scheduled run ends as a ticket to review, in the Inbox and on its schedule', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();

  const schedule = page.getByRole('region', { name: 'Schedules' }).getByRole('article').filter({
    has: page.locator(`.schedule-id[title="${scheduleID}"]`),
  });
  await schedule.locator('.schedule-open').click();
  const shown = await page.evaluate((value) => new Date(value).toLocaleString(), occurrence);
  const run = schedule.getByRole('listitem').filter({ has: page.locator(`[title="${shown}"]`) });
  await expect(run.getByText('Ready to review', { exact: true })).toBeVisible({ timeout: 20_000 });

  const runsResponse = await page.request.get(`${fixture.url}/ui/api/v1/schedules/${scheduleID}/runs?limit=5`);
  expect(runsResponse.ok()).toBe(true);
  const { runs } = await runsResponse.json() as { runs: { occurrence_at: string; job_id: string; thread_id: string; status: string; state: string }[] };
  const recordedRun = runs.find((entry) => entry.occurrence_at === occurrence);
  if (!recordedRun) throw new Error(`Controller did not record the ${occurrence} run`);
  expect(recordedRun).toMatchObject({ status: 'succeeded', state: 'review' });

  await expect(schedule.getByRole('link', { name: 'Review open ticket' })).toHaveAttribute('href', '#request/' + recordedRun.thread_id);
  // The run leads to its ticket, which is reviewed like any other ticket.
  await run.getByRole('link', { name: /^Open ticket from / }).click();
  await expect(page).toHaveURL(new RegExp(`#request/${recordedRun.thread_id}$`));
  const ticket = page.getByRole('dialog', { name: 'Ticket review' });
  await expect(ticket.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
  await expect(ticket.getByRole('button', { name: 'Approve', exact: true })).toBeVisible();

  // Its owner is told, and the Inbox opens the same ticket.
  await page.goto(`${fixture.url}/ui#inbox-title`);
  await page.getByRole('region', { name: 'Needs you', exact: true }).getByRole('button', { name: /^Review: Change RELEASE_LABEL/ }).last().click();
  await expect(page).toHaveURL(new RegExp(`#request/${recordedRun.thread_id}`));
});

test('operator runs a schedule now once and gets a ticket under Recent runs', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const runsURL = `${fixture.url}/ui/api/v1/schedules/${scheduleID}/runs?limit=5`;
  const jobIDs = async () => {
    const response = await page.request.get(runsURL);
    expect(response.ok()).toBe(true);
    const { runs } = await response.json() as { runs: { job_id: string }[] };
    return runs.map((entry) => entry.job_id);
  };
  let runRequests = 0;
  await page.route(`**/ui/api/v1/schedules/${scheduleID}/run`, async (route) => {
    if (route.request().method() === 'POST') {
      runRequests += 1;
      await new Promise((resolve) => setTimeout(resolve, 800));
    }
    await route.continue();
  });

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();

  const schedule = page.getByRole('region', { name: 'Schedules' }).getByRole('article').filter({
    has: page.locator(`.schedule-id[title="${scheduleID}"]`),
  });
  // The runs list needs the signed-in session cookie.
  const before = await jobIDs();
  const more = schedule.getByRole('button', { name: /^More for / });
  await more.click();
  await page.getByRole('button', { name: 'Run now', exact: true }).click();
  await expect(more).toBeDisabled();
  await expect(page.locator('.action-toast')).toHaveText('Ticket created.');
  await page.waitForTimeout(200);
  expect(runRequests).toBe(1);

  const added = (await jobIDs()).filter((id) => !before.includes(id));
  expect(added).toHaveLength(1);
  const run = schedule.locator(`[data-job-id="${added[0]}"]`);
  await expect(run).toBeVisible({ timeout: 20_000 });
  await expect(run).toHaveAccessibleName(/^Open ticket from /);
});
