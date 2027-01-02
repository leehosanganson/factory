import { expect } from '@playwright/test';
import { owner } from './factory.js';
import { activateAgent, board, choose, Given, review, startTicket, makeProject, openMenu, openPage, openProject, sheet, signIn, signOut, Then, When } from './shared.js';

Given('a new Factory with a computer that is signed in to Claude Code', ({ factory }) => factory.startWorker('good-login'));
Given('a new Factory with a computer that is not signed in', ({ factory }) => factory.startWorker());
Given('a new Factory with a computer whose login has expired', ({ factory }) => factory.startWorker('expired-login'));
Given('a computer with the code folder {string}', ({ factory }, name: string) => factory.addCodeFolder(name));
Given('a computer with the notes folder {string}', ({ factory }, title: string) => factory.addNotesFolder(title));
Given('a computer with two agent setups', async ({ factory, request }) => {
  factory.startWorker('good-login', true);
  await activateAgent(request, factory.url);
});
Given('the owner installs Visual diff', ({ factory }) => factory.installDiff());
When('the owner removes Visual diff', ({ factory }) => factory.removeDiff());
Then('Visual diff is {string}', async ({ page }, state: string) => {
  const report = page.getByRole('region', { name: 'Tools and skills' });
  await expect(report.getByRole('listitem').filter({ hasText: 'Visual diff' })).toContainText(state);
  await expect(report.getByText('Listed by the owner, not checked')).toHaveCount(1);
});
Then('I see the reviewer tools and skills', async ({ page }) => {
  const report = page.getByRole('region', { name: 'Tools and skills' });
  await expect(report.getByRole('listitem')).toHaveText([/Visual diff.*Missing/, /Code review.*Reported/]);
});
When('I check the tools of {string} in Assignee', async ({ page }, name: string) => {
  await review(page).getByRole('button', { name: 'Assignee: No one' }).click();
  await page.getByRole('menuitem', { name: 'Tools and skills for ' + name }).getByText('1 missing').click();
});
When('I go back to {string} without assigning', async ({ page }, name: string) => {
  await page.getByRole('button', { name: 'Back', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Tools and skills for ' + name })).toBeFocused();
  await expect(page.getByRole('menuitemradio', { name: 'No one' })).toBeChecked();
});
When('I assign from the tools of {string}', async ({ page }, name: string) => {
  await page.getByRole('menuitem', { name: 'Tools and skills for ' + name }).click();
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
});
When('I switch to the reviewer setup', async ({ page }) => {
  await choose(page, page.locator('#new-harness'), /reviewer/);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeHidden();
  await expect(page.locator('#new-harness')).toContainText('reviewer');
});
When('I ask {string} to {string}', async ({ page }, name: string, title: string) => {
  await startTicket(page);
  const form = sheet(page, 'New ticket');
  await form.getByLabel('Ticket title', { exact: true }).fill(title);
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name, exact: true }).click();
  await form.getByRole('button', { name: 'Start now', exact: true }).click();
  await expect(review(page)).toBeVisible();
});
Given('a Factory that is ready for work', async ({ factory, request }) => {
  factory.startWorker('good-login');
  await activateAgent(request, factory.url);
});

When(/^I (?:am signed|sign) in$/, async ({ factory, page }) => {
  await page.goto(`${factory.url}/ui`);
  await signIn(page, owner);
  await expect(board(page)).toBeVisible();
});
When('I sign out and come back the next day', async ({ page, factory }) => {
  await signOut(page);
  await page.goto(factory.url);
  await signIn(page, owner);
});

When('I press {string}', ({ page }, name: string) => page.getByRole('button', { name, exact: true }).or(page.getByRole('link', { name, exact: true })).click());
When('I open the Board', ({ page }) => openPage(page, 'Board'));
Then('I see the Board', ({ page }) => expect(board(page)).toBeVisible());
Then('I read {string}', ({ page }, words: string) => expect(page.getByRole('main').getByText(words)).toBeVisible());
Then('I can enter an API key for {string}', ({ page }, service: string) => expect(page.getByLabel('API key for ' + service, { exact: true })).toBeEditable());
Then('the next step is {string}', ({ page }, step: string) => expect(page.getByRole('region', { name: 'Get started' }).locator('[aria-current="step"]')).toContainText(step));

When('I open Users', async ({ page }) => {
  await openMenu(page);
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await sheet(page, 'Account menu').getByRole('link', { name: 'Users' }).click();
});
When('I add the agent {string}', async ({ page }, name: string) => {
  await page.getByRole('button', { name: 'Add agent' }).click();
  await expect(page.getByLabel('Agent harness', { exact: true }).first()).toBeVisible();
  await expect(page.getByLabel(/Model|AI service|API key/)).toHaveCount(0);
  await page.getByLabel('Name', { exact: true }).fill(name);
  await page.getByRole('button', { name: 'Add agent' }).click();
});
When('I rename the agent to {string}', async ({ page }, name: string) => {
  await page.getByRole('button', { name: 'Edit agent' }).click();
  const dialog = sheet(page, 'Edit agent');
  await dialog.getByLabel('Name', { exact: true }).fill(name);
  await dialog.getByLabel('Initials').fill('EB');
  await dialog.getByRole('button', { name: 'Save' }).click();
});
Then('the agent {string} is ready', async ({ page }, name: string) => {
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  await expect(page.locator('.agent-state')).toHaveText('Ready');
  await expect(page.locator('#new-compute')).toContainText('computer');
});
Then('the agent {string} is gone', async ({ page }, name: string) => {
  await expect(page.getByRole('list', { name: 'Agents', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: new RegExp(name) })).toHaveCount(0);
});

When('I make the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the projects {string} and {string}', async ({ page }, first: string, second: string) => {
  await makeProject(page, first);
  await makeProject(page, second);
});
When('I open the project {string}', ({ page }, name: string) => openProject(page, name));
Then('I can open the project {string}', ({ page }, name: string) => openProject(page, name));
