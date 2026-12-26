import { chooseOption, nativeField } from './controls.js';
import { openBoardFilters } from './navigation.js';
import { expect, test } from './fixture.js';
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
  { ...stamp, id: 'closed', title: 'Completed late', status: 'done', completed_at: stamp.updated_at, due_date: dayFrom(-4) },
  { ...stamp, id: 'sort-done-late', title: 'Finished after its day', status: 'done', due_date: dayFrom(-5) },
  { ...stamp, id: 'sort-done-soon', title: 'Finished early', status: 'done', due_date: dayFrom(3) },
];

const titles = (page: Page, lane: string) => page.locator(`[data-lane="${lane}"] .thread-select`);
const sort = (page: Page) => page.getByLabel('Sort', { exact: true });
const due = (page: Page) => page.getByRole('region', { name: 'Filter and sort' }).getByLabel('Due', { exact: true });

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`due date sort and filter on ${name}`, () => {
    test.use({ viewport });

    test('sorting by due date puts the soonest first and undated requests last, and Newest first restores the order', async ({ page }, testInfo) => {
      await mockDue(page, { mine: rows });
      await signIn(page, testInfo);
      await openBoardFilters(page);
      await expect(nativeField(sort(page))).toHaveValue('newest');
      await expect(titles(page, 'work')).toHaveText(['No date yet', 'Due in a fortnight', 'Due in a week', 'Already late', 'Due today']);
      await chooseOption(sort(page), { label: 'Due date, soonest first' });
      await expect(titles(page, 'work')).toHaveText(['Already late', 'Due today', 'Due in a week', 'Due in a fortnight', 'No date yet']);
      // A question waiting for your answer stays first in its lane, ahead of an earlier due date.
      await expect(titles(page, 'attention')).toHaveText(['Answer the question', 'Check the problem']);
      await expect(titles(page, 'finished')).toHaveText(['Finished after its day', 'Finished early']);
      await chooseOption(sort(page), { label: 'Newest first' });
      await expect(titles(page, 'work')).toHaveText(['No date yet', 'Due in a fortnight', 'Due in a week', 'Already late', 'Due today']);
    });

    test('the due filter shows overdue, due this week, or undated requests, and a finished request is never overdue', async ({ page }, testInfo) => {
      await mockDue(page, { mine: rows });
      await signIn(page, testInfo);
      await openBoardFilters(page);
      await expect(nativeField(due(page))).toHaveValue('any');

      await chooseOption(due(page), { label: 'Overdue' });
      await expect(titles(page, 'work')).toHaveText(['Already late']);
      if (name === 'phone') await expect(page.locator('[data-lane="attention"]')).toHaveCount(0);
      else {
        await expect(page.locator('[data-lane="attention"] .lane-count')).toHaveText('0');
        await expect(page.locator('[data-lane="attention"] .ticket-stack')).toBeEmpty();
      }
      // The filter hides the requests that need you, so the board says so rather than All clear.
      await expect(page.locator('.hidden-needs-you')).toContainText('2 need you · hidden by filter');
      await expect(page.locator('[data-lane="finished"] .lane-count')).toHaveText('1');
      await expect(titles(page, 'finished')).toHaveText(['Finished after its day']);
      await expect(page.locator('[data-thread-id="closed"]')).toHaveCount(0);

      await chooseOption(due(page), { label: 'Due in the next 7 days' });
      await expect(titles(page, 'work')).toHaveText(['Due in a week', 'Due today']);
      await expect(titles(page, 'attention')).toHaveText(['Check the problem']);
      await expect(titles(page, 'finished')).toHaveText(['Finished early']);

      await chooseOption(due(page), { label: 'No due date' });
      await expect(titles(page, 'work')).toHaveText(['No date yet']);
      await expect(titles(page, 'attention')).toHaveText(['Answer the question']);
      // An empty lane keeps its place on a computer and is left out on a phone.
      if (name === 'phone') await expect(page.locator('[data-lane="finished"]')).toHaveCount(0);
      else {
        await expect(page.locator('[data-lane="finished"] .lane-count')).toHaveText('0');
        await expect(page.locator('[data-lane="finished"] .ticket-stack')).toBeEmpty();
      }

      // The filter and sort work together.
      await chooseOption(due(page), { label: 'Due in the next 7 days' });
      await chooseOption(sort(page), { label: 'Due date, soonest first' });
      await expect(titles(page, 'work')).toHaveText(['Due today', 'Due in a week']);

      await chooseOption(due(page), { label: 'Any due date' });
      await expect(titles(page, 'work')).toHaveCount(5);
    });
  });
}
