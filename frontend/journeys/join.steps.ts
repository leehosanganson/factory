import { expect } from '@playwright/test';
import { owner } from './factory.js';
import { Given, When, Then, signIn } from './shared.js';

Given('I sign in at the server’s network address', async ({ page, factory }) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.goto(factory.url.replace('localhost', 'factory.test') + '/ui');
  await signIn(page, owner);
});
When('I open Compute in Settings', async ({ page }) => {
  await page.goto(new URL('/ui#settings/compute', page.url()).href);
  await expect(page.getByRole('button', { name: 'Add a computer' })).toBeVisible();
});
When('15 minutes pass without a connection', ({ factory }) => factory.expireWorkerCode());
// The screen reader hears the same words from a hidden line in the window.
Then('the code is too old', ({ page }) => expect(page.getByRole('listitem').getByText('Code too old')).toBeVisible());
When('I use the new code on {string}', async ({ page, factory }, name: string) => {
  await expect(page.getByRole('button', { name: 'Copied' }).last()).toBeVisible();
  const command = await page.getByLabel('Command', { exact: true }).innerText();
  expect(command === 'factory worker join ' + new URL(page.url()).origin).toBe(true);
  const code = await page.evaluate(() => navigator.clipboard.readText());
  expect(code === await page.getByLabel('Code', { exact: true }).innerText()).toBe(true);
  await factory.joinComputer(name, code);
});
When('I start Factory on {string}', ({ factory }, name: string) => factory.reportAgents(name));
When('I press {string} in the window', ({ page }, name: string) => page.getByRole('dialog').getByRole('button', { name, exact: true }).click());
Then('mac-mini connects with Claude Code ready and Pi needing a login', async ({ page }) => {
  const joined = page.getByRole('dialog', { name: 'Add a computer' });
  await expect(joined.getByRole('paragraph').filter({ hasText: 'mac-mini is connected.' })).toBeVisible();
  await expect(joined.getByRole('listitem')).toHaveText([/Claude Code.*Ready/, /Pi.*Needs a login/]);
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0);
});
Then('{string} is in the list of computers', async ({ page }, name: string) => {
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByRole('list', { name: 'Compute' }).getByText(name)).toBeVisible();
});

When('I try to add a computer on a localhost server', async ({ page, factory }) => {
  await page.request.post(factory.url + '/ui/login', { form: owner, headers: { Origin: factory.url }, failOnStatusCode: true });
  await page.goto(factory.url + '/ui#settings/compute');
  await page.getByRole('button', { name: 'Add a computer' }).click();
});
Then('I learn that other computers cannot reach it', ({ page }) => expect(page.getByRole('paragraph').getByText('Other computers can’t reach localhost.')).toBeVisible());

When('I connect {string} and {string} with separate codes', async ({ page, factory }, first: string, second: string) => {
  for (const name of [first, second]) {
    await page.getByRole('button', { name: 'Add a computer' }).click();
    await factory.joinComputer(name, await page.getByLabel('Code', { exact: true }).innerText());
    await expect(page.getByRole('dialog').getByText(`Waiting for ${name} to start…`)).toBeVisible();
    await page.getByRole('button', { name: 'Close' }).click();
  }
  await factory.restartController();
  await page.reload();
  await expect(page.getByRole('link', { name: new RegExp(second) })).toBeVisible();
});
When('I open the computer {string}', ({ page }, name: string) => page.getByRole('list', { name: 'Compute' }).getByRole('link', { name: new RegExp(name) }).click());
Then('only shelf can still connect with its key', async ({ page, factory }) => {
  const computers = page.getByRole('list', { name: 'Compute' });
  await expect(computers.getByText('shelf')).toBeVisible();
  await expect(computers.getByText('desk')).toHaveCount(0);
  expect(await factory.probeComputer('desk')).toBe(401);
  expect(await factory.probeComputer('shelf')).toBe(204);
});
Then('the shared computer has no removal button', async ({ page }) => {
  await expect(page.getByRole('heading', { name: 'computer', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Remove computer' })).toHaveCount(0);
});
