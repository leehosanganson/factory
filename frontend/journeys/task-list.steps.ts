import { expect, type Page } from '@playwright/test';
import { review, Then, When } from './shared.js';

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const list = (page: Page) => review(page).getByRole('region', { name: 'Tasks' });

When(/^I add the task "([^"]+)" for "([^"]+)"( without a wait)?$/, async ({ page }, text: string, who: string, noWait: string) => {
  await button(page, 'Add a task').click();
  const field = review(page).getByRole('textbox', { name: 'Task', exact: true });
  await field.fill(text);
  await button(page, 'Who').click();
  await button(page, who).click();
  if (noWait) {
    await button(page, 'When').click();
    await button(page, 'No wait').click();
  }
  await field.press('Enter');
  await expect(list(page)).toContainText(text);
  await expect(field).toBeHidden();
});
When('I start the tasks', async ({ page }) => {
  await button(page, 'Start').click();
});
Then('{string} and {string} are done in order', async ({ page }, first: string, second: string) => {
  await expect(list(page)).toContainText('2 of 3', { timeout: 45000 });
  await expect(list(page).locator('.task-row')).toContainText([first + 'ScoutDone', second + 'GuideDone']);
  await expect(review(page)).toContainText('Maple House and The Lantern');
  await expect(review(page)).toContainText('Birch Kitchen and Plum');
});
When('I complete my task and finish the ticket', async ({ page }) => {
  await button(page, 'Complete task').click();
  await expect(list(page)).toContainText('3 of 3');
  await button(page, 'Complete').click();
});
Then('I can retry the failed task and see it finish', async ({ page }) => {
  await expect(list(page)).toContainText('Failed', { timeout: 45000 });
  await button(page, 'Try again').click();
  await expect(list(page)).toContainText('1 of 1', { timeout: 45000 });
});
Then('{string} can complete their task but cannot start the search', async ({ page, users }, name: string) => {
  const member = users.get(name)!.page;
  await member.goto(page.url());
  await button(member, 'Complete task').click();
  await expect(list(member)).toContainText('1 of 2');
  await expect(button(member, 'Start')).toHaveCount(0);
});
Then('I see the dates task finish without reloading', async ({ page }) => {
  await expect(list(page)).toContainText('1 of 2');
  await expect(button(page, 'Start')).toBeVisible();
});

When('I plan two searches and my choice and start the ticket', async ({ page }) => {
  await page.getByLabel('Ticket title', { exact: true }).fill('Plan a trip to Lyon');
  for (const [text, who] of [['Find hotels', 'Scout'], ['Find restaurants', 'Guide'], ['Pick our favourites', 'You']]) {
    await button(page, 'Add a task').click();
    await page.getByPlaceholder('Task', { exact: true }).last().fill(text);
    await button(page, 'Who').last().click();
    await page.locator('.task-menu').getByRole('button', { name: who, exact: true }).click();
    if (who === 'Guide') {
      await button(page, 'When').last().click();
      await button(page, 'No wait').click();
    }
  }
  await button(page, 'Start now').click();
});
Then('I see Scout taking the first turn or its result', async ({ page }) => {
  await expect(list(page).locator('.task-row').first()).toContainText('Find hotelsScout');
  await expect(list(page).locator('.task-row').first()).toHaveAttribute('data-state', /running|done/, { timeout: 45000 });
});
When('I drag {string} before {string}', async ({ page }, from: string, to: string) => {
  const rows = list(page).locator('.task-row');
  await expect(rows.filter({ hasText: from }).getByRole('button')).toBeEnabled();
  await rows.filter({ hasText: from }).dragTo(rows.filter({ hasText: to }), { targetPosition: { x: 50, y: 3 } });
  await expect(rows.first()).toContainText(from);
  await expect(rows.first().getByRole('button')).toBeEnabled();
});
Then('{string} stays first when I reload', async ({ page }, text: string) => {
  await page.reload();
  await expect(list(page).locator('.task-row').first()).toContainText(text);
});
Then('{string} waits for {string}', async ({ page }, text: string, first: string) => {
  await expect(list(page).locator('.task-group').last()).toHaveText('After ' + first);
  await expect(list(page).locator('.task-row').last()).toContainText(text);
});
Then('only the run details have the instructions that Factory wrote', async ({ page }) => {
  await expect(review(page).locator('.submitted-specification')).toContainText('Your task: Find restaurants');
  await expect(review(page).locator('.discussion-text').filter({ hasText: 'Your task:' })).toHaveCount(0);
});
