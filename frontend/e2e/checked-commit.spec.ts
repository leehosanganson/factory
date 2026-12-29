import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const commit = 'a936e4b' + '1'.repeat(33);
const pull = { url: 'https://github.com/example/site/pull/3', number: 3, commit, review: { state: 'waiting', base: 'main' }, can_merge: true };
const checked = `https://github.com/example/site/commit/${commit}`;

test('an open merge request points to the older run, not the new tip', async ({ page }) => {
  const url = 'https://gitlab.example/team/sub/site/-/merge_requests/3';
  const mock = await openReview(page, { jobs: [result({ pull_request: { number: 3, url, commit, head: 'ccd1122' } })] });
  await expect(review(page).getByText(/Merge request now at ccd1122/)).toBeVisible();
  await review(page).getByRole('button', { name: /Project tests passed/ }).click();
  await expect(review(page).getByRole('link', { name: 'Factory checks: a936e4b' })).toHaveAttribute('href', 'https://gitlab.example/team/sub/site/-/commit/' + commit);
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  expect(mock.merges).toBe(0);
});

test('without checks the link names the run, not a pass', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: pull, verification: { checks: [] } })] });
  await review(page).getByText('Details', { exact: true }).click();
  await expect(review(page).getByRole('link', { name: 'Run commit: a936e4b' })).toHaveAttribute('href', checked);
  await expect(review(page).getByText('Not checked', { exact: true })).toBeVisible();
});

test('an older server still names the missing step among thirty checks', async ({ page }) => {
  const checks = Array.from({ length: 30 }, (_, i) => ({ name: 'check-' + (i + 1), outcome: i === 29 ? 'not_run' : 'passed' }));
  await openReview(page, { jobs: [result({ verification: { checks } })] });
  const mark = review(page).getByRole('button', { name: /Project check 30 did not run/ });
  await expect(mark).toHaveText('Project check 30 did not run');
  await expect(review(page).locator('.run-commit')).toHaveCount(0);
  await mark.click();
  await expect(review(page).getByText('25 more checks')).toBeVisible();
});

test('the list distinguishes running, skipped and canceled checks on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const checks = [
    { name: 'tests', outcome: 'running' }, { name: 'lint', outcome: 'skipped' },
    { name: 'build', outcome: 'canceled' }, { name: 'long'.repeat(50), outcome: 'passed' },
  ];
  await openReview(page, { jobs: [result({ pull_request: pull, verification: { checks } })] });
  await review(page).getByRole('button', { name: '3 of 4 not finished' }).click();
  const list = review(page).locator('.check-results');
  await expect(list).toContainText('Project tests are still running');
  await expect(list).toContainText('Project lint check was skipped');
  await expect(list).toContainText('Project build was canceled');
  expect(await list.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

for (const failed of [false, true]) test(`missing commit instructions stay with the result, failed follow-up: ${failed}`, async ({ page }) => {
  const jobs = [result({ pull_request: { ...pull, commit: undefined, can_merge: false } })];
  if (failed) jobs.push(result({ id: 'run-2', status: 'failed', reply: 'The second try stopped.', pull_request: undefined, changes: undefined, verification: undefined }));
  await openReview(page, { jobs, thread: failed ? { outcome: 'failed', failure_reason: 'The agent stopped.' } : {} });
  const instructions = review(page).getByText(/Factory cannot show the recorded commit.*GitHub.*operator.*close/i);
  await expect(instructions).toBeVisible();
  await expect(review(page).getByRole('listitem').filter({ hasText: 'Changed the greeting.' })).toContainText('Factory cannot show the recorded commit');
  await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
});

for (const [name, review_state, followUp] of [
  ['a reviewer asked for changes', 'changes_requested', { status: 'failed' }],
  ['the follow-up is still stopping', 'waiting', { status: 'running', stopping: true }],
] as const) test(`no instruction to merge while ${name}`, async ({ page }) => {
  const jobs = [
    result({ pull_request: { ...pull, commit: undefined, can_merge: false, review: { ...pull.review, state: review_state } } }),
    result({ id: 'run-2', reply: '', pull_request: undefined, changes: undefined, verification: undefined, ...followUp }),
  ];
  await openReview(page, { jobs, thread: { outcome: followUp.status === 'failed' ? 'failed' : 'stopped' } });
  await expect(review(page).getByRole('listitem').filter({ hasText: 'Changed the greeting.' })).toBeVisible();
  await expect(review(page).getByText('Factory cannot show the recorded commit')).toHaveCount(0);
});

for (const width of [320, 390]) for (const status of ['Not checked', 'Checks off']) {
  test(`a changed head overrides stale merge permission and preserves ${status} at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const limitations = status === 'Checks off' ? ['You chose to check this project yourself.'] : [];
    const pull_request = { ...pull, head: 'ccd1122', can_merge: true };
    await openReview(page, { jobs: [result({ pull_request, verification: { checks: [], limitations } })] });
    const row = review(page).getByRole('region', { name: 'Decision', exact: true });
    await expect(row.getByText('Pull request now at ccd1122')).toBeVisible();
    await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
    expect(await row.ariaSnapshot()).toContain(status);
    expect((await row.getByText(status, { exact: true }).boundingBox())!.width).toBeLessThanOrEqual(1);
  });
}

test('a projects folder can be approved again after a branch change', async ({ page }) => {
  const mock = await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { project: 'site', branch: 'factory/x', can_approve: true } })] });
  await page.route('**/threads/*/merge', route => route.fulfill({ status: 409, json: { error: { code: 'branch_changed', message: 'Review the branch and approve again.' } } }), { times: 1 });
  const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
  await approve.click();
  await expect(review(page).getByText('Review the branch and approve again.')).toBeVisible();
  await approve.click();
  await expect.poll(() => mock.merges).toBe(1);
});

for (const [width, height] of [[320, 844], [390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
  for (const moved of [false, true]) test(`compact decision at ${width}, changed head: ${moved}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const name = 'Integration'.repeat(12);
    const verification = { checks: [{ name, outcome: 'not_completed' }, { name: 'tests', outcome: 'passed' }] };
    const pull_request = moved ? { ...pull, head: 'ccd1122', can_merge: false } : pull;
    const mock = await openReview(page, { jobs: [result({ pull_request, verification })] });
    const row = review(page).getByRole('region', { name: 'Decision', exact: true });
    await expect(row).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    expect((await row.boundingBox())!.height).toBeLessThan(width < 560 ? 125 : 66);
    expect(await row.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    await expect(row.getByRole('button', { name: 'Send back' })).toBeInViewport();
    await expect(row.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(moved ? 0 : 1);
    await expect(row.getByText('Pull request now at ccd1122')).toHaveCount(moved ? 1 : 0);
    const link = row.getByRole('link', { name: 'Factory checks: a936e4b' });
    await expect(link).toHaveCount(0);
    const mark = row.getByRole('button', { name: new RegExp(name + ' did not finish') });
    await mark.press('Enter');
    await expect(row.locator('.check-results')).toContainText(name);
    await expect(link).toHaveAttribute('href', checked);
    await expect(link).toBeInViewport();
    await mark.press('Enter');
    await review(page).getByText('Details', { exact: true }).click();
    await expect(review(page).locator('.technical-details').getByRole('link', { name: 'Factory checks: a936e4b' })).toHaveAttribute('href', checked);
    expect(mock.merges).toBe(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  });
}
