import { expect } from '@playwright/test';
import { addTicket, openPage, openProject, sheet, Then, When } from './shared.js';

When('I open the Calendar', ({ page }) => openPage(page, 'Calendar'));
When('I add the event {string} for today', async ({ page }, title: string) => {
  await page.getByRole('button', { name: 'New event', exact: true }).click();
  await sheet(page, 'New event').getByLabel('Title', { exact: true }).fill(title);
  await sheet(page, 'New event').getByRole('button', { name: 'Add event', exact: true }).click();
});
Then('the Calendar shows {string} and {string} today', async ({ page }, event: string, ticket: string) => {
  const now = new Date();
  const today = `${now.getDate()} ${now.toLocaleString('en-US', { month: 'long' })}`;
  await expect(page.getByRole('main').getByRole('button', { name: new RegExp(`${event}.*\\b${today}`) })).toBeVisible();
  await expect(page.getByRole('main').getByRole('link', { name: new RegExp(`${ticket}.*\\b${today}`) })).toBeVisible();
});

When('I set the goal {string} for {string}', async ({ page }, goal: string, project: string) => {
  await openPage(page, 'Goals');
  await page.getByRole('button', { name: 'New goal', exact: true }).click();
  const form = page.getByRole('form', { name: 'New goal', exact: true });
  await form.getByRole('button', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: project, exact: true }).click();
  await form.getByLabel('Goal name', { exact: true }).fill(goal);
  await form.getByRole('button', { name: 'Create goal', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: goal, exact: true })).toBeVisible();
});
When('I write the ticket {string} for the goal {string}', async ({ page }, title: string, goal: string) => {
  await openProject(page, 'Garden');
  await addTicket(page, title, { goal });
});
Then('the goal {string} is at {string}', async ({ page }, goal: string, progress: string) => {
  await openPage(page, 'Goals');
  await expect(page.getByRole('main').getByRole('listitem').filter({ hasText: goal })).toContainText(progress);
});

When('I schedule {string} for {string} every weekday at 9:00', async ({ page }, title: string, assignee: string) => {
  await openPage(page, 'Schedules');
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const form = sheet(page, 'New schedule');
  await form.getByRole('textbox', { name: 'Ticket', exact: true }).fill(title);
  await form.getByLabel('Time', { exact: true }).fill('09:00');
  await form.getByRole('button', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: 'Garden', exact: true }).click();
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name: assignee, exact: true }).click();
  await form.getByRole('button', { name: 'Create schedule', exact: true }).click();
});
When('I run {string} now', async ({ page }, title: string) => {
  await page.getByRole('button', { name: `More for ${title}`, exact: true }).click();
  await page.getByRole('button', { name: 'Run now', exact: true }).or(page.getByRole('menuitem', { name: 'Run now', exact: true })).click();
});
