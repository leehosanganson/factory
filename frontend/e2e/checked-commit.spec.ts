import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const commit = 'a936e4b' + '1'.repeat(33);
const pull = { url: 'https://github.com/example/site/pull/3', number: 3, commit, review: { state: 'waiting', base: 'main' }, can_merge: true };
const checked = `https://github.com/example/site/commit/${commit}`;

test('an open merge request points to the older run, not the new tip', async ({ page }) => {
  const url = 'https://gitlab.example/team/sub/site/-/merge_requests/3';
  const mock = await openReview(page, { jobs: [result({ pull_request: { number: 3, url, commit, head: 'ccd1122' } })] });
  await expect(review(page).getByText(/New commit ccd1122 after this run/)).toBeVisible();
  await expect(review(page).getByRole('link', { name: 'Factory checks: a936e4b' })).toHaveAttribute('href', 'https://gitlab.example/team/sub/site/-/commit/' + commit);
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  expect(mock.merges).toBe(0);
});

test('without checks the link names the run, not a pass', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: pull, verification: { checks: [] } })] });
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

for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
  test(`the decision names the commit and the unfinished step at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const verification = { checks: [{ name: 'build', outcome: 'not_completed' }, { name: 'tests', outcome: 'passed' }] };
    const mock = await openReview(page, { jobs: [result({ pull_request: pull, verification })] });
    const row = review(page).getByRole('region', { name: 'Decision', exact: true });
    await expect(row).toBeVisible();
    const link = row.getByRole('link', { name: 'Factory checks: a936e4b' });
    await expect(link).toHaveAttribute('href', checked);
    await expect(link).toBeInViewport();
    const mark = row.getByRole('button', { name: /Project build did not finish/ });
    await expect(mark).toHaveText('Project build did not finish');
    await mark.press('Enter');
    await expect(row.locator('.check-results')).toContainText('Project tests');
    await row.getByRole('button', { name: 'Approve', exact: true }).click();
    await expect(link).toBeInViewport();
    expect(mock.merges).toBe(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  });
}
