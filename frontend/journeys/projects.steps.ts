import { expect } from '@playwright/test';
import { choose, openProject, projectTitle, review, sheet, startTicket, Then, When } from './shared.js';

When('I rename the project to {string} and give it the picture {string}', async ({ page }, name: string, picture: string) => {
  await projectTitle(page, 'Garden').getByRole('button').click();
  await page.getByLabel('Project name', { exact: true }).fill(name);
  await page.keyboard.press('Enter');
  await expect(projectTitle(page, name)).toBeVisible();
  await page.getByRole('button', { name: 'Change picture', exact: true }).click();
  await page.getByRole('radio', { name: picture, exact: true }).click();
  await expect(page.getByText('Picture changed')).toBeVisible();
});
When('I delete the project {string}', async ({ page }, name: string) => {
  await page.getByRole('button', { name: 'Project options', exact: true }).click();
  await page.getByRole('button', { name: 'Delete project', exact: true }).click();
  await expect(sheet(page, `Delete ${name}?`)).toContainText('Its folders stay.');
  await sheet(page, `Delete ${name}?`).getByRole('button', { name: /^Delete/ }).click();
  await expect(page.getByText(`Deleted ${name}`)).toBeVisible();
});
When('I add the folder {string} to the project', async ({ page }, name: string) => {
  // The computer tells about a new folder after a moment.
  await expect(async () => {
    await page.reload();
    await page.getByRole('button', { name: 'Add to project', exact: true }).click();
    await page.getByRole('button', { name: 'Add folders', exact: true }).click();
    await expect(page.getByRole('option', { name })).toBeVisible({ timeout: 1000 });
  }).toPass();
  await page.getByRole('option', { name }).click();
  await page.getByRole('button', { name: /^Add/ }).last().click();
  await expect(page.getByRole('main').getByRole('button', { name: `Options for ${name}` })).toBeVisible();
});
When('I ask for {string} about the folder {string}', async ({ page }, task: string, folder: string) => {
  await startTicket(page);
  const form = sheet(page, 'New ticket');
  await form.getByLabel('Ticket title', { exact: true }).fill(task);
  await choose(page, form.getByRole('button', { name: 'Project', exact: true }), new RegExp(folder));
  await form.getByRole('button', { name: 'Start now', exact: true }).click();
});
Then('the change waits for {string}', ({ page }, folder: string) => expect(review(page).getByRole('img', { name: new RegExp(`^The changes are kept apart from “.*${folder}” until someone approves them`) })).toBeVisible({ timeout: 45_000 }));
Then('{string} has the ticket {string}', async ({ page }, project: string, title: string) => {
  await openProject(page, project);
  await expect(page.getByRole('main').getByRole('button', { name: title, exact: true }).or(page.getByRole('main').getByRole('link', { name: title, exact: true })).first()).toBeVisible();
});
Then('the agent was given the note {string}', async ({ page }, title: string) => {
  await review(page).getByText('Given 1 note', { exact: true }).first().click();
  await expect(review(page).locator('.given-notes[open]').getByRole('link', { name: new RegExp(`^${title}`) })).toBeVisible();
});
