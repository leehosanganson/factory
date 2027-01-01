import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { visitPage } from './navigation.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Every screen names a request's state from one table: the board card, review sheet, Goal and This week show the
// same word, and the chip is words alone. A card's lane says its state, so a card carries a chip only when its state differs from the lane's
// (Queued in Working); a lane never repeats it on each card. Threads and the Goal are mocked; the sign-in is
// the real runtime.
const created = '2026-12-10T09:00:00Z';
const goalID = 'goal_status_words';

type State = { id: string; title: string; word: string; key: string; thread: Record<string, unknown>; job: Record<string, unknown> };
const states: State[] = [
  { id: 'words-todo', title: 'Plan the launch', word: 'Todo', key: 'todo', thread: { status: 'todo', state: 'todo' }, job: {} },
  { id: 'words-closed-question', title: 'Choose a headline', word: 'Done', key: 'done', thread: { status: 'needs_answer', completed_at: created }, job: { status: 'succeeded', awaiting_answer: { question: 'Which headline?' } } },
  { id: 'words-closed-failure', title: 'Replace the photo', word: 'Done', key: 'done', thread: { status: 'done', outcome: 'failed', failure_reason: 'The photo was too large', completed_at: created, state: 'unknown' }, job: { status: 'failed' } },
  { id: 'words-stopping', title: 'Check the timetable', word: 'Stopped', key: 'stopped', thread: { status: 'in_progress', stopping: true }, job: { status: 'running', stopping: true } },
  { id: 'words-answer', title: 'Pick the grammar', word: 'Needs you', key: 'needs_you', thread: { status: 'needs_answer' }, job: { status: 'running', awaiting_answer: { question: 'Old or new grammar?' } } },
  { id: 'words-attention', title: 'Look at the parser', word: 'Needs you', key: 'needs_you', thread: { status: 'need_attention' }, job: { status: 'succeeded' } },
  { id: 'words-queued', title: 'Wait for a helper', word: 'Queued', key: 'queued', thread: { status: 'in_progress', queued: true }, job: { status: 'queued' } },
  { id: 'words-working', title: 'Rename the heading', word: 'Working', key: 'working', thread: { status: 'in_progress' }, job: { status: 'running' } },
  { id: 'words-review', title: 'Fix the footer', word: 'Ready to review', key: 'review', thread: { status: 'done', state: 'review', due_date: '2020-01-01', check: 'passed', check_count: 3 }, job: { status: 'succeeded', download: true, changes: [{ path: 'site.css', added: 1, deleted: 0 }] } },
  { id: 'words-unchecked', title: 'Tidy the notes', word: 'Ready to review', key: 'review', thread: { status: 'done', check: 'not_checked' }, job: { status: 'succeeded' } },
  { id: 'words-done', title: 'Ship the menu', word: 'Done', key: 'done', thread: { status: 'done', completed_at: created }, job: { status: 'succeeded' } },
  { id: 'words-stopped', title: 'Drop the banner', word: 'Stopped', key: 'stopped', thread: { status: 'done', outcome: 'stopped' }, job: { status: 'canceled' } },
  { id: 'words-failed', title: 'Move the logo', word: 'Run failed', key: 'failed', thread: { status: 'done', state: 'failed' }, job: { status: 'failed' } },
];

const thread = (state: State) => ({ id: state.id, title: state.title, created_at: created, updated_at: created, mine: true, project: 'fixture', ...state.thread });
const job = (state: State) => ({ id: `${state.id}-job`, created_at: created, updated_at: created, specification: { repository: 'fixture', task: state.title }, ...state.job });

async function mockStates(page: Page) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: states.map(thread) } }));
  for (const state of states) {
    await page.route(`**/ui/api/v1/threads/${state.id}`, (route) => route.fulfill({ json: { thread: thread(state), jobs: state.key === 'todo' ? [] : [job(state)] } }));
  }
  const goal = { id: goalID, project: 'fixture', name: 'Spring menu', description: '', closed: false, can_edit: false, created_at: created, updated_at: created };
  const progress = { total: states.length, done: 3, todo: 1, review: 2, stopped: 2, in_progress: 3, needs_attention: 2 };
  const group = (...keys: string[]) => states.filter(row => keys.includes(row.key)).map(row => ({ ...thread(row), state: row.key }));
  const digest = {
    week_start: '2026-12-07', week_end: '2026-12-14', current_week_start: '2026-12-07',
    counts: { finished: 3, review: 2, stopped: 2, needs_attention: 3, in_progress: 1, waiting: 1 },
    finished: group('done'), needs_attention: group('needs_you', 'failed'), review: group('review'),
    in_progress: group('working'), waiting: group('queued'), stopped: group('stopped'),
  };
  await page.route('**/ui/api/v1/digest**', route => route.fulfill({ json: digest }));
  // A Goal row carries the same status fields as the board card, so it names the state the same way.
  const requests = states.map((state) => ({ id: state.id, title: state.title, mine: true, created_at: created, updated_at: created, ...state.thread }));
  await page.route('**/ui/api/v1/goals**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith(`/goals/${goalID}`)) return route.fulfill({ json: { goal, progress, requests, pull_requests: [] } });
    return route.fulfill({ json: { goals: [{ ...goal, progress }] } });
  });
}

async function signIn(page: Page) {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

const card = (page: Page, id: string) => page.locator('article.ticket', { has: page.locator(`[data-thread-id="${id}"]`) });

// laneWords is the heading of the lane or row group each state sits in; Queued waits in Working.
const laneWords: Record<string, string> = { todo: 'Todo', needs_you: 'Needs you', queued: 'Working', working: 'Working', review: 'Ready to review', done: 'Done', stopped: 'Stopped', failed: 'Run failed' };

test('every request state is said once on the board, with the same word on the review sheet, Goals and This week', async ({ page }) => {
  await mockStates(page);
  await signIn(page);

  for (const state of states) {
    const chips = card(page, state.id).locator('.status-chip');
    const section = page.locator('section', { has: card(page, state.id) }).last();
    await expect(section.locator('.lane-heading')).toContainText(laneWords[state.key]);
    if (laneWords[state.key] === state.word) await expect(chips).toHaveCount(0);
    else {
      await expect(chips).toHaveCount(1);
      await expect(chips).toHaveText(state.word);
      await expect(chips).toHaveAttribute('data-status', state.key);
    }

    await card(page, state.id).locator('[data-thread-id]').click();
    const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
    await expect(review.getByRole('heading', { level: 2 })).toHaveText(state.title);
    const header = review.locator('.request-context .status-chip');
    await expect(header).toHaveText(state.word);
    await expect(header).toHaveAttribute('data-status', state.key);
    if (state.id === 'words-review') {
      await expect(card(page, state.id).locator('.is-overdue')).toContainText('Overdue');
      await expect(review.locator('.thread-meta-line')).toContainText('Overdue');
      await expect(review.locator('.outcome-sentence')).toHaveCount(0);
      await expect(review.locator('.file-total')).toHaveText('1 file');
    }
    if (state.id === 'words-closed-failure') await expect(review.locator('.outcome-sentence')).toHaveText('The photo was too large.');
    if (state.key === 'done') await expect(review.getByRole('button', { name: /^(Answer|Start again|Stop)$/ })).toHaveCount(0);
    await expect(page.locator('.status-chip svg')).toHaveCount(0);
    await review.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(review).toHaveCount(0);
  }

  // Check results are a small named icon, never a second chip.
  await expect(card(page, 'words-review').locator('.ticket-check')).toHaveCount(0);
  // Only a failed check has a mark on the card; the ticket says the rest.
  await expect(card(page, 'words-unchecked').locator('.ticket-check')).toHaveCount(0);

  await visitPage(page, 'Goals');
  await page.getByRole('link', { name: 'Spring menu', exact: true }).click();
  await expect(page.locator('.goal-progress')).toContainText('3 of 13 done');
  // What needs the reader comes first and finished work last; the order within each group is the server's. Each state is a mark with its word.
  const goalGroups: [string, string[]][] = [['Needs you', ['needs_you', 'failed']], ['Late', []], ['In progress', ['working', 'queued']], ['Ready to review', ['review']], ['Todo', ['todo']], ['Stopped', ['stopped']], ['Done', ['done']]];
  const late = states.filter((state) => 'due_date' in state.thread);
  const shown = goalGroups.map(([name, keys]) => [name, name === 'Late' ? late : states.filter((state) => keys.includes(state.key) && !late.includes(state))] as const);
  await expect(page.locator('.goal-bucket h2')).toHaveText(shown.map(([name, rows]) => `${name} ${rows.length}`));
  await page.getByRole('button', { name: /^Done/ }).click();
  for (const [name, rows] of shown) {
    const tickets = page.getByRole('region', { name, exact: true }).getByRole('listitem');
    await expect(tickets).toHaveCount(rows.length);
    for (const [index, state] of rows.entries()) {
      await expect(tickets.nth(index)).toContainText(state.title);
      await expect(tickets.nth(index).getByRole('img', { name: state.word, exact: true })).toHaveCount(1);
    }
  }
  await visitPage(page, 'This week');
  await expect(page.locator('.digest-group h2')).toHaveText(['Needs attention 3', 'Ready to review 2', 'In progress 1', 'Waiting to start 1', 'Stopped 2', 'Finished 3']);
  // Under a heading that already says the state, a row adds a word only when it says more.
  const added: Record<string, string> = { 'words-failed': 'Run failed, ', 'words-stopping': 'Stopping, ' };
  for (const state of states.filter((row) => row.key !== 'todo')) await expect(page.locator('[data-digest-id="' + state.id + '"] .digest-meta')).toHaveText((added[state.id] ?? '') + 'fixture');
  await page.getByRole('button', { name: 'Group by owner' }).click();
  for (const state of states) {
    const row = page.locator('[data-digest-id="' + state.id + '"]');
    // The server omits unstarted tickets from This week.
    if (state.key === 'todo') await expect(row).toHaveCount(0);
    else await expect(row.locator('.digest-meta')).toHaveText((state.id === 'words-stopping' ? 'Stopping' : state.word) + ', fixture');
  }
});

test('an Inbox notice shows the same status label as the review sheet, once per row', async ({ page }) => {
  await mockStates(page);
  const listed = states.filter((state) => ['words-answer', 'words-review', 'words-failed', 'words-stopped', 'words-done', 'words-closed-question', 'words-closed-failure'].includes(state.id));
  await page.route('**/ui/api/v1/notifications?limit=50', (route) => route.fulfill({ json: { notifications: listed.map((state, index) => ({ id: 9 - index, thread_id: state.id, status: state.thread.status === 'needs_answer' ? 'needs_answer' : 'done', created_at: created })) } }));
  await signIn(page);
  for (const state of listed) {
    await card(page, state.id).locator('[data-thread-id]').click();
    const header = page.locator('.request-context .status-chip');
    await expect(header).toHaveText(state.word);
    await page.getByRole('button', { name: 'Close', exact: true }).click();
  }
  await visitPage(page, 'Inbox');
  const rows = page.locator('.notice-row');
  await expect(rows).toHaveCount(listed.length);
  for (const state of listed) {
    await expect(rows.filter({ hasText: state.title }).getByRole('img', { name: state.word, exact: true })).toHaveCount(1);
    await expect(rows.filter({ hasText: state.title }).locator('.row-mark')).toHaveAttribute('title', state.word);
    await expect(rows.filter({ hasText: state.title }).locator('.row-mark svg')).toHaveCount(1);
  }
});

test('lane titles use the status words', async ({ page }) => {
  await mockStates(page);
  await signIn(page);
  await expect(page.locator('.ticket-lanes .lane-heading h2')).toHaveText(['Todo', 'Working', 'Needs you', 'Ready to review']);
  await expect(page.locator('.done-lane h2')).toHaveText(/^Done/);
  await expect(page.locator('.ticket-rows h2')).toHaveText([/^Stopped/]);
});

for (const [name, viewport] of [['phone', { width: 390, height: 844 }], ['desktop', { width: 1440, height: 900 }]] as const) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`board, review and goal screens render the status on ${name} in ${scheme}`, async ({ page }) => {
      await page.setViewportSize(viewport);
      await page.emulateMedia({ colorScheme: scheme });
      await mockStates(page);
      await signIn(page);
      await expect(card(page, 'words-queued').locator('.status-chip')).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(viewport.width);
      await page.screenshot({ path: test.info().outputPath(`board-${name}-${scheme}.png`), fullPage: true });
      await card(page, 'words-review').locator('[data-thread-id]').click();
      await expect(page.locator('.request-context .status-chip')).toHaveText('Ready to review');
      await page.screenshot({ path: test.info().outputPath(`review-${name}-${scheme}.png`) });
      await page.getByRole('button', { name: 'Close', exact: true }).click();
      await visitPage(page, 'Goals');
      await page.getByRole('link', { name: 'Spring menu', exact: true }).click();
      await page.getByRole('button', { name: /^Done/ }).click();
      await expect(page.locator('.goal-ticket').getByRole('img')).toHaveCount(states.length);
      await page.screenshot({ path: test.info().outputPath(`goal-${name}-${scheme}.png`), fullPage: true });
    });
  }
}
