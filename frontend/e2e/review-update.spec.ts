import type { Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const layouts = [[390, 844], [820, 1180], [1180, 820], [1440, 900]];

async function pictures(page: Page, name: string, sizes = layouts) {
  if (test.info().repeatEachIndex || !process.env.FACTORY_REVIEW_PICTURES) return;
  for (const [width, height] of sizes) {
    await page.setViewportSize({ width, height });
    await review(page).getByRole('region', { name: 'Changed' }).scrollIntoViewIfNeeded();
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.screenshot({ path: `../bin/pictures/${name}-${width}-${colorScheme}.png` });
    }
  }
}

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

test('missing comparison inputs stop approval without asking for an update', async ({ page }) => {
  await openReview(page, { assets, jobs: [result({ pull_request: { number: 3, url, commit: 'a'.repeat(40), review: { state: 'waiting', comparison_unavailable: true } } })] });
  await expect(review(page).getByText('Factory cannot compare this with main right now.')).toBeVisible();
  await expect(review(page).getByRole('button', { name: /^(Approve|Update)$/ })).toHaveCount(0);
  await pictures(page, 'comparison');
});

test('retry keeps the reviewed result after a failed Update', async ({ page }) => {
  const failed = result({ id: 'run-2', status: 'failed', pull_request: undefined, reply: undefined, changes: undefined, verification: { checks: [{ name: 'tests', outcome: 'failed' }] } });
  await openReview(page, { assets, jobs: [stale, failed], thread: { status: 'failed' } });
  const post = page.waitForRequest(req => req.url().endsWith('/jobs') && req.method() === 'POST');
  await page.route('**/threads/*/jobs', route => route.fulfill({ json: { job: { id: 'run-3' } } }));
  const update = review(page).getByRole('button', { name: 'Update', exact: true });
  await expect(update).toBeVisible();
  await pictures(page, 'retry');
  await update.click();
  expect((await post).postDataJSON().update_of).toBe('run-1');
  expect((await post).headers()['idempotency-key']).toBe('update-run-2');
});

for (const [width, height] of layouts) {
  test(`conflict stays under its pull request at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const conflict = 'map'.repeat(65) + '-labels.ts';
    const working = result({ id: 'run-2', status: 'running', agent: 'Pip', changes: undefined, reply: undefined, verification: undefined, pull_request: undefined, steps: [{ code: 'updating', at, conflict }] });
    await openReview(page, { assets, jobs: [result({ pull_request: { url, number: 3 } }), working], thread: { status: 'in_progress', title: 'Show the map' } });
    const changed = review(page).getByRole('region', { name: 'Changed' });
    const title = changed.getByText('Pull request #3', { exact: true });
    const icon = changed.getByRole('img', { name: 'GitHub' });
    const state = changed.getByText('Open', { exact: true });
    for (const label of [title, state]) {
      await expect(label).toBeVisible();
      expect(await label.evaluate(el => el.scrollWidth <= el.clientWidth && el.clientHeight < 30)).toBe(true);
    }
    const [a, b, c] = await Promise.all([icon, title, state].map(el => el.boundingBox()));
    expect(a!.x + a!.width).toBeLessThanOrEqual(b!.x);
    expect(b!.x + b!.width).toBeLessThanOrEqual(c!.x);
    expect(Math.abs(b!.y - c!.y)).toBeLessThan(6);
    const line = changed.locator('.updating-pull > .muted');
    await expect(line.locator('[aria-hidden="true"]').last()).toHaveText('labels.ts');
    expect((await line.boundingBox())!.y).toBeGreaterThanOrEqual(c!.y + c!.height);
    expect((await line.boundingBox())!.height).toBeLessThan(30);
    await expect(line).toHaveAttribute('title', conflict);
    await expect(line).toMatchAriaSnapshot(`- text: Pip is resolving a conflict in ${conflict}`);
    expect(await line.evaluate(el => [...el.querySelectorAll('*')].some(node => getComputedStyle(node).textOverflow === 'ellipsis' && node.scrollWidth > node.clientWidth))).toBe(true);
    await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
    expect(await changed.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await pictures(page, 'review', [[width, height]]);
  });
}
