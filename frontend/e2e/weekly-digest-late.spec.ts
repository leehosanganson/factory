import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { expect, test } from './fixture.js';
import { visitPage } from './navigation.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// This week asks twice: first without the notebooks, which answers at once, then for everything. The dated lines
// take their place when the second answer comes, and the rest stays when it does not.
const ticket = (id: string, title: string, more = {}) => ({ id, title, status: 'done', created_at: '2026-12-08T09:00:00Z', ...more });

const first = {
  truncated: false, timezone: 'UTC',
  week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14', current_week_start: '2026-12-07',
  counts: { needs_attention: 1, review: 1, in_progress: 1, waiting: 0, stopped: 0, finished: 24 },
  needs_attention: [ticket('ask', 'Pick a database', { status: 'needs_input', needs_answer: true })],
  review: [ticket('plan', 'Plan the bathroom', { notebook: 'home-plan' })],
  in_progress: [ticket('run', 'Refactor billing', { status: 'running' })],
  waiting: [], stopped: [],
  finished: Array.from({ length: 24 }, (_, index) => ticket(`done-${index}`, `Ship part ${index + 1}`, { finished_at: '2026-12-08T10:00:00Z' })),
  due_goals: [{ id: 'menu', name: 'New menu', due_date: '2026-12-12', overdue: false }],
  notebooks_skipped: true,
};

const line = (number: number, text: string, date: string) => ({ notebook: 'home-plan', notebook_title: 'Home plan', page: 'plan.md', page_title: 'Plan', line: number, text, date });
const whole = {
  ...first, notebooks_skipped: undefined,
  review: [{ ...first.review[0], review_job_id: 'job-1' }],
  reminders: [line(1, 'Pay the tiler deposit', '2026-12-09'), line(2, 'Plumber arrives', '2026-12-10')],
};

// openWeek opens This week and holds back the second answer until the test gives it.
async function openWeek(page: Page) {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  const held: Route[] = [];
  await page.route('**/ui/api/v1/digest?**', async (route) => {
    if (new URL(route.request().url()).searchParams.get('notebooks') === 'skip') await route.fulfill({ json: first });
    else held.push(route);
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'This week');
  await expect(page.getByText('Pick a database')).toBeVisible();
  await expect.poll(() => held.length).toBe(1);
  return () => held.shift()!;
}

const comingUp = (page: Page) => page.locator('#digest-coming-up').locator('..');
const topOf = async (page: Page, text: string) => (await page.getByText(text, { exact: true }).boundingBox())!.y;

// copyControl is the control that copies the week, which a phone keeps behind a menu.
async function copyControl(page: Page, phone: boolean) {
  if (phone) await page.getByRole('button', { name: 'More week actions', exact: true }).click();
  return page.getByRole('button', { name: 'Copy as text' });
}

test.use({ locale: 'en-US', timezoneId: 'UTC' });

for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
  const phone = viewport.width < 600;
  test.describe(`dated lines that come later at ${viewport.width}px`, () => {
    test.use({ viewport, permissions: ['clipboard-read', 'clipboard-write'] });

    test('the tickets show at once and the lines take their place without moving a row', async ({ page }) => {
      const next = await openWeek(page);
      await expect(comingUp(page)).toHaveAttribute('aria-busy', 'true');
      await expect(comingUp(page).locator('[data-waiting]')).toHaveCount(2);
      await expect(comingUp(page).locator('[data-waiting]').first()).toBeVisible();
      await expect(comingUp(page).getByText('New menu')).toBeVisible();
      await expect(page.locator('.digest-group h2')).toHaveText(['Needs attention 1', 'Ready to review 1', /^Coming up\s*$/, 'In progress 1', 'Finished 24']);
      const copy = await copyControl(page, phone);
      await expect(copy).toBeDisabled();
      const rows = ['Pick a database', 'Plan the bathroom', 'New menu', 'Refactor billing', 'Ship part 1'];
      const before = await Promise.all(rows.map((row) => topOf(page, row)));

      await next().fulfill({ json: whole });
      await expect(comingUp(page).getByText('Plumber arrives')).toBeVisible();
      await expect(comingUp(page)).not.toHaveAttribute('aria-busy');
      await expect(page.locator('[data-waiting]')).toHaveCount(0);
      await expect(page.getByRole('link', { name: 'Review changes' })).toBeVisible();
      await expect(page.locator('.digest-group h2').nth(2)).toHaveText('Coming up 3');
      expect(await Promise.all(rows.map((row) => topOf(page, row)))).toEqual(before);

      await copy.click();
      await expect(page.locator('[data-message="note"]')).toContainText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('Coming up\n- Pay the tiler deposit · Wed 9 Dec · Home plan, Plan\n- Plumber arrives');
    });

    test('more lines than expected do not move the row a person has scrolled to', async ({ page }) => {
      const next = await openWeek(page);
      await page.getByText('Ship part 20', { exact: true }).evaluate((row) => row.scrollIntoView({ block: 'center' }));
      const before = await topOf(page, 'Ship part 20');
      await next().fulfill({ json: { ...whole, reminders: Array.from({ length: 9 }, (_, index) => line(index, `Dated line ${index}`, '2026-12-09')) } });
      await expect(comingUp(page).locator('[data-reminder]')).toHaveCount(10);
      await expect.poll(async () => Math.abs(await topOf(page, 'Ship part 20') - before)).toBeLessThan(1);
    });

    test('the rest stays when the lines fail', async ({ page }) => {
      const next = await openWeek(page);
      await next().fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'No.' } } });
      await expect(page.locator('[data-waiting]')).toHaveCount(0);
      await expect(comingUp(page).locator('li')).toHaveCount(1);
      await expect(page.getByText('Ship part 1', { exact: true })).toBeVisible();
      await expect(page.locator('[data-message="error"]')).toHaveCount(0);
      await (await copyControl(page, phone)).click();
      await expect(page.locator('[data-message="note"]')).toContainText('Copied');
      const text = await page.evaluate(() => navigator.clipboard.readText());
      expect(text).toContain('Coming up\n- New menu');
      expect(text).toContain('- Pick a database');
    });
  });
}

test('a week that is opened again keeps room for the lines it had', async ({ page }) => {
  const next = await openWeek(page);
  await next().fulfill({ json: { ...whole, reminders: undefined } });
  await expect(page.locator('[data-waiting]')).toHaveCount(0);
  await visitPage(page, 'Notebooks');
  await visitPage(page, 'This week');
  await expect(comingUp(page)).toHaveAttribute('aria-busy', 'true');
  await expect(comingUp(page).locator('li')).toHaveCount(1);
  await next().fulfill({ json: whole });
  await expect(comingUp(page).locator('li')).toHaveCount(3);
});
