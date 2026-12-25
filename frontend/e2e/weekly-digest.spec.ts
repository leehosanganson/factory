import { visitPage } from './navigation.js';
import { expectTapTargets } from './notebook-screens.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The digest is computed on the server; these specs mock /ui/api/v1/digest so each week's content is fixed.
// The viewer's current week is 2026-12-07, so the next week after it is in the future.
const truncatedNote = 'Only the most recent requests were checked';

const thisWeek = {
  truncated: false,
  week_start: '2026-12-07',
  week_end: '2026-12-14',
  previous_week_start: '2026-11-30',
  next_week_start: '2026-12-14',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: { finished: 1, needs_attention: 1, in_progress: 1, waiting: 1 },
  finished: [{ id: 'req-done', status: 'done', created_at: '2026-12-01T09:00:00Z', finished_at: '2026-12-09T10:00:00Z', title: 'Ship the login page', project: 'widget', pull_request: { url: 'https://github.com/acme/widget/pull/42', number: 42 } }],
  needs_attention: [{ id: 'req-answer', status: 'needs_answer', created_at: '2026-12-08T09:00:00Z', title: 'Pick a database', needs_answer: true, mine: true }],
  in_progress: [{ id: 'req-work', status: 'in_progress', created_at: '2026-12-08T09:00:00Z', title: 'Refactor billing' }],
  waiting: [{ id: 'req-wait', status: 'in_progress', created_at: '2026-12-09T08:00:00Z', title: 'Update the docs' }],
};

const lastWeek = {
  truncated: false,
  week_start: '2026-11-30',
  week_end: '2026-12-07',
  previous_week_start: '2026-11-23',
  next_week_start: '2026-12-07',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: { finished: 1, needs_attention: 0, in_progress: 0, waiting: 0 },
  finished: [{ id: 'req-old', status: 'done', created_at: '2026-11-30T09:00:00Z', finished_at: '2026-12-02T10:00:00Z', title: 'Write the release notes', project: 'widget', pull_request: { url: 'https://github.com/acme/widget/pull/37', number: 37 } }],
  needs_attention: [],
  in_progress: [],
  waiting: [],
};

const emptyWeek = {
  truncated: false,
  week_start: '2026-11-23',
  week_end: '2026-11-30',
  previous_week_start: '2026-11-16',
  next_week_start: '2026-11-30',
  current_week_start: '2026-12-07',
  timezone: 'UTC',
  counts: { finished: 0, needs_attention: 0, in_progress: 0, waiting: 0 },
  finished: [],
  needs_attention: [],
  in_progress: [],
  waiting: [],
};

const weeks: Record<string, object> = { '2026-12-07': thisWeek, '2026-11-30': lastWeek, '2026-11-23': emptyWeek };
const currentWeek = (weekStart: string | null) => (weekStart ? weeks[weekStart] ?? emptyWeek : thisWeek);

// openDigest signs in with the fixture token and opens This week. respond maps week_start (null for the current week) to a digest.
// failFirst makes the first digest request fail with that status.
async function openDigest(page: Page, respond: (weekStart: string | null) => object, failFirst: number | false = false) {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const requests: (string | null)[] = [];
  await page.route('**/ui/api/v1/digest**', (route: Route) => {
    const weekStart = new URL(route.request().url()).searchParams.get('week_start');
    requests.push(weekStart);
    if (failFirst && requests.length === 1) return route.fulfill({ status: failFirst, json: { error: { code: failFirst === 404 ? 'not_found' : 'internal', message: 'Failed.' } } });
    return route.fulfill({ json: respond(weekStart) });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'This week');
  await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
  return requests;
}

// shoot saves a full-page screenshot when DIGEST_SHOT_DIR is set, so the review shots show the app navigation.
async function shoot(page: Page, name: string) {
  const dir = process.env.DIGEST_SHOT_DIR;
  if (dir) await page.screenshot({ path: join(dir, name), fullPage: true });
}

test.describe('weekly digest', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 } });

  test('lists finished, needing attention, in progress and waiting requests with counts', async ({ page }) => {
    await openDigest(page, currentWeek);
    await expect(page.locator('.digest-week')).toHaveText(/Dec 7.*13, 2026/);
    // Nothing (such as a kicker line) sits above the title: only the way back comes before it.
    await expect(page.locator('[data-page="digest"] .page-head > :first-child')).toHaveAttribute('href', '#workbench');
    expect(await page.locator('[data-page="digest"] h1').evaluate((title) => title.previousElementSibling)).toBeNull();
    await expect(page.locator('.digest-counts')).toHaveText('1 needs attention, 1 in progress, 1 waiting to start, 1 finished');
    // The week is one drawn line, a part for each state; the words are its tooltips and what a screen reader reads.
    await expect(page.locator('.digest-counts .digest-key[data-count="1"] svg')).toHaveCount(4);
    const parts = await page.locator('.digest-counts > span').evaluateAll((spans) => spans.map((span) => ({ title: (span as HTMLElement).title, width: Math.round(span.getBoundingClientRect().width), color: getComputedStyle(span).backgroundColor })));
    expect(parts.map((part) => part.title)).toEqual(['1 needs attention', '1 in progress', '1 waiting to start', '1 finished']);
    expect(new Set(parts.map((part) => part.width)).size).toBe(1);
    expect(new Set(parts.map((part) => part.color)).size).toBeGreaterThanOrEqual(3);
    // Every group carries the mark of its state in the same colour as its part of the line.
    await expect(page.locator('.digest-group h2 > .row-mark > svg')).toHaveCount(4);
    const finished = page.locator('#digest-finished').locator('..');
    await expect(finished.getByText('Ship the login page')).toBeVisible();
    await expect(finished).toContainText('widget');
    await expect(finished).toContainText('Finished Dec 9, 2026');
    await expect(finished.getByRole('link', { name: 'Pull request #42' })).toHaveAttribute('href', 'https://github.com/acme/widget/pull/42');
    await expect(finished).not.toContainText(/\b(open|merged)\b/i);
    const attention = page.locator('#digest-needs-attention').locator('..');
    await expect(attention.getByText('Pick a database')).toBeVisible();
    await expect(attention).toContainText('Needs your answer');
    await expect(page.locator('#digest-in-progress').locator('..').getByText('Refactor billing')).toBeVisible();
    await expect(page.locator('#digest-waiting-to-start').locator('..').getByText('Update the docs')).toBeVisible();
    await shoot(page, 'digest-desktop.png');
  });

  test('controls only move to weeks that exist: This week is hidden and Next week is disabled on the current week', async ({ page }) => {
    await openDigest(page, currentWeek);
    await expect(page.getByRole('button', { name: 'This week', exact: true })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Next week' })).toBeDisabled();
    await expect(page.getByRole('button', { name: 'Previous week' })).toBeEnabled();
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toHaveText(/Nov 30.*Dec 6, 2026/);
    await expect(page.getByRole('button', { name: 'This week', exact: true })).toBeEnabled();
    await expect(page.getByRole('button', { name: 'Next week' })).toBeEnabled();
    await page.getByRole('button', { name: 'Next week' }).click();
    await expect(page.locator('.digest-week')).toHaveText(/Dec 7.*13, 2026/);
    await expect(page.getByRole('button', { name: 'Next week' })).toBeDisabled();
  });

  test('previous week moves between two weeks that both have data', async ({ page }) => {
    const requests = await openDigest(page, currentWeek);
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toContainText('Nov 30');
    await expect(page.locator('.digest-week')).toHaveText(/Nov 30.*Dec 6, 2026/);
    await expect(page.locator('.digest-panel h1')).toHaveCount(1);
    await expect(page.locator('.digest-counts')).toHaveText('1 finished');
    await expect(page.getByText('Write the release notes')).toBeVisible();
    await expect(page.locator('.digest-group')).toHaveCount(1);
    await expect(page.getByText('Ship the login page')).toHaveCount(0);
    await shoot(page, 'digest-previous-week.png');
    expect(requests).toContain('2026-11-30');
    expect(requests.slice(-1)[0]).toBe('2026-11-30');
  });

  test('an older empty week hides counts and shows one empty state', async ({ page }) => {
    await openDigest(page, currentWeek);
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toContainText('Nov 30');
    await page.getByRole('button', { name: 'Previous week' }).click();
    await expect(page.locator('.digest-week')).toContainText('Nov 23');
    await expect(page.locator('.digest-week')).toHaveText(/Nov 23.*29, 2026/);
    await expect(page.locator('.digest-counts > span')).toHaveCount(0);
    await expect(page.getByRole('heading', { name: 'No requests that week' })).toBeVisible();
    await expect(page.locator('.quiet-empty')).toHaveText('No requests that week');
    await expect(page.locator('.digest-list')).toHaveCount(0);
    await shoot(page, 'digest-empty-week.png');
  });

  test('an older server that sends no state still says finished work is done when grouped by owner', async ({ page }) => {
    await openDigest(page, () => thisWeek);
    await page.getByRole('button', { name: 'Group by owner' }).click();
    for (const [rows, word] of [[thisWeek.finished, 'Done'], [thisWeek.in_progress, 'Working'], [thisWeek.waiting, 'Queued']] as const) {
      expect(rows.length).toBeGreaterThan(0);
      for (const row of rows) await expect(page.locator(`[data-digest-id="${row.id}"] .digest-meta`)).toContainText(word);
    }
  });

  test('the owner is visible before grouping and the result stays available afterwards', async ({ page }) => {
    const owner = 'LongTeamName'.repeat(6);
    await page.setViewportSize({ width: 390, height: 844 });
    await openDigest(page, () => ({ ...thisWeek, finished: [{ ...thisWeek.finished[0], owner: 'pat', owner_name: owner }] }));
    await expect(page.locator('[data-digest-id="req-done"]')).toContainText(owner);
    await page.getByRole('button', { name: 'More week actions' }).click();
    await page.getByRole('button', { name: 'Group by owner' }).click();
    const group = page.getByRole('region', { name: owner });
    await expect(group.getByRole('link', { name: 'Pull request #42' })).toHaveAttribute('href', thisWeek.finished[0].pull_request.url);
    await expect(group).toContainText('Dec 9, 2026');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  });

  test('a week with only review and stopped work includes both groups in the page and copy', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page, () => ({
      ...emptyWeek, counts: { ...emptyWeek.counts, review: 1, stopped: 1 },
      review: [{ ...thisWeek.finished[0], state: 'review', finished_at: undefined }],
      stopped: [{ ...thisWeek.in_progress[0], state: 'stopped', status: 'done' }],
    }));
    await expect(page.locator('.digest-counts')).toHaveText('1 ready to review, 1 stopped');
    await expect(page.locator('.digest-group h2')).toHaveText(['Ready to review 1', 'Stopped 1']);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('.digest-copied')).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('0 need attention, 1 ready to review, 0 in progress, 0 waiting to start, 1 stopped, 0 finished');
    expect(text).toContain('Ready to review\n- Ship the login page · project widget · Pull request #42');
    expect(text).toContain('Stopped\n- Refactor billing');
  });

  test('work that needs the reader comes first, and a row says its state only when its heading does not', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const row = (id: string, state: string, extra: object = {}) => ({ id, state, status: 'done', created_at: '2026-12-08T09:00:00Z', title: `Row ${id}`, ...extra });
    await openDigest(page, () => ({
      ...thisWeek,
      counts: { finished: 1, needs_attention: 3, review: 1, in_progress: 1, waiting: 1, stopped: 2 },
      finished: [row('done', 'done')],
      needs_attention: [row('ask', 'needs_you', { needs_answer: true, mine: true }), row('look', 'needs_you'), row('broke', 'failed')],
      review: [row('ready', 'review', { notebook: 'menu', review_job_id: 'j1' })],
      in_progress: [row('run', 'working')],
      waiting: [row('wait', 'queued')],
      stopped: [row('stopping', 'stopped', { stopping: true }), row('halted', 'stopped')],
      reminders: [{ notebook: 'menu', notebook_title: 'Menu', page: 'plan.md', page_title: 'Plan', line: 1, text: 'Invite suppliers', date: '2026-12-09' }],
    }));
    await expect(page.locator('.digest-group h2')).toHaveText(['Needs attention 3', 'Ready to review 1', 'Coming up 1', 'In progress 1', 'Waiting to start 1', 'Stopped 2', 'Finished 1']);
    await expect(page.locator('.digest-counts')).toHaveText('3 need attention, 1 ready to review, 1 in progress, 1 waiting to start, 2 stopped, 1 finished');
    const said: Record<string, string> = { ask: 'Needs your answer', broke: 'Run failed', ready: 'Notebook menu, Review changes', stopping: 'Stopping' };
    for (const id of ['ask', 'look', 'broke', 'ready', 'run', 'wait', 'stopping', 'halted', 'done']) {
      const details = page.locator(`[data-digest-id="${id}"] .digest-meta`);
      if (said[id]) await expect(details).toHaveText(said[id]);
      else await expect(details).toHaveCount(0);
    }
    // Other people read the copied text, so it does not say whose answer.
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('.digest-copied')).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text.split('\n').slice(1).join('\n')).toBe([
      '3 need attention, 1 ready to review, 1 in progress, 1 waiting to start, 2 stopped, 1 finished', '',
      'Needs attention', '- Row ask · Waiting for an answer', '- Row look', '- Row broke · Run failed', '',
      'Ready to review', '- Row ready · notebook menu', '',
      'Coming up', '- Invite suppliers · Wed 9 Dec · Menu, Plan', '',
      'In progress', '- Row run', '',
      'Waiting to start', '- Row wait', '',
      'Stopped', '- Row stopping · Stopping', '- Row halted', '',
      'Finished', '- Row done', '',
    ].join('\n'));
  });

  test('a title opens its request only when the reader may open it, and a review keeps its own link', async ({ page }) => {
    const row = (id: string, extra: object = {}) => ({ id, state: 'done', status: 'done', created_at: '2026-12-08T09:00:00Z', title: `Row ${id}`, ...extra });
    await openDigest(page, () => ({
      ...thisWeek,
      counts: { ...thisWeek.counts, review: 1 },
      needs_attention: [row('ask', { state: 'needs_you', needs_answer: true, can_open: true })],
      review: [row('ready', { state: 'review', can_open: true, notebook: 'menu', review_job_id: 'j1' })],
      in_progress: [row('closed', { state: 'working', can_open: false })],
      waiting: [row('older', { state: 'queued' })],
    }));
    const title = page.getByRole('link', { name: 'Row ask', exact: true });
    await expect(title).toHaveAttribute('href', '#request/ask');
    await expect(page.locator('[data-digest-id="ready"]').getByRole('link')).toHaveText(['Row ready', 'Review changes']);
    for (const id of ['closed', 'older']) {
      await expect(page.getByText(`Row ${id}`, { exact: true })).toBeVisible();
      await expect(page.getByRole('link', { name: `Row ${id}` })).toHaveCount(0);
    }
    // The title reads as openable by its underline, in the ink of the page rather than the accent.
    const look = await title.evaluate((link) => ({ line: getComputedStyle(link.querySelector('.digest-title')!).textDecorationLine, ink: getComputedStyle(link).color, heading: getComputedStyle(document.querySelector('.digest-panel h1')!).color }));
    expect(look.line).toBe('underline');
    expect(look.ink).toBe(look.heading);
    await title.click();
    await expect(page).toHaveURL(/#request\/ask$/);
  });

  test('grouped by owner, work that needs attention comes first, owned or not, and rows, colours and the copied text keep the page order', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const row = (id: string, state: string, owner = '', extra: object = {}) => ({ id, state, status: 'done', created_at: '2026-12-08T09:00:00Z', title: `Row ${id}`, ...(owner ? { owner, owner_name: owner } : {}), ...extra });
    await openDigest(page, () => ({
      ...thisWeek,
      counts: { finished: 2, needs_attention: 3, review: 2, in_progress: 0, waiting: 0, stopped: 2 },
      needs_attention: [row('ask', 'needs_you', 'Zoe', { needs_answer: true }), row('broke', 'failed', 'Mia'), row('orphan', 'needs_you')],
      review: [row('ready', 'review', 'Zoe'), row('calm', 'review', 'Amy')],
      in_progress: [], waiting: [row('wait', 'queued', 'Amy')],
      stopped: [row('stopping', 'stopped', 'Amy', { stopping: true }), row('halted', 'stopped', 'Amy')],
      finished: [row('zdone', 'done', 'Zoe'), row('adone', 'done', 'Amy')],
      reminders: [{ notebook: 'menu', notebook_title: 'Menu', page: 'plan.md', page_title: 'Plan', line: 1, text: 'Invite suppliers', date: '2026-12-09' }],
    }));
    await page.getByRole('button', { name: 'Group by owner', exact: true }).click();
    await expect(page.locator('.digest-group h2')).toHaveText([/Mia 1$/, /Zoe 3$/, 'No owner 1', /Amy 5$/, 'Coming up 1']);
    await expect(page.locator('.digest-group h2 > .row-mark > .ticket-face')).toHaveText(['MA', 'ZE', 'AY']);
    await expect(page.locator('[data-digest-id] .digest-title')).toHaveText(['Row broke', 'Row ask', 'Row ready', 'Row zdone', 'Row orphan', 'Row calm', 'Row wait', 'Row stopping', 'Row halted', 'Row adone']);
    const tones: Record<string, string> = { broke: 'bad', ask: 'warn', orphan: 'warn', ready: 'accent', calm: 'accent', wait: 'muted', stopping: 'ink-soft', halted: 'ink-soft', zdone: 'ok' };
    for (const [id, tone] of Object.entries(tones)) {
      const colours = await page.locator(`[data-digest-id="${id}"] .digest-status`).evaluate((word, token) => {
        const probe = document.createElement('i');
        probe.style.color = `var(--${token})`;
        word.append(probe);
        const wanted = getComputedStyle(probe).color;
        probe.remove();
        return { shown: getComputedStyle(word).color, wanted };
      }, tone);
      expect(colours.shown, id).toBe(colours.wanted);
    }
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('.digest-copied')).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text.split('\n').slice(3).join('\n')).toBe([
      'Mia', '- Row broke · Run failed', '',
      'Zoe', '- Row ask · Waiting for an answer', '- Row ready · Ready to review', '- Row zdone · Done', '',
      'No owner', '- Row orphan · Needs you', '',
      'Amy', '- Row calm · Ready to review', '- Row wait · Queued', '- Row stopping · Stopping', '- Row halted · Stopped', '- Row adone · Done', '',
      'Coming up', '- Invite suppliers · Wed 9 Dec · Menu, Plan', '',
    ].join('\n'));
  });

  test('details selected on the page stay separate when copied', async ({ page }) => {
    await openDigest(page, currentWeek);
    const text = await page.locator('[data-digest-id="req-done"]').evaluate((row) => {
      getSelection()!.selectAllChildren(row);
      return getSelection()!.toString();
    });
    expect(text.trim().split('\n').map((line) => line.trim()).filter(Boolean)).toEqual(['Ship the login page', 'widget, Finished Dec 9, 2026, Pull request #42']);
  });

  test('copy as text puts titles, pull request links and the count line on the clipboard, then confirms', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page, currentWeek);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('1 needs attention, 1 in progress, 1 waiting to start, 1 finished');
    expect(text).toContain('Ship the login page');
    expect(text).toContain('Pull request #42 https://github.com/acme/widget/pull/42');
    expect(text).toContain('Pick a database');
    expect(text).toContain('Refactor billing');
    expect(text).toContain('Update the docs');
    expect(text).not.toContain(truncatedNote);
  });

  test('copy as text keeps the truncation note when the scan was capped', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page, () => ({ ...thisWeek, truncated: true }));
    await expect(page.getByText(truncatedNote)).toBeVisible();
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain(truncatedNote);
    expect(text).toContain('Ship the login page');
  });

  test('a truncated empty scan does not claim nothing happened', async ({ page }) => {
    await openDigest(page, () => ({ ...thisWeek, truncated: true, counts: { finished: 0, needs_attention: 0, in_progress: 0, waiting: 0 }, finished: [], needs_attention: [], in_progress: [], waiting: [] }));
    await expect(page.getByRole('heading', { name: 'Nothing found among the most recent requests' })).toBeVisible();
    await expect(page.getByText('Nothing happened')).toHaveCount(0);
  });

  test('a failed load offers a retry', async ({ page }) => {
    await openDigest(page, () => thisWeek, 500);
    await expect(page.locator('[data-message="error"]')).toContainText("Factory could not load this week's summary.");
    // With no week loaded, the heading still names the week it is asking for rather than staying empty.
    await expect(page.locator('h1 .digest-week')).toHaveText('This week');
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect(page.locator('.digest-counts')).toHaveText('1 needs attention, 1 in progress, 1 waiting to start, 1 finished');
  });

  test('a week the server cannot find says so, not that the account is barred, and Try again loads it', async ({ page }) => {
    await openDigest(page, () => thisWeek, 404);
    await expect(page.locator('[data-message="error"]')).toContainText("Factory could not find this week's summary. If it keeps happening, reload the page.");
    await expect(page.locator('[data-message="error"]')).not.toContainText('account');
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect(page.locator('.digest-counts')).toHaveText('1 needs attention, 1 in progress, 1 waiting to start, 1 finished');
  });
});

test.describe('weekly digest on a phone', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 390, height: 844 } });

  test('stacks without horizontal scroll and keeps every tap target at least 44px tall', async ({ page }) => {
    await openDigest(page, () => ({ ...thisWeek, counts: { ...thisWeek.counts, review: 0, stopped: 0 }, review: [], stopped: [] }));
    await expect(page.locator('.digest-counts > span')).toHaveCount(4);
    await page.evaluate(() => document.fonts.ready);
    const counts = (await page.locator('.digest-counts').boundingBox())!;
    const actions = (await page.locator('.page-actions').boundingBox())!;
    expect(counts.y).toBeGreaterThanOrEqual(actions.y + actions.height);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    // Grouping and copying fold behind one menu, so the week's name keeps the title row.
    await page.getByRole('button', { name: 'More week actions', exact: true }).click();
    for (const name of ['Previous week', 'Group by owner', 'Next week', 'Copy as text']) {
      const box = await page.getByRole('button', { name, exact: true }).boundingBox();
      expect(box?.height ?? 0, name).toBeGreaterThanOrEqual(44);
    }
    const head = (await page.locator('[data-page="digest"] .page-head h1').boundingBox())!;
    const tools = (await page.locator('[data-page="digest"] .page-actions').boundingBox())!;
    expect(tools.y).toBeLessThan(head.y + head.height);
    const link = page.getByRole('link', { name: 'Pull request #42' });
    expect((await link.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    const dir = process.env.DIGEST_SHOT_DIR;
    if (dir) {
      await shoot(page, 'digest-phone.png');
      await page.locator('.digest-panel .page-actions').screenshot({ path: join(dir, 'digest-phone-controls.png') });
    }
  });

  test('every link in a row has a 44px target that leaves the other words alone, and Next week has no box while disabled', async ({ page }) => {
    await openDigest(page, () => ({
      ...thisWeek, counts: { ...thisWeek.counts, review: 1 },
      finished: [{ ...thisWeek.finished[0], can_open: true }, { ...thisWeek.finished[0], id: 'req-short', title: 'Go', can_open: true }],
      review: [{ ...thisWeek.finished[0], id: 'req-notes', state: 'review', can_open: true, finished_at: undefined, pull_request: undefined, notebook: 'launch', review_job_id: 'j1' }],
      reminders: [{ notebook: 'menu', notebook_title: 'Menu', page: 'plan.md', page_title: 'Plan', line: 1, text: 'Invite suppliers', date: '2026-12-09' }],
    }));
    const next = page.getByRole('button', { name: 'Next week' });
    await expect(next).toBeDisabled();
    expect(await next.evaluate((button) => { const style = getComputedStyle(button); return [style.borderTopColor, style.backgroundColor, style.boxShadow]; })).toEqual(['rgba(0, 0, 0, 0)', 'rgba(0, 0, 0, 0)', 'none']);
    await expectTapTargets(page, '.digest-list a');
    const links = await page.locator('.digest-list a').evaluateAll((found) => found.map((link) => {
      link.scrollIntoView({ block: 'center' });
      const words = document.createRange();
      words.selectNodeContents(link);
      const box = words.getBoundingClientRect();
      const at = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
      return { name: link.textContent, width: link.getBoundingClientRect().width, hitsItself: !!at && link.contains(at) };
    }));
    expect(links).toHaveLength(7);
    for (const link of links) {
      expect(link.width, link.name ?? '').toBeGreaterThanOrEqual(44);
      expect(link.hitsItself, link.name ?? '').toBe(true);
    }
  });

  test('every row keeps the same small gap between its title and its details, with or without a link', async ({ page }) => {
    await openDigest(page, () => ({
      ...thisWeek, counts: { ...thisWeek.counts, review: 1 },
      finished: [{ ...thisWeek.finished[0], owner: 'bob', owner_name: 'Bob Lee' }],
      review: [{ ...thisWeek.finished[0], id: 'req-notes', state: 'review', can_open: true, finished_at: undefined, pull_request: undefined, notebook: 'launch', review_job_id: 'j1' }],
      reminders: [{ notebook: 'menu', notebook_title: 'Menu', page: 'plan.md', page_title: 'Plan', line: 1, text: 'Invite suppliers', date: '2026-12-09', overdue: true }],
    }));
    await expect(page.locator('.digest-meta')).toHaveCount(4);
    const rows = await page.locator('.digest-list li:has(.digest-meta)').evaluateAll((items) => items.map((item) => {
      const title = item.querySelector('.digest-title')!.getBoundingClientRect();
      const details = item.querySelector('.digest-meta')!;
      const box = details.getBoundingClientRect();
      const lineHeight = parseFloat(getComputedStyle(details).lineHeight);
      return { gap: Math.round(box.top - title.bottom), lines: box.height / lineHeight };
    }));
    expect(new Set(rows.map((row) => row.gap)).size).toBe(1);
    // A tall tap target must not open a blank line between two lines of details.
    for (const row of rows) expect(Math.abs(row.lines - Math.round(row.lines))).toBeLessThan(0.15);
    expect(Math.max(...rows.map((row) => row.lines))).toBeLessThan(2.2);
  });

  test('a finished request shows its title on one line and its details on the next', async ({ page }) => {
    await openDigest(page, currentWeek);
    const finished = page.locator('#digest-finished').locator('..');
    const title = finished.locator('.digest-title', { hasText: 'Ship the login page' });
    const meta = finished.locator('.digest-meta').first();
    const titleBox = await title.boundingBox();
    const metaBox = await meta.boundingBox();
    expect(titleBox && metaBox && metaBox.y >= titleBox.y + titleBox.height - 1).toBeTruthy();
    const date = finished.locator('.digest-date');
    expect(await date.evaluate((node) => getComputedStyle(node).whiteSpace)).toBe('nowrap');
  });
});
