import { expect } from '@playwright/test';
import { owner } from './factory.js';
import { board, chooseModel, Given, makeProject, openPage, openProject, signIn, signOut, Then, When } from './shared.js';

Given('a new Factory with a computer that is signed in to Claude Code', ({ factory }) => factory.startWorker('good-login'));
Given('a new Factory with a computer that is not signed in', ({ factory }) => factory.startWorker());
Given('a new Factory with a computer whose login has expired', ({ factory }) => factory.startWorker('expired-login'));
Given('a computer with the code folder {string}', ({ factory }, name: string) => factory.addCodeFolder(name));
Given('a Factory that is ready for work', async ({ factory, request }) => {
  factory.startWorker('good-login');
  await chooseModel(request, factory.url);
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
Then('the next step is {string}', ({ page }, step: string) => expect(page.getByRole('region', { name: 'Get started' }).locator('[aria-current="step"]')).toContainText(step));

When('I paste an API key and press {string}', async ({ page }, button: string) => {
  await page.getByLabel('API key for Anthropic').fill('good-login');
  await page.getByRole('button', { name: button, exact: true }).click();
});
Then('the model is in use', ({ page }) => expect(page.getByText('In use', { exact: true })).toBeVisible());

When('I make the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the projects {string} and {string}', async ({ page }, first: string, second: string) => {
  await makeProject(page, first);
  await makeProject(page, second);
});
When('I open the project {string}', ({ page }, name: string) => openProject(page, name));
Then('I can open the project {string}', ({ page }, name: string) => openProject(page, name));
