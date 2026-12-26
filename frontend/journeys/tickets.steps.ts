import { expect, type Page } from '@playwright/test';
import { addTicket, Given, openPage, review, sheet, startTicket, Then, When } from './shared.js';

When('I start a new ticket', ({ page }) => startTicket(page));
Then('the new ticket is for {string}', ({ page }, project: string) => expect(sheet(page, 'New ticket').getByRole('button', { name: 'Project', exact: true })).toHaveText(project));
When('I ask for {string}', async ({ page }, task: string) => {
  await startTicket(page);
  await sheet(page, 'New ticket').getByLabel('Ticket title', { exact: true }).fill(task);
  await sheet(page, 'New ticket').getByRole('button', { name: 'Start', exact: true }).click();
});
Then('the ticket belongs to {string}', async ({ page }, project: string) => {
  // Sending a ticket opens it.
  const ticket = review(page);
  await ticket.getByText('Details', { exact: true }).click();
  await expect(ticket.getByText(`: ${project}`)).toBeVisible();
});
Then('the agent answers {string}', ({ page }, words: string) => expect(page.getByText(words).first()).toBeVisible({ timeout: 45_000 }));
When('I keep the result', async ({ page }) => {
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
});
Then('the ticket is done', ({ page }) => expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible());

const lane = (page: Page, name: string) => page.getByRole('region', { name, exact: true }).getByRole('article');

async function openTicket(page: Page, title: string) {
  await openPage(page, 'Board');
  await page.getByRole('button', { name: title, exact: true }).click();
  await expect(review(page).getByRole('heading', { name: title })).toBeVisible();
}

async function comment(page: Page, words: string) {
  const box = review(page).getByRole('textbox', { name: 'Add a comment', exact: true });
  const [, name, rest] = /^@(Claude Code) (.*)$/.exec(words) ?? [];
  if (name) {
    await box.pressSequentially(`@${name.slice(0, 2)}`);
    await expect(page.getByRole('option', { name: new RegExp(name) })).toBeVisible();
    await page.keyboard.press('Enter');
  }
  await box.pressSequentially(rest ?? words);
  await review(page).getByRole('button', { name: 'Comment', exact: true }).click();
}

const complete = (page: Page) => review(page).getByRole('button', { name: 'Complete', exact: true }).click();

Given('the ticket {string}', ({ page }, title: string) => addTicket(page, title));
Given('the ticket {string} is due today', ({ page }, title: string) => addTicket(page, title, { due: 'Today' }));
When('I write the ticket {string} for tomorrow', ({ page }, title: string) => addTicket(page, title, { due: 'Tomorrow' }));
When('I write the ticket {string} for {string}', ({ page }, title: string, assignee: string) => addTicket(page, title, { assignee }));

Then('the Board shows {string} under {string}', async ({ page }, title: string, name: string) => {
  await openPage(page, 'Board');
  await expect(lane(page, name).filter({ hasText: title })).toBeVisible();
});
Then('the Board shows {string} under {string}, due tomorrow', async ({ page }, title: string, name: string) => {
  await openPage(page, 'Board');
  const tomorrow = new Date();
  tomorrow.setDate(tomorrow.getDate() + 1);
  const month = tomorrow.toLocaleString('en-US', { month: 'short' });
  await expect(lane(page, name).filter({ hasText: title })).toContainText(new RegExp(`Due .*${month} ${tomorrow.getDate()}`));
});
When('I open the ticket {string}', ({ page }, title: string) => openTicket(page, title));
When('I give it to {string}', async ({ page }, name: string) => {
  await review(page).getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name, exact: true }).click();
});
Then('the ticket is with {string}', ({ page }, name: string) => expect(review(page).getByRole('button', { name: `Assignee: ${name}`, exact: true })).toBeVisible());
Then('the ticket says {string}', ({ page }, status: string) => expect(review(page).getByText(status, { exact: true }).first()).toBeVisible({ timeout: 45_000 }));
When('I comment {string}', ({ page }, words: string) => comment(page, words));
Then('I read the comment {string}', ({ page }, words: string) => expect(review(page).getByText(words)).toBeVisible());
When('I send it back with {string}', async ({ page }, words: string) => {
  await review(page).getByRole('textbox', { name: 'Add a comment', exact: true }).fill(words);
  await review(page).getByRole('button', { name: 'Send back', exact: true }).click();
});
When('I complete the ticket {string}', async ({ page }, title: string) => {
  await openTicket(page, title);
  await complete(page);
  await expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible();
});

Then('the agent asks {string}', ({ page }, question: string) => expect(review(page).getByText(question).first()).toBeVisible());
When('I answer {string}', async ({ page }, words: string) => {
  await review(page).getByLabel('Your answer', { exact: true }).fill(words);
  await review(page).getByRole('button', { name: 'Answer', exact: true }).click();
});
When('I approve the result', ({ page }) => review(page).getByRole('button', { name: 'Approve', exact: true }).click());

const inInbox = (page: Page, words: string) => page.getByRole('main').getByRole('button', { name: new RegExp(words) }).first();

When('I open the Inbox', ({ page }) => openPage(page, 'Inbox'));
Then('{string} needs me', ({ page }, title: string) => expect(page.getByRole('region', { name: 'Needs you', exact: true }).getByRole('button', { name: title, exact: true })).toBeVisible({ timeout: 45_000 }));
Then('I find {string} in the Inbox', async ({ page }, words: string) => {
  await openPage(page, 'Inbox');
  await expect(inInbox(page, words)).toBeVisible();
});
When('I open {string} from the Inbox', ({ page }, words: string) => inInbox(page, words).click());
Then('{string} finds {string} in the Inbox', async ({ teammates }, name: string, words: string) => {
  const { page } = teammates.get(name)!;
  await openPage(page, 'Inbox');
  await expect(inInbox(page, words)).toBeVisible();
});
When('{string} opens it, comments {string} and completes it', async ({ teammates }, name: string, words: string) => {
  const { page } = teammates.get(name)!;
  await inInbox(page, 'Assigned to you').click();
  await comment(page, words);
  await expect(review(page).getByText(words)).toBeVisible();
  await complete(page);
  await expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible();
});
