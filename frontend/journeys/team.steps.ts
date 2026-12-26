import { createHmac } from 'node:crypto';
import { expect, type Page } from '@playwright/test';
import { owner } from './factory.js';
import { board, Given, invite, join, openMenu, openProject, sheet, signIn, signOut, Then, When } from './shared.js';

Given('{string} is on the team', async ({ page, teammates, browser }, name: string) => {
  const back = page.url();
  const teammate = await invite(page, browser, name);
  teammates.set(name, teammate);
  await join(teammate);
  await expect(board(teammate.page)).toBeVisible();
  await page.goto(back);
  await page.reload();
});
When('I invite {string}', async ({ page, teammates, browser }, name: string) => { teammates.set(name, await invite(page, browser, name)); });
When('{string} opens the link and chooses a password', ({ teammates }, name: string) => join(teammates.get(name)!));
Then('{string} sees the Board', ({ teammates }, name: string) => expect(board(teammates.get(name)!.page)).toBeVisible());
Then('{string} can open the project {string}', ({ teammates }, name: string, project: string) => openProject(teammates.get(name)!.page, project));

const refused = 'Username or password was not accepted.';

When('I remove {string} from the team', async ({ page, factory }, name: string) => {
  await page.goto(`${factory.url}/ui#teammates`);
  await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click();
  await page.getByRole('button', { name: `Remove ${name}`, exact: true }).click();
  await page.getByRole('group', { name: `Remove ${name}`, exact: true }).getByRole('button', { name: `Remove ${name}`, exact: true }).click();
  await expect(page.getByRole('list', { name: 'People', exact: true }).getByRole('listitem').filter({ hasText: name })).toContainText('Removed');
});
Then('{string} cannot sign in any more', async ({ teammates, factory }, name: string) => {
  const { page, login } = teammates.get(name)!;
  await page.goto(factory.url);
  await signIn(page, login);
  await expect(page.getByText(refused)).toBeVisible();
});

When('I name the agent {string}', async ({ page, factory }, name: string) => {
  const back = page.url();
  await page.goto(`${factory.url}/ui#teammates`);
  await page.getByRole('list', { name: 'Agents', exact: true }).getByRole('link', { name: /^Claude Code/ }).click();
  await page.getByRole('button', { name: 'Edit agent', exact: true }).click();
  await sheet(page, 'Edit agent').getByLabel('Name', { exact: true }).fill(name);
  await sheet(page, 'Edit agent').getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  await page.goto(back);
});

When('I sign out', ({ page }) => signOut(page));
When('I sign in with my password', ({ page }) => signIn(page, owner));
When('I sign in with the password {string}', ({ page }, password: string) => signIn(page, { ...owner, password }));
Then('I am in again', ({ page }) => expect(page.getByRole('button', { name: 'Your account', exact: true })).toBeVisible());
Then('I cannot sign in with my old password', async ({ page }) => {
  await signIn(page, owner);
  await expect(page.getByText(refused)).toBeVisible();
});

async function openAccount(page: Page) {
  await openMenu(page);
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
}

When('I change my password to {string}', async ({ page }, password: string) => {
  await openAccount(page);
  await page.getByRole('button', { name: 'Change password', exact: true }).click();
  await page.getByLabel('Current password', { exact: true }).fill(owner.password);
  await page.getByLabel('New password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.getByLabel('New password', { exact: true })).toBeHidden();
});

// phoneCode is what an authenticator app shows for this key: a new six-digit code every 30 seconds (RFC 6238).
function phoneCode(key: string, later = 0) {
  const bits = [...key.replace(/\s/g, '')].map((letter) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(letter).toString(2).padStart(5, '0')).join('');
  const secret = Buffer.from(bits.match(/.{8}/g)!.map((byte) => parseInt(byte, 2)));
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000) + later));
  const mac = createHmac('sha1', secret).update(step).digest();
  return String((mac.readUInt32BE(mac[19] & 15) & 0x7fffffff) % 1e6).padStart(6, '0');
}

When('I turn on two-step sign-in', async ({ page, phone }) => {
  await openAccount(page);
  await page.getByRole('button', { name: 'Turn on two-step sign-in', exact: true }).click();
  await page.getByText('Type a key instead', { exact: true }).click();
  phone.key = await page.getByRole('main').locator('code').first().innerText();
  await page.getByRole('textbox', { name: 'Password', exact: true }).fill(owner.password);
  await page.getByLabel('6-digit code the app shows').fill(phoneCode(phone.key));
  await page.getByRole('button', { name: 'Turn on', exact: true }).click();
  await page.getByRole('button', { name: 'Done, I have saved them', exact: true }).click();
});
Then('Factory asks for a code', ({ page }) => expect(page.getByRole('heading', { name: 'Enter your code' })).toBeVisible());
When('I enter the code from my phone', async ({ page, phone }) => {
  // Each code works once. The next one is accepted a little early, so the journey does not wait half a minute for it.
  await page.getByRole('textbox', { name: /code/i }).fill(phoneCode(phone.key, 1));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
});
