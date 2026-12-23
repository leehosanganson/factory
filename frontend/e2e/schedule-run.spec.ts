import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const scheduleID = 'fixture-schedule-run';
const occurrence = '2025-01-01T00:00:00Z';

test('operator opens the recorded outcome from a scheduled run', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();

  const schedule = page.getByRole('region', { name: 'Schedules' }).getByRole('article').filter({
    has: page.locator(`.schedule-id[title="${scheduleID}"]`),
  });
  await schedule.locator('.schedule-open').click();
  const shown = await page.evaluate((value) => new Date(value).toLocaleString(), occurrence);
  const run = schedule.getByRole('listitem').filter({ has: page.locator(`[title="${shown}"]`) });
  await expect(run.getByText('Done', { exact: true })).toBeVisible({ timeout: 20_000 });

  const runsResponse = await page.request.get(`${fixture.url}/ui/api/v1/schedules/${scheduleID}/runs?limit=5`);
  expect(runsResponse.ok()).toBe(true);
  const { runs } = await runsResponse.json() as { runs: { occurrence_at: string; job_id: string; status: string }[] };
  const recordedRun = runs.find((entry) => entry.occurrence_at === occurrence);
  if (!recordedRun) throw new Error(`Controller did not record the ${occurrence} run`);
  expect(recordedRun.status).toBe('succeeded');
  const jobID = recordedRun.job_id;
  const detail = page.locator('#detail');
  await expect(detail).toHaveCount(0);
  const jobResponse = page.waitForResponse((response) => response.request().method() === 'GET'
    && response.url() === new URL(`/ui/api/v1/jobs/${jobID}`, fixture.url).href);
  await schedule.locator(`[data-job-id="${jobID}"]`).click();
  const response = await jobResponse;
  expect(response.ok()).toBe(true);
  expect(await response.json()).toMatchObject({
    id: jobID,
    status: 'succeeded',
    verification: { checks: [{ name: 'check-01', outcome: 'passed' }] },
  });

  await expect(detail.getByRole('heading', { level: 2 })).toBeVisible();
  await expect(detail.getByText('Done', { exact: true })).toBeVisible();
  await expect(detail.getByText('Project check 1: passed', { exact: true })).toBeVisible();
  // Closing the details returns to the run that opened them.
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(detail).toHaveCount(0);
  await expect(schedule.locator(`[data-job-id="${jobID}"]`)).toBeFocused();
});

test('operator runs a schedule now once and sees the new run under Recent runs', async ({ page }) => {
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
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();

  const schedule = page.getByRole('region', { name: 'Schedules' }).getByRole('article').filter({
    has: page.locator(`.schedule-id[title="${scheduleID}"]`),
  });
  // The runs list needs the signed-in session cookie.
  const before = await jobIDs();
  const more = schedule.getByRole('button', { name: /^More for / });
  await more.click();
  await page.getByRole('button', { name: 'Run now', exact: true }).click();
  await expect(more).toBeDisabled();
  await expect(page.locator('.action-toast')).toHaveText('Run started now. It appears under Recent runs.');
  await page.waitForTimeout(200);
  expect(runRequests).toBe(1);

  const added = (await jobIDs()).filter((id) => !before.includes(id));
  expect(added).toHaveLength(1);
  await expect(schedule.locator(`[data-job-id="${added[0]}"]`)).toBeVisible({ timeout: 20_000 });
});
