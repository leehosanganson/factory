import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

const scheduleID = 'fixture-schedule-run';
const occurrence = '2025-01-01T00:00:00Z';

test('operator opens the recorded outcome from a scheduled run', async ({ page }) => {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();

  const schedule = page.getByRole('region', { name: 'Schedules' }).getByRole('article').filter({
    has: page.locator(`.schedule-id[title="${scheduleID}"]`),
  });
  const shown = await page.evaluate((value) => new Date(value).toLocaleString(), occurrence);
  const run = schedule.getByRole('listitem').filter({ hasText: shown });
  await expect(run.getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 });

  const runsResponse = await page.request.get(`${fixture.url}/ui/api/v1/schedules/${scheduleID}/runs?limit=5`);
  expect(runsResponse.ok()).toBe(true);
  const { runs } = await runsResponse.json() as { runs: { occurrence_at: string; job_id: string; status: string }[] };
  const recordedRun = runs.find((entry) => entry.occurrence_at === occurrence);
  if (!recordedRun) throw new Error(`Controller did not record the ${occurrence} run`);
  expect(recordedRun.status).toBe('succeeded');
  const jobID = recordedRun.job_id;
  const detail = page.getByRole('region', { name: `Job ${jobID}`, exact: true });
  await expect(detail).toHaveCount(0);
  const jobResponse = page.waitForResponse((response) => response.request().method() === 'GET'
    && response.url() === new URL(`/ui/api/v1/jobs/${jobID}`, fixture.url).href);
  await run.getByRole('link', { name: `Open job ${jobID}`, exact: true }).click();
  const response = await jobResponse;
  expect(response.ok()).toBe(true);
  expect(await response.json()).toMatchObject({
    id: jobID,
    status: 'succeeded',
    verification: { checks: [{ name: 'check-01', outcome: 'passed' }] },
  });

  await expect(detail.getByRole('heading', { name: `Job ${jobID}`, exact: true })).toBeVisible();
  await expect(detail.getByText('succeeded', { exact: true })).toBeVisible();
  await expect(detail.getByText('Check 1: passed', { exact: true })).toBeVisible();
});

test('operator runs a schedule now once and sees the new run under Recent runs', async ({ page }) => {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
  const runNow = schedule.getByRole('button', { name: 'Run now', exact: true });
  await runNow.dblclick();
  await expect(runNow).toBeDisabled();
  await expect(page.locator('.notice')).toHaveText('Run started now. It appears under Recent runs.');
  await page.waitForTimeout(200);
  expect(runRequests).toBe(1);

  const added = (await jobIDs()).filter((id) => !before.includes(id));
  expect(added).toHaveLength(1);
  await expect(schedule.getByRole('link', { name: `Open job ${added[0]}`, exact: true })).toBeVisible({ timeout: 20_000 });
});
