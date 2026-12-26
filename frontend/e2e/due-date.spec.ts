import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { card, dayFrom, dayWords, doneLateRow, futureRow, mockDue, overdueRow, signIn, teammateDatedRow, todayRow, undatedRow } from './due-date-fixtures.js';

const dueInput = (page: Page) => page.getByLabel('Due date', { exact: true });
const showDueEditor = async (page: Page) => {
  const dates = page.locator('[data-ticket-dates]');
  await expect(dates).toBeAttached();
  if (!await dates.isVisible()) await page.getByRole('button', { name: 'Add ticket fields' }).click();
  await dates.click();
  await expect(page.getByRole('button', { name: 'Save dates' })).toHaveCount(0);
};
const dueSummary = (page: Page) => page.getByRole('dialog', { name: 'Ticket review', exact: true }).locator('.thread-meta-line').first();

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`due dates on ${name}`, () => {
    test.use({ viewport });

    test('cards show the due day, "Due today", and an overdue warning only for open requests past their day', async ({ page }, testInfo) => {
      await mockDue(page);
      await signIn(page, testInfo);
      await expect(card(page, overdueRow.id).getByText(`Overdue · ${dayWords(overdueRow.due_date!)}`, { exact: true })).toHaveClass(/is-overdue/);
      const today = card(page, todayRow.id);
      const due = today.getByText('Due today', { exact: true });
      await expect(due).toBeVisible();
      await expect(today.locator('.ticket-owner')).toHaveCount(0);
      expect(await today.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
      await expect(card(page, todayRow.id).getByText(/Overdue/)).toHaveCount(0);
      await expect(card(page, futureRow.id).getByText(`Due ${dayWords(futureRow.due_date!)}`, { exact: true })).not.toHaveClass(/is-overdue/);
      // A finished request shows its day without the overdue warning, and an undated request shows no due line.
      await expect(card(page, doneLateRow.id).getByText(`Due ${dayWords(doneLateRow.due_date!)}`, { exact: true })).toBeVisible();
      await expect(card(page, doneLateRow.id).getByText(/Overdue/)).toHaveCount(0);
      await expect(card(page, undatedRow.id).getByText(/Due /)).toHaveCount(0);
    });

    test('the request page sets a due date, shows it on the card, then clears it', async ({ page }, testInfo) => {
      const saves = await mockDue(page);
      await signIn(page, testInfo);
      await card(page, undatedRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      await expect(dueSummary(page)).toHaveCount(0);
      await expect(dueInput(page)).toHaveValue('');
      await expect(page.getByRole('button', { name: 'Clear dates', exact: true })).toHaveCount(0);
      const next = dayFrom(14);
      await dueInput(page).fill(next);
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Dates saved.' })).toBeVisible();
      await expect(card(page, undatedRow.id).getByText(`Due ${dayWords(next)}`, { exact: true })).toBeVisible();
      expect(saves).toEqual([{ start_date: null, due_date: next, csrf: expect.any(String) }]);
      expect(saves[0].csrf).not.toBe('');

      await page.getByRole('button', { name: 'Clear dates', exact: true }).click();
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Dates cleared.' })).toBeVisible();
      await expect(dueInput(page)).toHaveValue('');
      await expect(card(page, undatedRow.id).getByText(/Due /)).toHaveCount(0);
      expect(saves[1]).toEqual({ start_date: null, due_date: null, csrf: expect.any(String) });
    });

    test('one add button reveals empty dates; quick choices save and undo', async ({ page }, info) => {
      const saves = await mockDue(page);
      await signIn(page, info);
      await card(page, undatedRow.id).locator('.thread-select').click();
      const dates = page.locator('[data-ticket-dates]');
      await expect(dates).toBeHidden();
      await showDueEditor(page);
      await page.getByRole('button', { name: 'Tomorrow', exact: true }).click();
      await expect(dates).toContainText(dayWords(dayFrom(1)));
      await page.getByRole('button', { name: 'Today', exact: true }).click();
      await expect(dates).toContainText(dayWords(dayFrom(0)));
      await page.locator('.action-toast').getByRole('button', { name: 'Undo' }).click();
      await expect(dates).toContainText(dayWords(dayFrom(1)));
      expect(saves.map(save => save.due_date)).toEqual([dayFrom(1), dayFrom(0), dayFrom(1)]);
    });

    test('a typed date saves once, when it is complete', async ({ page }, info) => {
      const saves = await mockDue(page);
      await signIn(page, info);
      await card(page, undatedRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      const next = dayFrom(14), [year, month, day] = next.split('-');
      // The browser of the tests writes dates as month, day, year.
      const type = (keys: string) => page.keyboard.type(keys);
      await dueInput(page).focus();
      await type(month + day + year.slice(0, 2));
      await expect(dueInput(page)).toBeFocused();
      expect(saves).toHaveLength(0);
      await type(year.slice(2));
      await expect(dueInput(page)).toHaveValue(next);
      expect(saves).toHaveLength(0);
      await page.keyboard.press('Enter');
      await expect(page.locator('[data-ticket-dates]')).toContainText(dayWords(next));
      await expect(dueInput(page)).toBeFocused();
      expect(saves.map(save => save.due_date)).toEqual([next]);
      // Half a date changes nothing when the person leaves the field.
      await page.keyboard.press('Backspace');
      await page.getByLabel('Start date', { exact: true }).focus();
      await expect(dueInput(page)).toHaveValue(next);
      expect(saves).toHaveLength(1);
    });

    test('a start date stands before the due date, and Undo takes it away', async ({ page }, testInfo) => {
      const saves = await mockDue(page);
      await signIn(page, testInfo);
      await card(page, futureRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      const start = page.getByLabel('Start date', { exact: true });
      // A start after the due date cannot be saved.
      await start.fill(dayFrom(8));
      await expect(page.getByRole('alert').filter({ hasText: 'Start must be on or before the due date.' })).toHaveCount(1);
      await expect(page.locator('.thread-due .error')).toBeVisible();
      expect(await start.evaluate((field: HTMLInputElement) => field.validity.rangeOverflow)).toBe(true);
      expect(saves).toHaveLength(0);
      await start.fill(dayFrom(2));
      await expect(dueSummary(page)).toHaveText(new RegExp(`Dates: ${dayWords(dayFrom(2))} – ${dayWords(futureRow.due_date!)}$`));
      expect(saves[0]).toMatchObject({ start_date: dayFrom(2), due_date: futureRow.due_date });
      await page.locator('.action-toast').getByRole('button', { name: 'Undo', exact: true }).click();
      await expect(dueSummary(page)).toHaveText(new RegExp(`Due date: ${dayWords(futureRow.due_date!)}$`));
      await expect(start).toHaveValue('');
      expect(saves[1]).toMatchObject({ start_date: null, due_date: futureRow.due_date });
    });

    test('a start date that a teammate sets leaves the due date as it was picked here', async ({ page }, testInfo) => {
      const row = { ...futureRow };
      await mockDue(page, { mine: [row] });
      await signIn(page, testInfo);
      await card(page, row.id).locator('.thread-select').click();
      await showDueEditor(page);
      await dueInput(page).fill(dayFrom(20));
      await expect(page.locator('.action-toast')).toContainText('Dates saved.');
      // The teammate changes the saved pair, not the fixture's pre-save defaults.
      await page.route('**/ui/api/v1/threads/' + row.id, route => route.fulfill({ json: {
        thread: { ...row, start_date: dayFrom(3), due_date: dayFrom(20) }, jobs: [], read_only: false,
      } }));
      await expect(page.getByLabel('Start date', { exact: true })).toHaveValue(dayFrom(3), { timeout: 15_000 });
      await expect(dueInput(page)).toHaveValue(dayFrom(20));
    });

    test('Undo on the toast writes the previous due date back, including no date', async ({ page }, testInfo) => {
      const saves = await mockDue(page);
      await signIn(page, testInfo);
      const undo = page.locator('.action-toast').getByRole('button', { name: 'Undo', exact: true });
      // An undated request gets a date; Undo clears it again.
      await card(page, undatedRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      const next = dayFrom(14);
      await dueInput(page).fill(next);
      await expect(card(page, undatedRow.id).getByText(`Due ${dayWords(next)}`, { exact: true })).toBeVisible();
      await undo.click();
      await expect(card(page, undatedRow.id).getByText(/Due /)).toHaveCount(0);
      await expect(dueInput(page)).toHaveValue('');
      expect(saves.map((save) => save.due_date)).toEqual([next, null]);
      await expect(page.locator('.action-toast')).toHaveCount(0);

      // A dated request moves to a new date; Undo puts its old date back.
      await page.getByRole('button', { name: 'Close', exact: true }).click();
      await card(page, futureRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      await dueInput(page).fill(dayFrom(30));
      await expect(card(page, futureRow.id).getByText(`Due ${dayWords(dayFrom(30))}`, { exact: true })).toBeVisible();
      await undo.click();
      await expect(card(page, futureRow.id).getByText(`Due ${dayWords(futureRow.due_date!)}`, { exact: true })).toBeVisible();
      await expect(dueInput(page)).toHaveValue(futureRow.due_date!);
      expect(saves.map((save) => save.due_date)).toEqual([next, null, dayFrom(30), futureRow.due_date]);
    });

    test('an overdue request shows its warning on the request page and the warning goes once it is moved', async ({ page }, testInfo) => {
      const saves = await mockDue(page);
      await signIn(page, testInfo);
      await card(page, overdueRow.id).locator('.thread-select').click();
      const summary = dueSummary(page);
      await expect(summary).toHaveText(new RegExp(`Due date: ${dayWords(overdueRow.due_date!)} · Overdue$`));
      await showDueEditor(page);
      await expect(dueInput(page)).toHaveValue(overdueRow.due_date!);
      await dueInput(page).fill(dayFrom(5));
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Dates saved.' })).toBeVisible();
      await expect(card(page, overdueRow.id).getByText(/Overdue/)).toHaveCount(0);
      await expect(summary).toHaveText(new RegExp(`Due date: ${dayWords(dayFrom(5))}$`));
      await expect(card(page, overdueRow.id).getByText(`Due ${dayWords(dayFrom(5))}`, { exact: true })).toBeVisible();
      expect(saves[0].due_date).toBe(dayFrom(5));
    });

    test('a failed due date save says so plainly and keeps the card as it was', async ({ page }, testInfo) => {
      await mockDue(page, { failSave: true });
      await signIn(page, testInfo);
      await card(page, futureRow.id).locator('.thread-select').click();
      await showDueEditor(page);
      await dueInput(page).fill(dayFrom(30));
      await expect(page.locator('[data-message="error"]').filter({ hasText: 'The dates were not saved. Try again.' })).toBeVisible();
      await expect(card(page, futureRow.id).getByText(`Due ${dayWords(futureRow.due_date!)}`, { exact: true })).toBeVisible();
    });

    test('a teammate sees the due date read-only on the card and the request, with no date input', async ({ page }, testInfo) => {
      await mockDue(page);
      await signIn(page, testInfo);
      await page.getByRole('button', { name: 'Everyone', exact: true }).click();
      await expect(card(page, teammateDatedRow.id).getByText(`Due ${dayWords(teammateDatedRow.due_date!)}`, { exact: true })).toBeVisible();
      await card(page, teammateDatedRow.id).locator('.thread-select').click();
      await expect(dueSummary(page)).toHaveText(new RegExp(`Due date: ${dayWords(teammateDatedRow.due_date!)}$`));
      await expect(page.locator('[data-ticket-dates]')).toHaveCount(0);
      await expect(dueInput(page)).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Save dates', exact: true })).toHaveCount(0);
    });
  });
}
