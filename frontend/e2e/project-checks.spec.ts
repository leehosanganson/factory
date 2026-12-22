import { visitSettings } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Project check presets: the operator can tell Factory how to check a project from an unchecked result.
// The thread, job and preset API are mocked so each state is fixed.
const threadID = 'project-checks-thread';
const created = '2026-01-01T12:00:00Z';
const unchecked = 'Factory found no tests or checks to run in this project.';
const checkButton = 'Tell Factory how to check this project';

async function openResult(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }, role: 'operator' | 'submitter', job: Record<string, unknown>, preset = 'automatic', failReads = false, boardCheck?: { check: string; pill: string }) {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created, ...(boardCheck ? { check: boardCheck.check } : {}) };
  const saved = { current: preset };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [{ id: 'project-checks-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: 'Write notes.' }, reply: 'Done.', ...job }] } }));
  await page.route('**/ui/api/v1/projects/*/checks', async (route) => {
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON() as { preset: string };
      saved.current = body.preset;
    }
    await route.fulfill({ json: { preset: saved.current } });
  });
  // Reads fail until the test sets reads.fail to false. Settings reads the same path from more than one place, so a
  // fixed number of failures would depend on timing. Registered after the route above, so it answers first.
  const reads = { fail: failReads };
  await page.route('**/ui/api/v1/projects/*/checks', (route) => (reads.fail && route.request().method() === 'GET'
    ? route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } })
    : route.fallback()));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const card = page.locator(`[data-thread-id="${threadID}"]`);
  await expect(card).toBeVisible();
  if (boardCheck) await expect(card.locator('xpath=ancestor::article[1]').locator('.ticket-label').getByRole('img', { name: boardCheck.pill, exact: true })).toBeVisible();
  await card.click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  return reads;
}

test('the operator sees the check choice on an unchecked result and saves a preset', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: [unchecked] } }, 'automatic', false, { check: 'not_checked', pill: 'Not checked' });
  await expect(page.locator('.check-headline')).toHaveText('Finished, but not checked: no tests or checks ran.');
  const open = page.getByRole('button', { name: checkButton, exact: true });
  await expect(open).toBeVisible();
  await open.click();
  await expect(page.getByRole('radio', { name: /Check the website's pages and links/ })).toBeVisible();
  await page.getByRole('radio', { name: /Check the website's pages and links/ }).check();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('.project-checks-status')).toHaveText('Saved. Factory will use this for future requests in this project. This result stays as it is.');
});

test('the operator can ask Factory to check an unchecked result before the project check choice', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: [unchecked] } });
  await expect(page.locator('.check-next')).toContainText('If you are unsure, ask Factory to check this work.');
  const ask = page.getByRole('button', { name: 'Ask Factory to check this work', exact: true });
  await expect(ask).toBeVisible();
  await expect(ask).toHaveClass(/secondary/);
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveClass(/secondary/);
  const askBox = await ask.boundingBox();
  const choiceBox = await page.getByRole('button', { name: checkButton, exact: true }).boundingBox();
  expect(askBox && choiceBox && askBox.y < choiceBox.y).toBe(true);
  let posted: { repository?: string; task?: string } = {};
  await page.route(`**/ui/api/v1/threads/${threadID}/jobs`, async (route) => {
    posted = route.request().postDataJSON() as { repository?: string; task?: string };
    await route.fulfill({ json: { job: { id: 'project-checks-followup' }, replayed: false } });
  });
  await ask.click();
  await expect(page.getByText('Follow-up sent. It appears below.', { exact: true })).toBeVisible();
  expect(posted).toEqual({ repository: 'fixture', task: 'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.' });
});

test('a choice that cannot be read says so, and Try again reads it', async ({ page }, testInfo) => {
  const reads = await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: [unchecked] } }, 'automatic', true);
  await page.getByRole('button', { name: checkButton, exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Factory could not read the current choice.' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled();
  reads.fail = false;
  await page.locator('.project-checks-panel').getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('radio', { name: /Check the website's pages and links/ })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Factory could not read the current choice.' })).toHaveCount(0);
});

test('a teammate does not see the check choice on an unchecked result', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'submitter', { verification: { checks: [], limitations: [unchecked] } });
  await expect(page.locator('.check-headline')).toHaveText('Finished, but not checked: no tests or checks ran.');
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveCount(0);
});

test('a result the operator chose not to check reads as a choice, not a warning', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: ['You chose to check this project yourself.'] } }, 'none');
  await expect(page.locator('.check-headline')).toHaveText('Finished. You chose to check this project yourself, so Factory ran no checks.');
  await expect(page.locator('.check-headline')).not.toHaveClass(/unchecked/);
  await expect(page.getByText('You can change this in Settings.', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: checkButton, exact: true })).toHaveCount(0);
});

test('a website check that failed names the first problem in plain words', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'submitter', { verification: { checks: [{ name: 'website', outcome: 'failed', detail: 'about.html links to images/team.jpg, which is missing.' }], limitations: [] } });
  await expect(page.locator('.check-headline')).toHaveText('Finished, but not every check passed. Look at the problem below before you use this.');
  await expect(page.getByText('Website pages and links', { exact: false })).toBeVisible();
  await expect(page.locator('.check-detail')).toHaveText('about.html links to images/team.jpg, which is missing.');
});

test('a website check that passed says so in plain words', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'submitter', { verification: { checks: [{ name: 'website', outcome: 'passed' }], limitations: [] } });
  await expect(page.locator('.check-headline')).toHaveCount(0);
  await expect(page.locator('.safe-outcome').getByText('Website pages and links passed.', { exact: true })).toBeVisible();
});

test('cancelling a settings change closes the form and returns focus to its button', async ({ page }, testInfo) => {
  await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: [unchecked] } });
  await visitSettings(page, 'checks');
  const change = page.getByRole('button', { name: 'Change how Factory checks fixture', exact: true });
  await change.click();
  await expect(page.getByRole('radio', { name: /Automatic/ })).toBeVisible();
  await expect(page.getByRole('radio', { name: /Automatic/ })).toBeFocused();
  await expect(change).toHaveCount(0);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.getByRole('radio', { name: /Automatic/ })).toHaveCount(0);
  await expect(change).toBeFocused();
});

test('a current choice that cannot be read in Settings says so, and Try again reads it', async ({ page }, testInfo) => {
  const reads = await openResult(page, testInfo, 'operator', { verification: { checks: [], limitations: [unchecked] } }, 'automatic', true);
  await visitSettings(page, 'checks');
  const notice = page.locator('[data-message="note"]').filter({ hasText: 'Factory could not read the current choice.' });
  await expect(notice).toBeVisible();
  reads.fail = false;
  await notice.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(notice).toHaveCount(0);
  await expect(page.locator('.project-checks-current').filter({ hasText: 'Currently:' }).first()).toBeVisible();
});
