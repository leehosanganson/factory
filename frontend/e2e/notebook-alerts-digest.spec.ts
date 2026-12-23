import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { cropScreen } from './notebook-screens.js';

// A notebook hand-off in This week names its notebook and links to the review of its waiting changes. A
// phone or browser alert opens the same review page. Every route the screenshotted pages read is mocked here.
const shots = resolve(process.cwd(), '..', '.local', 'review', 'notebook-alerts-digest');
const jobID = 'review-job-1';
const reviewHash = `#notebook/house-plan/result/${jobID}`;

const digest = {
  truncated: false,
  week_start: '2026-12-07',
  week_end: '2026-12-14',
  previous_week_start: '2026-11-30',
  next_week_start: '2026-12-14',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: { finished: 2, needs_attention: 0, review: 1, in_progress: 0, waiting: 0, stopped: 0 },
  stopped: [],
  review: [
    { id: 'nb-review', status: 'done', state: 'review', created_at: '2026-12-10T09:00:00Z', title: 'Add the builder questions', notebook: 'house-plan', review_job_id: jobID },
  ],
  finished: [
    { id: 'nb-kept', status: 'done', created_at: '2026-12-09T09:00:00Z', finished_at: '2026-12-09T10:00:00Z', title: 'Tidy the garden page', notebook: 'house-plan' },
    { id: 'req-done', status: 'done', created_at: '2026-12-08T09:00:00Z', finished_at: '2026-12-08T10:00:00Z', title: 'Ship the login page', project: 'widget', pull_request: { url: 'https://github.com/acme/widget/pull/42', number: 42 } },
  ],
  needs_attention: [],
  in_progress: [],
  waiting: [],
};

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// serveNotebook answers the notebook list and the one review. Any other notebook route is not in the notebook.
async function serveNotebook(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts.length === 0) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (parts[0] !== 'house-plan' || parts[1] !== 'results' || parts[2] !== jobID || parts[3] !== undefined) {
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This result is not in this notebook.' } } });
  }
  return route.fulfill({
    json: {
      kept: false,
      truncated: false,
      pages: [{
        path: 'pages/questions.md',
        title: 'Questions for the builder',
        status: 'added',
        regions: [{ before_start: 1, before_end: 0, after_start: 1, after_end: 3, before: '', after: '# Questions for the builder\n\n- Who is the builder?' }],
      }],
    },
  });
}

// signIn mocks the digest and the notebook routes, then signs in as the operator.
async function signIn(page: Page) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/digest**', (route) => route.fulfill({ json: digest }));
  await page.route('**/ui/api/v1/folder/notebooks**', serveNotebook);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  return runtime;
}

test.describe('notebook hand-offs in This week', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 } });

  test('names the notebook, marks the waiting changes, and links to their review', async ({ page }) => {
    await signIn(page);
    await visitPage(page, 'This week');
    await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
    const finished = page.locator('#digest-finished').locator('..');
    const waiting = page.locator('#digest-ready-to-review').locator('..').locator('li[data-digest-id="nb-review"]');
    await expect(waiting.getByText('Add the builder questions')).toBeVisible();
    await expect(waiting).toContainText('Notebook house-plan');
    await expect(waiting).toContainText('Waiting for your review');
    await expect(waiting).not.toContainText('Project house-plan');
    await expect(waiting.getByRole('link', { name: 'Review changes' })).toHaveAttribute('href', reviewHash);
    const kept = finished.locator('li[data-digest-id="nb-kept"]');
    await expect(kept).toContainText('Notebook house-plan');
    await expect(kept).not.toContainText('Waiting for your review');
    await expect(finished.locator('li[data-digest-id="req-done"]')).toContainText('Project widget');
    await cropScreen(page, page.locator('.digest-panel'), 'digest-notebook', { dir: shots, dark: true });
  });

  test('following the review link opens the notebook review on its own page', async ({ page }) => {
    await signIn(page);
    await visitPage(page, 'This week');
    await page.locator('li[data-digest-id="nb-review"]').getByRole('link', { name: 'Review changes' }).click();
    await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
    await expect(page.locator('[data-message="note"]').filter({ hasText: /^Loading/ })).toHaveCount(0);
    await expect(page.locator('.review-screen')).toContainText('Questions for the builder');
    await cropScreen(page, page.locator('.review-screen'), 'review-from-digest', { dir: shots, dark: true });
  });

  test('an alert link opens the same review after sign-in', async ({ page }) => {
    const runtime = await signIn(page);
    // The alert carries the Factory address with the review's hash, so a click opens the review directly.
    // about:blank first avoids net::ERR_TOO_MANY_RETRIES; see reopen in fixture.ts.
    await page.goto('about:blank');
    await page.goto(new URL(reviewHash, runtime.url).href);
    await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
    await expect(page.locator('.review-screen')).toContainText('Questions for the builder');
    await cropScreen(page, page.locator('.review-screen'), 'review-from-alert', { dir: shots, dark: true });
  });
});

test.describe('notebook hand-offs in This week on a phone', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 390, height: 844 } });

  test('the review link is a full-size tap target and the digest does not scroll sideways', async ({ page }) => {
    await signIn(page);
    await visitPage(page, 'This week');
    const link = page.locator('li[data-digest-id="nb-review"]').getByRole('link', { name: 'Review changes' });
    expect((await link.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });
});
