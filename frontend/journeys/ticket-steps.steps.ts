import { expect } from '@playwright/test';
import { review, sheet, startTicket, Then, When } from './shared.js';

When('I give {string} to Claude Code and Tester', async ({ page }, title: string) => {
  await startTicket(page);
  const form = sheet(page, 'New ticket');
  await form.getByLabel('Ticket title', { exact: true }).fill(title);
  await form.getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Claude Code', exact: true }).click();
  await expect(form.getByRole('button', { name: 'Check: Skip check' })).toHaveCount(0);
  await form.getByRole('button', { name: 'Add success criteria' }).click();
  await form.getByLabel('Success criteria', { exact: true }).fill('The note names bread');
  await form.getByRole('button', { name: 'Check: Skip check' }).click();
  await page.getByRole('menuitemradio', { name: 'Tester', exact: true }).click();
  await form.getByRole('button', { name: 'Start now', exact: true }).click();
  await expect(review(page)).toBeVisible();
});
Then('I see Build, Check and Approve in order', async ({ page }) => {
  await expect(review(page).getByRole('list', { name: 'Ticket steps' }).getByRole('listitem')).toHaveText([/Build:.*Claude Code/, /Check:.*Tester/, /Approve:.*You/]);
  await review(page).getByRole('button', { name: 'Close', exact: true }).click();
});
Then('one card for {string} names the agent working on it', async ({ page }, title: string) => {
  const card = page.getByRole('article').filter({ hasText: title });
  await expect(card).toHaveCount(1);
  await expect(card).toContainText(/Claude Code is |Tester is /);
});
When('I try to assign {string} to Tester during the build', async ({ page }, title: string) => {
  const card = page.getByRole('article').filter({ hasText: title });
  await expect(card).toContainText('Claude Code is building');
  await card.getByRole('button', { name: /Assignee: Claude Code/ }).click();
  await page.getByRole('menuitemradio', { name: 'Tester', exact: true }).click();
});
Then('the Board keeps Claude Code and says the step is running', async ({ page }) => {
  await expect(page.getByText('This step is already running.', { exact: true }).filter({ visible: true }).first()).toBeVisible();
  await expect(page.getByRole('article').getByRole('button', { name: /Assignee: Claude Code/ })).toBeVisible();
});
Then('the proof for the recipe says {string}', async ({ page }, words: string) => {
  await expect(review(page).getByRole('region', { name: 'Success criteria' })).toContainText(words, { timeout: 45_000 });
});
When('I remove the recipe criterion', async ({ page }) => {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Remove The note names bread' }).press('Enter');
  await expect(ticket.getByText('Check out of date')).toBeVisible();
  await ticket.getByRole('button', { name: 'Close', exact: true }).click();
});
When('I edit the recipe criterion and ask for another check', async ({ page }) => {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Edit The note names bread' }).click();
  const field = ticket.getByRole('textbox', { name: 'Criterion', exact: true });
  await field.fill('The recipe names bread');
  await field.press('Enter');
  await expect(ticket.getByText('Check out of date')).toBeVisible();
  await expect(ticket.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await ticket.getByRole('button', { name: 'Check again' }).click();
  // Leaving the pointer over the confirmation keeps it above Approve.
  await ticket.getByRole('button', { name: 'Edit The recipe names bread' }).hover();
  await expect(ticket.getByRole('button', { name: 'Approve', exact: true })).toBeVisible({ timeout: 45_000 });
});
Then('I see the recipe builder try correction 2', async ({ page }) => {
  await expect(review(page).locator('.ticket-steps')).toContainText('Correction 2', { timeout: 45_000 });
});
Then('the ticket explains why the new plan stopped', async ({ page }) => {
  const card = review(page).locator('.discussion-question');
  await expect(card.locator('[data-kind=question]')).toHaveText(/The new plan did not help\.\n1: I added more toast\.\n2: I tried toast with butter\.\nMet 0 of 1\. Bread missing\.\nWhat should the builder try next\?/, { useInnerText: true });
  await expect(card).not.toContainText('Not checked');
  await expect(review(page).locator('.ticket-steps')).toContainText('New plan failed · Correction 2');
  await expect(review(page).locator('.decision-review')).toHaveText('New plan failed · Correction 2');
});
Then('I can send the recipe back or take over', async ({ page }) => {
  const decision = review(page).getByRole('region', { name: 'Decision' });
  await expect(decision.getByRole('button', { name: 'Send back' })).toBeVisible();
  await expect(decision.getByRole('button', { name: 'Take over' })).toBeVisible();
});
When('I send the recipe back for one more check', async ({ page }) => {
  await review(page).getByRole('region', { name: 'Decision' }).getByRole('button', { name: 'Send back' }).click();
  // The count starts again. One correction can take less time than the gap between two looks, so any step up to the first correction counts.
  await expect(review(page).locator('.ticket-steps')).toContainText(/(Building|Checking)$|Correction 1/, { timeout: 45_000 });
});
Then('the empty comment field has focus and no work started', async ({ page }) => {
  await expect(review(page).locator('#thread-comment')).toBeFocused();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeEnabled();
});

When('I note {string} on the bread line', async ({ page }, words: string) => {
  const button = review(page).getByRole('button', { name: /Add a note to .*Bread/ });
  if (await page.evaluate(() => matchMedia('(hover: none)').matches)) await button.locator('..').tap();
  else await button.click();
  await page.getByLabel(/Note on .*Bread/).fill(words);
  await page.getByRole('button', { name: 'Done', exact: true }).click();
});

When('I write {string} and send the ticket back', async ({ page }, words: string) => {
  const ticket = review(page);
  await ticket.locator('#thread-comment').fill(words);
  await ticket.getByRole('region', { name: 'Decision' }).getByRole('button', { name: 'Send back' }).click();
});

Then('I see {string} in the discussion', async ({ page }, words: string) => {
  await expect(review(page).locator('.thread-block').filter({ hasText: words })).toBeVisible();
  await expect(review(page).locator('#thread-comment')).toHaveValue('');
});

Then('the decision comes back to me after three checks', async ({ page }) => {
  await expect(review(page).getByRole('region', { name: 'Success criteria' })).toContainText('Correction 2', { timeout: 45_000 });
  await expect(review(page).getByRole('button', { name: 'Take over' })).toBeVisible({ timeout: 45_000 });
});
When('I change the next check from {string} to {string}', async ({ page }, from: string, to: string) => {
  await review(page).getByRole('button', { name: 'Check: ' + from, exact: true }).click();
  await page.getByRole('menuitemradio', { name: to, exact: true }).click();
  if (to === 'Auditor') await expect(review(page).getByRole('button', { name: 'Check: ' + to, exact: true })).toBeVisible();
});
When('I choose {string} for the queued build', async ({ page }, choice: string) => {
  await review(page).getByRole('button', { name: 'Build: Claude Code', exact: true }).click();
  await page.getByRole('menuitemradio', { name: choice, exact: true }).click();
});
Then('the ticket is ready to start in Todo', async ({ page }) => {
  await expect(review(page).locator('.ticket-state')).toHaveText('Todo');
  await expect(review(page).getByRole('button', { name: 'Start', exact: true })).toBeEnabled();
});
When('I stop the queued agent', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Stop', exact: true }).click();
  await review(page).getByRole('group', { name: 'Confirm stop' }).getByRole('button', { name: 'Stop', exact: true }).click();
});
When('I start the stopped agent again', ({ page }) => review(page).getByRole('button', { name: 'Start again' }).click());
Then('Claude Code starts building with my answer', async ({ page }) => {
  const steps = review(page).locator('.ticket-steps');
  await expect(steps).toContainText('Building');
  await expect(steps.locator('[aria-current=step]')).toContainText('Claude Code');
  await expect(steps).not.toContainText('Checking again');
});
Then('Tester gets the answer as ordinary work', async ({ page }) => {
  await expect(review(page).getByRole('button', { name: 'Assignee: Tester' })).toBeVisible();
});
Then('Tester has the next turn', async ({ page }) => {
  await expect(review(page).locator('[aria-current=step]')).toContainText('Tester', { timeout: 45_000 });
  await expect(review(page).getByRole('button', { name: 'Start again' })).toHaveCount(0);
});
Then('I am working on the ticket myself', async ({ page }) => {
  await expect(review(page).locator('.ticket-state')).toHaveText('Working', { timeout: 45_000 });
  await expect(review(page).getByRole('button', { name: 'Start again' })).toHaveCount(0);
  await expect(review(page).getByRole('button', { name: 'Complete', exact: true })).toBeEnabled();
});
Then('I can approve without sending the recipe back', async ({ page }) => {
  const decision = review(page).getByRole('region', { name: 'Decision' });
  await expect(decision.getByRole('button', { name: 'Approve', exact: true })).toBeVisible({ timeout: 45_000 });
  await expect(decision.getByRole('button', { name: 'Send back' })).toHaveCount(0);
});
When('I move my check to Todo and then to Backlog', async ({ page }) => {
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByText('Move to Todo', { exact: true }).click();
  await expect(review(page).locator('.ticket-state')).toHaveText('Todo');
  await review(page).getByRole('button', { name: 'Close', exact: true }).click();
  const card = page.getByRole('article').filter({ hasText: 'Write the recipe slowly' });
  await card.hover();
  await card.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Move to Backlog' }).click();
  await expect(page.getByRole('button', { name: 'Backlog 1' })).toBeVisible();
});
When('I bring my check back to Todo', async ({ page }) => {
  await page.reload();
  const toggle = page.getByRole('button', { name: 'Backlog 1' });
  await expect(toggle).toBeVisible();
  if (await toggle.getAttribute('aria-expanded') !== 'true') await toggle.click();
  await page.getByRole('button', { name: 'Write the recipe slowly' }).click({ button: 'right' });
  await page.getByRole('menuitem', { name: 'Move to Todo' }).click();
  await expect(page.getByRole('button', { name: 'Backlog 0' })).toBeVisible();
});
When('I complete my own work', ({ page }) => review(page).getByRole('button', { name: 'Complete', exact: true }).click());
When('I wait for the recipe build to start', async ({ page }) => {
  await expect(page.getByRole('article').filter({ hasText: 'Write the recipe slowly' })).toContainText('Claude Code is building');
});
Then('there is no line of ticket steps', ({ page }) => expect(review(page).getByRole('list', { name: 'Ticket steps' })).toHaveCount(0));

When('I choose Tester to check and start Claude Code', async ({ page }) => {
  await review(page).getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('button', { name: 'Check', exact: true }).click();
  await page.getByRole('option', { name: 'Tester', exact: true }).click();
  await expect(page.getByRole('menuitemradio', { name: /Tester|Any agent/ })).toHaveCount(0);
  const started = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().endsWith('/agent'));
  await page.getByRole('menuitemradio', { name: /Claude Code.*Start/ }).click();
  expect(await (await started).json()).toMatchObject({ job: { status: 'queued' }, thread: { ticket_turn: 'build' } });
});

Then('I can start Claude Code alone with Skip check', async ({ page }) => {
  await review(page).getByRole('button', { name: /^Assignee:/ }).click();
  await expect(page.getByRole('button', { name: 'Check', exact: true })).toHaveText('Skip check');
  await page.getByRole('menuitemradio', { name: /Claude Code.*Start/ }).click();
  await expect(review(page).getByRole('button', { name: /^Assignee: Claude Code/ })).toBeVisible();
  await expect(review(page).getByRole('list', { name: 'Ticket steps' })).toHaveCount(0);
});
