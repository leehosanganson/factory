import { expect, type Page } from '@playwright/test';
import { addTicket, awayFromMidnight, choose, openPage, openProject, sheet, Given, Then, When } from './shared.js';

const seedGoal = 'Open the seed library';
Given('a garden goal with twelve tickets', async ({ page }) => {
  const description = `Open the **seed library** in time for the spring swap. Neighbours should be able to find a variety, reserve a packet and collect it at the garden gate without signing up for an account.

- Match the [seed list](#request/seed-7) to the labelled drawers.
- Check that [reservations](#request/seed-1) work when two people ask for the last packet.
- Put the pickup hours and a map on every confirmation.

**On swap day**

Keep a printed list at the gate for anyone who arrives without a phone. Each packet needs a variety name, the year it was saved and a short note about where it grows best.

After the last pickup, count the packets left in each drawer. Compare those counts with the seed list before the next weekend. Check any difference against the paper list.

We are ready when a new volunteer can run a practice pickup from start to finish.`;
  const titles = ['Fix duplicate reservations', 'Choose a pickup window', 'Print the packet labels', 'Map the garden entrance', 'Invite the gate team', 'Run a practice pickup', 'Publish the seed list', 'Add a variety filter', 'Show the pickup hours', 'Sort the seed drawers', 'Count last year’s packets', 'Collect growing tips'];
  const origin = new URL(page.url()).origin;
  const { csrf, principal_id: owner } = await (await page.request.get(origin + '/ui/session')).json();
  const base = origin + '/ui/api/v1/';
  const { projects } = await (await page.request.get(base + 'project-groups')).json();
  const project = projects.find((item: { name: string }) => item.name === 'Garden').folders[0];
  async function save(method: string, path: string, data?: object) {
    return page.request.fetch(base + path, { method, data, failOnStatusCode: true,
      headers: { Origin: origin, 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() } });
  }
  const { goal } = await (await save('POST', 'goals', { project, name: seedGoal, owner, due_date: '2027-03-14' })).json();
  const ids: string[] = [];
  for (const [index, task] of titles.entries()) {
    const { thread } = await (await save('POST', 'threads', { repository: project, task, start: false })).json();
    ids.push(thread.id);
    const path = 'threads/' + thread.id;
    await save('PUT', path + '/goal', { goal_id: goal.id });
    if (index === 3) await save('PUT', path + '/working', { working: true, shown: { owner: '', agent: '', step: '', revision: thread.owner_revision ?? 0 } });
    if (index >= 6) await save('POST', path + '/complete');
    else await save('PUT', path + '/due-date', { due_date: ['2027-01-07', '2027-01-05', '2020-12-30', '2027-01-09', '2027-02-10', '2027-03-10'][index] });
  }
  await save('PUT', 'goals/' + goal.id, { description: description.replace('seed-7', ids[6]).replace('seed-1', ids[0]) });
});
When('I open the seed library goal from Goals', ({ page }) => openGoal(page, seedGoal));
Then('I see six of twelve tickets done', async ({ page }) => {
  await expect(page.getByText('6 of 12 done', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Done 6' })).toHaveAttribute('aria-expanded', 'false');
  await expect(page.getByText('Fix duplicate reservations')).toBeVisible();
  await expect(page.getByRole('region', { name: 'In progress' })).toContainText('Map the garden entrance');
  await expect(page.locator('.goal-story li')).toHaveCount(3);
  await expect(page.getByText('On swap day')).not.toBeInViewport();
  await expect(page.getByRole('link', { name: 'seed list', exact: true })).toHaveAttribute('href', /#request\//);
  await expect(page.getByRole('link', { name: 'seed list', exact: true })).not.toHaveAttribute('target');
});
When('I open the finished tickets', async ({ page }) => {
  await page.getByRole('button', { name: 'Done 6' }).click();
  await page.getByText('Collect growing tips').scrollIntoViewIfNeeded();
  await expect(page.getByText('Publish the seed list')).toBeVisible();
});
When('I read the whole goal description', async ({ page }) => {
  await page.getByRole('button', { name: 'Show more', exact: true }).click();
  await page.locator('.goal-story').evaluate(node => node.scrollIntoView({ block: 'start' }));
  await expect(page.getByText('On swap day')).toBeInViewport();
});
When('I edit the seed library deadline', async ({ page }) => {
  await page.getByRole('button', { name: 'Show less', exact: true }).click();
  await page.getByRole('button', { name: /(set|change) due date$/i }).click();
});
When('I change the seed library deadline', async ({ page }) => {
  await page.getByLabel('Due date', { exact: true }).fill('2027-03-21');
  await page.getByRole('button', { name: 'Save due date' }).click();
  await expect(page.getByRole('button', { name: /(set|change) due date$/i })).toContainText('21');
});
async function goalActions(page: Page) {
  await page.getByRole('button', { name: 'More goal actions' }).click();
}
When('I open the goal actions', ({ page }) => goalActions(page));
When('I close the seed library goal', async ({ page }) => {
  await page.getByText('Close goal', { exact: true }).click();
  await expect(page.locator('.goal-state')).toHaveText('Closed');
});
Then('I can reopen the seed library goal', async ({ page }) => {
  await goalActions(page);
  await page.getByText('Reopen goal', { exact: true }).click();
  await expect(page.getByText('Closed', { exact: true })).toHaveCount(0);
});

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
  await page.getByRole('button', { name: /(set|change) due date$/i }).click();
  await page.getByLabel('Due date', { exact: true }).fill(date);
});
When('I save {string} for the same goal in another tab', async ({ page }, date: string) => {
  const tab = await page.context().newPage();
  await tab.goto(page.url());
  await tab.getByRole('button', { name: /(set|change) due date$/i }).click();
  await tab.getByLabel('Due date', { exact: true }).fill(date);
  await tab.getByRole('button', { name: 'Save due date' }).click();
  await expect(tab.getByRole('button', { name: /(set|change) due date$/i })).toContainText('May');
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
  await expect(page.getByRole('button', { name: 'Late 1' })).toBeVisible();
  await expect(page.locator('.goal-ticket').filter({ hasText: title })).toContainText('Overdue');
});
Then('no tickets are late in this goal', async ({ page }) => {
  await expect(page.getByRole('main')).not.toContainText(/ticket late|Overdue/);
});

const plan = (page: Page) => page.getByRole('region', { name: 'Proposed tickets', exact: true });
When('I make {string} the planner of the goal {string}', async ({ page }, planner: string, goal: string) => {
  await openGoal(page, goal);
  await page.getByRole('button', { name: 'Planner: Planner', exact: true }).click();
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
  for (const title of [first, second]) await expect(page.getByRole('region', { name: 'Todo', exact: true }).getByRole('link', { name: title, exact: true })).toBeVisible();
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
