import { visitPage } from './navigation.js';
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Dated notebook lines show in a "Coming up" list. These specs mock /ui/api/v1/digest, so the
// viewer's current week is 2026-12-07 and the lines are fixed.
const moreNote = 'More dated notes exist than this list shows.';

const emptyCounts = { finished: 0, needs_attention: 0, in_progress: 0, waiting: 0 };

const thisWeek = {
  truncated: false,
  week_start: '2026-12-07',
  week_end: '2026-12-14',
  previous_week_start: '2026-11-30',
  next_week_start: '2026-12-14',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: emptyCounts,
  finished: [],
  needs_attention: [],
  in_progress: [],
  waiting: [],
  reminders: [
    { notebook: 'home-plan', notebook_title: 'Home plan', page: 'bathroom.md', page_title: 'Bathroom', line: 4, text: 'Pay the tiler deposit', date: '2026-12-03', overdue: true },
    { notebook: 'home-plan', notebook_title: 'Home plan', page: 'plan.md', page_title: 'Plan', line: 9, text: 'Plumber arrives', date: '2026-12-18', time: '14:30' },
  ],
};

const lastWeek = {
  truncated: false,
  week_start: '2026-11-30',
  week_end: '2026-12-07',
  previous_week_start: '2026-11-23',
  next_week_start: '2026-12-07',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: emptyCounts,
  finished: [],
  needs_attention: [],
  in_progress: [],
  waiting: [],
  // The 3 Dec line sits inside last week, so it is a plain dated line there, not an overdue one.
  reminders: [{ notebook: 'home-plan', notebook_title: 'Home plan', page: 'bathroom.md', page_title: 'Bathroom', line: 4, text: 'Pay the tiler deposit', date: '2026-12-03', overdue: false }],
};

const noReminders = { ...thisWeek, reminders: undefined };

// withRequests is This week with one request in each group, two of them owned, so the page shows requests as well as dated lines.
const withRequests = {
  ...thisWeek,
  counts: { finished: 1, needs_attention: 1, in_progress: 1, waiting: 1 },
  finished: [{ id: 'done-1', status: 'done', created_at: '2026-12-08T09:00:00Z', finished_at: '2026-12-08T10:00:00Z', title: 'Ship the login page', project: 'widget', owner: 'carol', owner_name: 'Carol Chen' }],
  needs_attention: [{ id: 'ask-1', status: 'needs_input', created_at: '2026-12-08T09:00:00Z', title: 'Pick a database', notebook: 'home-plan', needs_answer: true }],
  in_progress: [{ id: 'run-1', status: 'running', created_at: '2026-12-08T09:00:00Z', title: 'Refactor billing', project: 'widget', owner: 'alice', owner_name: 'Alice Ray' }],
  waiting: [{ id: 'wait-1', status: 'queued', created_at: '2026-12-08T09:00:00Z', title: 'Update the docs', project: 'widget' }],
};

const weeks: Record<string, object> = { '2026-12-07': thisWeek, '2026-11-30': lastWeek };
const currentWeek = (weekStart: string | null) => (weekStart ? weeks[weekStart] ?? noReminders : thisWeek);

// openDigest signs in with the role's fixture token and opens This week. respond maps week_start (null for the current week) to a digest.
async function openDigest(page: Page, respond: (weekStart: string | null) => object, role: 'operator' | 'submitter' = 'operator') {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  await page.route('**/ui/api/v1/digest**', (route: Route) => {
    const weekStart = new URL(route.request().url()).searchParams.get('week_start');
    return route.fulfill({ json: respond(weekStart) });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'This week');
  await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
}

// shoot saves a full-page screenshot with animations off into the local review folder, creating it first.
async function shoot(page: Page, name: string) {
  const dir = join(process.cwd(), '..', '.local', 'reminder-shots');
  await mkdir(dir, { recursive: true });
  await page.screenshot({ path: join(dir, name), fullPage: true, animations: 'disabled' });
}

const comingUp = (page: Page) => page.locator('#digest-coming-up').locator('..');

test.describe('weekly digest reminders', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 } });

  test('due goals link to the goal in the same list as dated notes', async ({ page }) => {
    await openDigest(page, () => ({ ...thisWeek, due_goals: [{ id: 'goal_menu', name: 'New menu', due_date: '2026-12-06', overdue: true }] }));
    const section = comingUp(page);
    await expect(section.locator('li')).toHaveCount(3);
    const goal = section.locator('li').nth(1);
    await expect(goal).toContainText('New menu');
    await expect(goal).toContainText('Overdue');
    await expect(goal.getByRole('link', { name: 'Open goal' })).toHaveAttribute('href', '#goal/goal_menu');
  });

  test('shows the Coming up list with each line, its day and its notebook and page', async ({ page }) => {
    await openDigest(page, () => withRequests);
    const section = comingUp(page);
    await expect(page.locator('.digest-group h2')).toHaveText(['Needs attention 1', 'Coming up 2', 'In progress 1', 'Waiting to start 1', 'Finished 1']);
    await expect(section.getByRole('heading', { name: 'Coming up' })).toBeVisible();
    await expect(section.getByText('Plumber arrives')).toBeVisible();
    await expect(section.getByRole('listitem').filter({ hasText: 'Plumber arrives' }).locator('.digest-meta')).toHaveText('Fri 18 Dec, 14:30, Home plan, Plan');
    await expect(section.getByRole('listitem').filter({ hasText: 'Pay the tiler deposit' }).locator('.digest-meta')).toHaveText('Thu 3 Dec, Home plan, Bathroom, Overdue');
    await shoot(page, 'digest-desktop-light.png');
  });

  test('hides the Coming up list when no dated lines exist', async ({ page }) => {
    await openDigest(page, () => noReminders);
    await expect(page.locator('#digest-coming-up')).toHaveCount(0);
    await expect(page.getByText('Coming up')).toHaveCount(0);
  });

  test('marks an overdue line with an Overdue tag, and its day stays in the line', async ({ page }) => {
    await openDigest(page, currentWeek);
    const overdue = comingUp(page).locator('li', { hasText: 'Pay the tiler deposit' });
    await expect(overdue.locator('.digest-tag')).toHaveText('Overdue');
    await expect(overdue.locator('.digest-meta')).toContainText('Thu 3 Dec');
    await expect(comingUp(page).locator('li', { hasText: 'Plumber arrives' }).locator('.digest-tag')).toHaveCount(0);
  });

  test('a previous week shows its dated lines without any Overdue tag', async ({ page }) => {
    await openDigest(page, currentWeek);
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toHaveText(/Nov 30.*Dec 6, 2026/);
    await expect(comingUp(page).getByText('Pay the tiler deposit')).toBeVisible();
    await expect(page.locator('.digest-tag')).toHaveCount(0);
    await expect(comingUp(page)).not.toContainText('Plumber arrives');
  });

  test('each line links to its page in the notebook', async ({ page }) => {
    await openDigest(page, currentWeek);
    const row = comingUp(page).locator('li', { hasText: 'Plumber arrives' });
    await expect(row.getByRole('link', { name: 'Open page' })).toHaveAttribute('href', '#notebook/home-plan/plan.md');
    await expect(comingUp(page).locator('a[href="#notebook/home-plan/bathroom.md"]')).toHaveCount(1);
  });

  for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
    test(`a submitter sees the dated lines with links to their pages at ${viewport.width}px`, async ({ page }) => {
      await page.setViewportSize(viewport);
      await openDigest(page, currentWeek, 'submitter');
      const row = comingUp(page).locator('li', { hasText: 'Plumber arrives' });
      await expect(row.locator('.digest-meta')).toHaveText('Fri 18 Dec, 14:30, Home plan, Plan');
      await expect(row.getByRole('link', { name: 'Open page' })).toHaveAttribute('href', '#notebook/home-plan/plan.md');
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
    });
  }

  test('copy as text includes the Coming up block with the overdue day', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page, currentWeek);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('Coming up\n- Pay the tiler deposit · Thu 3 Dec · Home plan, Bathroom · Overdue since Thu 3 Dec\n- Plumber arrives · Fri 18 Dec, 14:30 · Home plan, Plan');
    expect(text).not.toContain(moreNote);
  });

  test('a week with no requests but dated lines says No requests, not Nothing happened, and hides Group by owner', async ({ page }) => {
    await openDigest(page, currentWeek);
    await expect(page.getByRole('heading', { name: 'No requests this week' })).toBeVisible();
    await expect(page.getByText('Nothing happened')).toHaveCount(0);
    await expect(comingUp(page).getByText('Plumber arrives')).toBeVisible();
    await expect(page.getByLabel('Group by owner')).toHaveCount(0);
    await shoot(page, 'digest-desktop-coming-up-empty-week.png');
  });

  test('copy as text keeps the owner suffix on a request and the Coming up block', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const owned = { ...thisWeek, counts: { ...emptyCounts, finished: 1 }, finished: [{ id: 'owned-1', status: 'done', created_at: '2026-12-08T09:00:00Z', finished_at: '2026-12-08T10:00:00Z', title: 'Book the tiler', owner: 'carol', owner_name: 'Carol Chen' }] };
    await openDigest(page, () => owned);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('Book the tiler');
    expect(text).toContain('· Owner: Carol Chen');
    expect(text).toContain('Coming up\n- Pay the tiler deposit · Thu 3 Dec · Home plan, Bathroom · Overdue since Thu 3 Dec\n- Plumber arrives · Fri 18 Dec, 14:30 · Home plan, Plan');
  });

  test('Group by owner puts the Coming up list after the owner groups', async ({ page }) => {
    const owned = { ...thisWeek, counts: { ...emptyCounts, finished: 1 }, finished: [{ id: 'owned-1', status: 'done', created_at: '2026-12-08T09:00:00Z', finished_at: '2026-12-08T10:00:00Z', title: 'Book the tiler', owner: 'carol', owner_name: 'Carol Chen' }] };
    await openDigest(page, () => owned);
    await page.getByLabel('Group by owner').click();
    await expect(page.getByRole('heading', { name: 'Carol Chen 1' })).toBeVisible();
    await expect(comingUp(page).getByText('Plumber arrives')).toBeVisible();
    await expect(page.locator('.digest-group h2')).toHaveText([/Carol Chen 1$/, 'Coming up 2']);
    await shoot(page, 'digest-desktop-coming-up-group-by-owner.png');
  });

  test('says when more dated notes exist than the list shows', async ({ page }) => {
    await openDigest(page, () => ({ ...thisWeek, reminders_truncated: true }));
    await expect(comingUp(page).getByText(moreNote)).toBeVisible();
  });

  test('a phone shows the list without horizontal scroll and with tap targets at least 44px tall', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openDigest(page, () => withRequests);
    await expect(comingUp(page).getByText('Plumber arrives')).toBeVisible();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    const link = comingUp(page).getByRole('link', { name: 'Open page' }).first();
    expect((await link.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    await shoot(page, 'digest-phone-light.png');
  });

  test('a phone with Group by owner on puts the Coming up list after the owner groups without horizontal scroll', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openDigest(page, () => withRequests);
    // On a phone, grouping sits behind the More menu.
    await page.getByRole('button', { name: 'More week actions', exact: true }).click();
    await page.getByRole('button', { name: 'Group by owner', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Carol Chen 1' })).toBeVisible();
    await expect(comingUp(page).getByText('Plumber arrives')).toBeVisible();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    await expect(page.locator('.digest-group h2').last()).toHaveText('Coming up 2');
    await shoot(page, 'digest-phone-group-by-owner.png');
  });

  test('the list has no horizontal scroll on a desktop screen either', async ({ page }) => {
    await openDigest(page, currentWeek);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });

  test('has no WCAG 2.0 A or AA violations with the list shown', async ({ page }) => {
    await openDigest(page, currentWeek);
    await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
  });
});

test.describe('weekly digest reminders in dark mode', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 }, colorScheme: 'dark' });

  test('shows the Coming up list in dark mode and passes the axe checks', async ({ page }) => {
    await openDigest(page, () => withRequests);
    await expect(comingUp(page).getByText('Pay the tiler deposit')).toBeVisible();
    await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
    await shoot(page, 'digest-desktop-dark.png');
  });

  test('a phone in dark mode shows the Coming up list and passes the axe checks', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openDigest(page, () => withRequests);
    await expect(comingUp(page).getByText('Pay the tiler deposit')).toBeVisible();
    await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
    await shoot(page, 'digest-phone-dark.png');
  });
});
