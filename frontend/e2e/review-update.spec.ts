import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const url = 'https://github.com/example/site/pull/3';
const at = new Date().toISOString();
const assets = [{ kind: 'pull_request', number: 3, url, state: 'open', at }];
const stale = result({ pull_request: { number: 3, url, update: true, commit: 'a'.repeat(40), review: { state: 'waiting', behind: true } } });

test('only an explicit press updates a stale review', async ({ page }) => {
  const updates: string[] = [];
  await page.route('**/threads/*/jobs', route => {
    expect(route.request().postDataJSON().update_of).toBe('run-1');
    updates.push(route.request().headers()['idempotency-key']);
    return route.fulfill({ json: { job: { id: 'run-2' } } });
  });
  const mock = await openReview(page, { assets, jobs: [stale] });
  const button = review(page).getByRole('button', { name: 'Update', exact: true });
  await expect(button).toBeVisible();
  expect(updates).toEqual([]);
  await button.press('Enter');
  await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
  await expect.poll(() => updates).toEqual(['update-run-1']);
  expect(mock.merges).toBe(0);
});

test('an incomplete comparison explains why Update is needed', async ({ page }) => {
  await openReview(page, { assets, jobs: [result({ pull_request: { number: 3, url, update: true, review: { state: 'waiting', behind: true, unchecked: true } } })] });
  await expect(review(page).getByText('Could not compare all files.')).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Update', exact: true })).toBeVisible();
});

for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
  test(`conflict stays under its pull request at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height });
    const conflict = width === 1180 ? 'map'.repeat(65) + '.ts' : 'map.ts';
    const working = result({ id: 'run-2', status: 'running', agent: 'Pip', changes: undefined, reply: undefined, verification: undefined, pull_request: undefined, steps: [{ code: 'updating', at, conflict }] });
    await openReview(page, { assets, jobs: [result({ pull_request: { url, number: 3 } }), working], thread: { status: 'in_progress', title: 'Show the map' } });
    const changed = review(page).getByRole('region', { name: 'Changed' });
    await expect(changed.getByText('Pip is resolving a conflict in ' + conflict)).toBeVisible();
    await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
    expect(await changed.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    if (info.repeatEachIndex === 0 && process.env.FACTORY_REVIEW_PICTURES) {
      await changed.scrollIntoViewIfNeeded();
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await page.screenshot({ path: `../bin/pictures/review-${width}-${colorScheme}.png` });
      }
    }
  });
}
