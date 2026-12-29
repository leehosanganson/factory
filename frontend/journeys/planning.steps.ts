import { expect, type Page } from '@playwright/test';
import { addTicket, awayFromMidnight, choose, openPage, openProject, sheet, Then, When } from './shared.js';

When('I open the Calendar', ({ page }) => openPage(page, 'Calendar'));
When('I add the event {string} for today', async ({ page }, title: string) => {
  await awayFromMidnight();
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

async function openGoal(page: Page, goal: string) {
  await openPage(page, 'Goals');
  await page.getByRole('main').getByRole('link', { name: goal, exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: goal, exact: true })).toBeVisible();
}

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
When('I enter the goal due date {string} without saving', async ({ page }, date: string) => {
  await page.getByLabel('Due date', { exact: true }).fill(date);
});
When('I save {string} for the same goal in another tab', async ({ page }, date: string) => {
  const tab = await page.context().newPage();
  await tab.goto(page.url());
  await tab.getByLabel('Due date', { exact: true }).fill(date);
  await tab.getByRole('button', { name: 'Save due date' }).click();
  await expect(tab.getByRole('button', { name: 'Clear due date' })).toBeVisible();
  await tab.close();
});
Then('the goal due date still reads {string}', async ({ page }, date: string) => {
  await expect(page.getByLabel('Due date', { exact: true })).toHaveValue(date);
});
When('I write the ticket {string} for the goal {string}', async ({ page }, title: string, goal: string) => {
  await openProject(page, 'Garden');
  await addTicket(page, title, { goal });
});
When('I write the ticket {string} for the goal {string} in another tab', async ({ page, factory }, title: string, goal: string) => {
  await expect(page.getByText('No tickets yet.')).toBeVisible();
  const tab = await page.context().newPage();
  await tab.goto(factory.url);
  await openProject(tab, 'Garden');
  await addTicket(tab, title, { goal });
  await tab.close();
});
Then('the open goal shows the ticket {string}', async ({ page }, title: string) => {
  await expect(page.getByRole('main').getByRole('link', { name: title, exact: true })).toBeVisible({ timeout: 30000 });
});
Then('the goal {string} is at {string}', async ({ page }, goal: string, progress: string) => {
  await openGoal(page, goal);
  await expect(page.getByRole('main').getByText(progress, { exact: true })).toBeVisible();
});

When('I set its due date in the past', async ({ page }) => {
  const dates = page.locator('[data-ticket-dates]');
  if (!await dates.isVisible()) await page.getByRole('button', { name: 'Add ticket fields' }).click();
  await dates.click();
  await page.getByLabel('Due date', { exact: true }).fill('2020-01-01');
  await expect(page.getByText('Dates saved.', { exact: true })).toBeVisible();
});
Then('the Board shows one late ticket {string}', async ({ page }, title: string) => {
  await openPage(page, 'Board');
  const late = page.locator('.request-card').filter({ has: page.locator('.is-overdue') });
  await expect(late).toHaveCount(1);
  await expect(late).toContainText(title);
});
Then('the goal {string} has one late ticket {string}', async ({ page }, goal: string, title: string) => {
  await openPage(page, 'Goals');
  await expect(page.getByRole('listitem').filter({ hasText: goal })).toContainText('1 ticket late');
  await page.getByRole('link', { name: goal, exact: true }).click();
  await expect(page.getByText('1 ticket late')).toBeVisible();
  await expect(page.getByRole('listitem').filter({ hasText: title })).toContainText('Overdue');
});
Then('no tickets are late in this goal', async ({ page }) => {
  await expect(page.getByRole('main')).not.toContainText(/ticket late|Overdue/);
});

const plan = (page: Page) => page.getByRole('region', { name: 'Proposed tickets', exact: true });
When('I make {string} the planner of the goal {string}', async ({ page }, planner: string, goal: string) => {
  await openGoal(page, goal);
  await page.getByRole('button', { name: 'Planner: No one', exact: true }).click();
  await page.getByRole('menuitemradio', { name: planner, exact: true }).click();
});
Then('the goal {string} waits with {int} proposals', async ({ page }, goal: string, count: number) => {
  await openPage(page, 'Goals');
  await expect(page.getByRole('main').getByRole('listitem').filter({ hasText: goal })).toContainText(`Review ${count} proposals`, { timeout: 45_000 });
});
When('I add the proposals {string} and {string} to the goal {string}', async ({ page }, first: string, second: string, goal: string) => {
  await openGoal(page, goal);
  for (const title of [first, second]) await plan(page).getByRole('checkbox', { name: title, exact: true }).check();
  await plan(page).getByRole('button', { name: 'Add 2 tickets', exact: true }).click();
});
Then('the goal {string} has the tickets {string} and {string}', async ({ page }, goal: string, first: string, second: string) => {
  await openGoal(page, goal);
  for (const title of [first, second]) await expect(page.getByRole('region', { name: 'Tickets', exact: true }).getByRole('link', { name: title, exact: true })).toBeVisible();
});

When('I schedule {string} in {string} for {string} every weekday at 9:00', async ({ page }, title: string, project: string, assignee: string) => {
  await openPage(page, 'Schedules');
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const form = sheet(page, 'New schedule');
  await form.getByRole('textbox', { name: 'Ticket', exact: true }).fill(title);
  await form.getByText('Days', { exact: true }).click();
  for (const day of ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday']) {
    const pressed = String(!day.startsWith('S'));
    const button = form.getByRole('group', { name: 'Days', exact: true }).getByRole('button', { name: day, exact: true });
    if (await button.getAttribute('aria-pressed') !== pressed) await button.click();
    await expect(button).toHaveAttribute('aria-pressed', pressed);
  }
  await form.getByLabel('Time', { exact: true }).fill('09:00');
  await form.getByRole('button', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: project, exact: true }).click();
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name: assignee, exact: true }).click();
  await form.getByRole('button', { name: 'Create schedule', exact: true }).click();
});
Then('the schedule of {string} says {string}', async ({ page }, title: string, words: string) => {
  await expect(sheet(page, 'New schedule')).toBeHidden();
  await expect(page.getByRole('main').getByRole('article').filter({ hasText: title }).getByRole('img', { name: new RegExp(`^${words}`) })).toBeVisible();
});
When('I run {string} now', async ({ page }, title: string) => {
  await page.getByRole('button', { name: `More for ${title}`, exact: true }).click();
  await page.getByRole('button', { name: 'Run now', exact: true }).or(page.getByRole('menuitem', { name: 'Run now', exact: true })).click();
});

const weekStep = (page: Page, to: 'Next' | 'Previous') => page.getByRole('button', { name: `${to} week`, exact: true }).click();
const events = (page: Page, title: string) => page.getByRole('main').getByRole('button', { name: new RegExp(`^Event: ${title}`) });

When('I add the event {string} for every week', async ({ page }, title: string) => {
  await openPage(page, 'Calendar');
  await page.getByRole('button', { name: 'New event', exact: true }).click();
  const form = sheet(page, 'New event');
  await form.getByLabel('Title', { exact: true }).fill(title);
  await choose(page, form.getByLabel('Repeats', { exact: true }), /^Every \w+day$/);
  await form.getByRole('button', { name: 'Add event', exact: true }).click();
  await expect(form).toBeHidden();
});
Then('the Calendar shows {string} next week', async ({ page }, title: string) => {
  await page.getByRole('group', { name: 'Calendar view' }).getByRole('button', { name: 'Week', exact: true }).click();
  await expect(events(page, title)).toBeVisible();
  await weekStep(page, 'Next');
  await expect(events(page, title)).toBeVisible();
});
When('I delete {string} of next week only', async ({ page }, title: string) => {
  await events(page, title).click();
  await expect(page.getByRole('dialog').getByRole('button', { name: /^Only / })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('button', { name: 'Delete event', exact: true }).click();
  await page.getByRole('dialog', { name: /^Delete this/ }).getByRole('button', { name: 'Delete', exact: true }).click();
});
Then('the Calendar does not show {string} next week', ({ page }, title: string) => expect(events(page, title)).toHaveCount(0));
Then('the Calendar shows {string} the week after', async ({ page }, title: string) => {
  await weekStep(page, 'Next');
  await expect(events(page, title)).toBeVisible();
});

Then('the summary of this week has {string} under {string}', async ({ page }, words: string, heading: string) => {
  await openPage(page, 'Inbox');
  await page.getByRole('link', { name: 'This week', exact: true }).click();
  await expect(page.getByRole('region', { name: new RegExp(`^${heading}`) })).toContainText(words);
});
