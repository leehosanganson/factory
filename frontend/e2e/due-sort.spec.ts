import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { dayFrom, mockDue, signIn } from './due-date-fixtures.js';
import type { DueRow } from './due-date-fixtures.js';

// The board sorts and filters requests by due date. The rows arrive newest first, as the server lists them.
const stamp = { created_at: '2026-01-01T12:00:00Z', updated_at: '2026-01-01T12:00:00Z', project: 'fixture', mine: true };
const rows: DueRow[] = [
  { ...stamp, id: 'sort-undated', title: 'No date yet', status: 'in_progress' },
  { ...stamp, id: 'sort-later', title: 'Due in a fortnight', status: 'in_progress', due_date: dayFrom(14) },
  { ...stamp, id: 'sort-week', title: 'Due in a week', status: 'in_progress', due_date: dayFrom(7) },
  { ...stamp, id: 'sort-late', title: 'Already late', status: 'in_progress', due_date: dayFrom(-2) },
  { ...stamp, id: 'sort-today', title: 'Due today', status: 'in_progress', due_date: dayFrom(0) },
  { ...stamp, id: 'sort-attention', title: 'Check the problem', status: 'need_attention', due_date: dayFrom(1) },
  { ...stamp, id: 'sort-question', title: 'Answer the question', status: 'needs_answer' },
  { ...stamp, id: 'sort-done-late', title: 'Finished after its day', status: 'done', due_date: dayFrom(-5) },
  { ...stamp, id: 'sort-done-soon', title: 'Finished early', status: 'done', due_date: dayFrom(3) },
];

const titles = (page: Page, lane: string) => page.locator(`[data-lane="${lane}"] .thread-select`);
const sort = (page: Page) => page.getByLabel('Sort', { exact: true });
const due = (page: Page) => page.getByLabel('Due', { exact: true });
// On a phone the sort and filters fold away under Filter and sort.
const showFilters = async (page: Page, phone: boolean) => { if (phone) await page.getByRole('button', { name: 'Filter and sort' }).click(); };

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`due date sort and filter on ${name}`, () => {
    test.use({ viewport });

    test('sorting by due date puts the soonest first and undated requests last, and Newest first restores the order', async ({ page }, testInfo) => {
      await mockDue(page, { mine: rows });
      await signIn(page, testInfo);
      await showFilters(page, name === 'phone');
      await expect(sort(page)).toHaveValue('newest');
      await expect(titles(page, 'work')).toHaveText(['No date yet', 'Due in a fortnight', 'Due in a week', 'Already late', 'Due today']);
      await sort(page).selectOption({ label: 'Due date, soonest first' });
      await expect(titles(page, 'work')).toHaveText(['Already late', 'Due today', 'Due in a week', 'Due in a fortnight', 'No date yet']);
      // A question waiting for your answer stays first in its lane, ahead of an earlier due date.
      await expect(titles(page, 'attention')).toHaveText(['Answer the question', 'Check the problem']);
      await expect(titles(page, 'finished')).toHaveText(['Finished after its day', 'Finished early']);
      await sort(page).selectOption({ label: 'Newest first' });
      await expect(titles(page, 'work')).toHaveText(['No date yet', 'Due in a fortnight', 'Due in a week', 'Already late', 'Due today']);
    });

    test('the due filter shows overdue, due this week, or undated requests, and a finished request is never overdue', async ({ page }, testInfo) => {
      await mockDue(page, { mine: rows });
      await signIn(page, testInfo);
      await showFilters(page, name === 'phone');
      await expect(due(page)).toHaveValue('any');

      await due(page).selectOption({ label: 'Overdue' });
      await expect(titles(page, 'work')).toHaveText(['Already late']);
      await expect(page.locator('[data-lane="attention"] .lane-empty')).toHaveText('No requests here.');
      await expect(page.locator('[data-lane="finished"] .lane-empty')).toHaveText('No requests here.');

      await due(page).selectOption({ label: 'Due in the next 7 days' });
      await expect(titles(page, 'work')).toHaveText(['Due in a week', 'Due today']);
      await expect(titles(page, 'attention')).toHaveText(['Check the problem']);
      await expect(titles(page, 'finished')).toHaveText(['Finished early']);

      await due(page).selectOption({ label: 'No due date' });
      await expect(titles(page, 'work')).toHaveText(['No date yet']);
      await expect(titles(page, 'attention')).toHaveText(['Answer the question']);
      await expect(page.locator('[data-lane="finished"] .lane-empty')).toHaveText('No requests here.');

      // The filter and sort work together.
      await due(page).selectOption({ label: 'Due in the next 7 days' });
      await sort(page).selectOption({ label: 'Due date, soonest first' });
      await expect(titles(page, 'work')).toHaveText(['Due today', 'Due in a week']);

      await due(page).selectOption({ label: 'Any due date' });
      await expect(titles(page, 'work')).toHaveCount(5);
    });
  });
}
