import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { openAccount } from './controls.js';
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

const earlier = {
  ...first, week_start: '2026-11-30', week_end: '2026-12-07', previous_week_start: '2026-11-23', next_week_start: '2026-12-07',
  counts: { ...first.counts, needs_attention: 0, review: 0, in_progress: 0, finished: 1 }, needs_attention: [], review: [], in_progress: [], due_goals: undefined,
  finished: [ticket('old', 'Paint the fence', { finished_at: '2026-12-01T10:00:00Z' })],
};

async function signIn(page: Page, who: 'token' | 'submitterToken' = 'token') {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  if (page.url() === 'about:blank') await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture[who]);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

// openWeek opens This week and holds back each second answer until the test gives it. asked lists what the page asked for.
async function openWeek(page: Page, answer = first, asked: string[] = []) {
  const held: Route[] = [];
  await page.route('**/ui/api/v1/digest?**', async (route) => {
    const query = new URL(route.request().url()).searchParams;
    const skip = query.get('notebooks') === 'skip';
    asked.push(skip ? 'first' : 'lines');
    if (skip) await route.fulfill({ json: query.get('week_start') === earlier.week_start ? earlier : answer });
    else held.push(route);
  });
  await signIn(page);
  await visitPage(page, 'This week');
  await expect(page.getByText('Ship part 1', { exact: true })).toBeVisible();
  return async () => {
    await expect.poll(() => held.length).toBe(1);
    return held.shift()!;
  };
}

const failed = { status: 503, json: { error: { code: 'unavailable', message: 'No.' } } };
const retryButton = (page: Page) => page.getByRole('button', { name: 'Load the dated notes again' });

const comingUp = (page: Page) => page.locator('#digest-coming-up').locator('..');
const topOf = async (page: Page, text: string) => (await page.getByText(text, { exact: true }).boundingBox())!.y;

// copyControl is the control that copies the week, which a phone keeps behind a menu.
async function copyControl(page: Page, phone: boolean) {
  const menu = page.getByRole('button', { name: 'More week actions', exact: true });
  if (phone && await menu.getAttribute('aria-expanded') !== 'true') await menu.click();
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

      await (await next()).fulfill({ json: whole });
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
      await (await next()).fulfill({ json: { ...whole, reminders: Array.from({ length: 9 }, (_, index) => line(index, `Dated line ${index}`, '2026-12-09')) } });
      await expect(comingUp(page).locator('[data-reminder]')).toHaveCount(10);
      await expect.poll(async () => Math.abs(await topOf(page, 'Ship part 20') - before)).toBeLessThan(1);
    });

    test('the rest stays when the lines fail, and the page shows that they are missing', async ({ page }) => {
      const next = await openWeek(page);
      await (await next()).fulfill(failed);
      await expect(retryButton(page)).toBeVisible();
      await expect(page.locator('[data-waiting]')).toHaveCount(0);
      await expect(comingUp(page)).not.toHaveAttribute('aria-busy');
      await expect(comingUp(page).locator('li')).toHaveCount(2);
      await expect(comingUp(page).getByText('New menu')).toBeVisible();
      await expect(comingUp(page).locator('h2')).toHaveText(/^Coming up\s*$/);
      await expect(comingUp(page).locator('[data-lines-failed]')).toHaveText('Load the dated notes again');
      await expect(page.getByText('Ship part 1', { exact: true })).toBeVisible();
      await expect(page.locator('[data-message="error"]')).toHaveCount(0);
      const copy = await copyControl(page, phone);
      await expect(copy).toBeDisabled();
      await expect(copy).toHaveAccessibleName('Copy as text needs the dated notes');
      if (!phone) {
        await copy.hover();
        await expect(copy.getByRole('tooltip')).toBeVisible();
      }
    });

    test('a retry asks for the lines only, and copying works once they are there', async ({ page }) => {
      const asked: string[] = [];
      const next = await openWeek(page, first, asked);
      await (await next()).fulfill(failed);
      await retryButton(page).click();
      await expect(comingUp(page).locator('[data-waiting]')).toHaveCount(2);
      await expect(comingUp(page)).toHaveAttribute('aria-busy', 'true');
      await expect(retryButton(page)).toHaveCount(0);
      await expect(comingUp(page).locator('h2')).toBeFocused();
      await (await next()).fulfill(failed);
      await retryButton(page).click();
      await (await next()).fulfill({ json: whole });
      await expect(comingUp(page).locator('[data-reminder]')).toHaveCount(3);
      await expect(retryButton(page)).toHaveCount(0);
      expect(asked).toEqual(['first', 'lines', 'lines', 'lines']);
      await (await copyControl(page, phone)).click();
      await expect(page.locator('[data-message="note"]')).toContainText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('Coming up\n- Pay the tiler deposit');
    });
  });
}

test('a week that is opened again keeps room for the lines it had', async ({ page }) => {
  const next = await openWeek(page);
  await (await next()).fulfill({ json: { ...whole, reminders: undefined } });
  await expect(page.locator('[data-waiting]')).toHaveCount(0);
  await visitPage(page, 'Notebooks');
  await visitPage(page, 'This week');
  await expect(comingUp(page)).toHaveAttribute('aria-busy', 'true');
  await expect(comingUp(page).locator('li')).toHaveCount(1);
  await (await next()).fulfill({ json: whole });
  await expect(comingUp(page).locator('li')).toHaveCount(3);
});

test('a week with nothing else coming up still shows that its lines failed, and says it once', async ({ page }) => {
  await page.addInitScript(() => {
    const said: string[] = [];
    (window as unknown as { said: string[] }).said = said;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) if (region.textContent && region.textContent !== said.at(-1)) said.push(region.textContent);
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
  const failures = () => page.evaluate(() => (window as unknown as { said: string[] }).said.filter((text) => text.includes('dated notes')));
  const words = 'The dated notes did not load. Load them again under Coming up.';
  const next = await openWeek(page, { ...first, due_goals: [] });
  await (await next()).fulfill(failed);
  await expect(comingUp(page).locator('li')).toHaveCount(1);
  await expect.poll(failures).toEqual([words]);
  await page.getByRole('button', { name: 'Group by owner' }).click();
  await expect(retryButton(page)).toBeVisible();
  await page.waitForTimeout(600); // The announcer speaks within a quarter second.
  expect(await failures()).toEqual([words]);

  await retryButton(page).click();
  await (await next()).fulfill({ json: { ...whole, due_goals: [], reminders: undefined } });
  await expect(comingUp(page)).toHaveCount(0);
  await expect(page.locator('#digest-title')).toBeFocused();
});

test('the lines of a week the person has left never show', async ({ page }) => {
  const next = await openWeek(page);
  const old = await next();
  const dropped = page.waitForEvent('requestfailed', (request) => request === old.request());
  await page.getByRole('button', { name: 'Previous week' }).click();
  await expect(page.getByText('Paint the fence')).toBeVisible();
  await dropped;
  await old.fulfill({ json: whole }).catch(() => {}); // The page no longer reads it.
  await expect(comingUp(page).locator('[data-waiting]')).toHaveCount(2);
  const lines = await next();
  expect(new URL(lines.request().url()).searchParams.get('week_start')).toBe(earlier.week_start);
  await expect(page.getByText('Plumber arrives')).toHaveCount(0);
  await lines.fulfill({ json: { ...earlier, notebooks_skipped: undefined, reminders: [line(3, 'Buy the paint', '2026-12-02')] } });
  await expect(comingUp(page).locator('[data-reminder]')).toHaveCount(1);
  await expect(comingUp(page).getByText('Buy the paint')).toBeVisible();
  await expect(page.getByText('Plumber arrives')).toHaveCount(0);
});

test('the next person to sign in does not see how many lines the last one had', async ({ page }) => {
  const next = await openWeek(page);
  await (await next()).fulfill({ json: { ...whole, reminders: Array.from({ length: 5 }, (_, index) => line(index, `Dated line ${index}`, '2026-12-09')) } });
  await expect(comingUp(page).locator('[data-reminder]')).toHaveCount(6);
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, 'submitterToken');
  await visitPage(page, 'This week');
  await expect(comingUp(page).locator('[data-waiting]')).toHaveCount(2);
});
