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
