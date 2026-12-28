import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { openAccount } from './controls.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Teammate accounts need browser-created accounts (FACTORY_E2E_SETUP_DIR=1), not the strict password-file fixture.
test.skip(process.env.FACTORY_E2E_SETUP_DIR !== '1', 'Dedicated setup-directory fixture');

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

const teammateCard = (page: Page) => page.getByRole('region', { name: 'People', exact: true });
const issuedPanel = (page: Page) => page.getByRole('region', { name: /starting password for|was added/ });

async function signIn(page: Page, url: string, username: string, password: string) {
  await page.goto(url);
  await page.getByLabel('Email or username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

async function signInOperator(page: Page, url: string, operatorPassword: string) {
  await signIn(page, url, 'operator', operatorPassword);
  await openAccount(page);
  await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
}

test('the admin can change the name other people see', async ({ page }) => {
  const { url, operatorPassword } = await runtime();
  await signInOperator(page, url, operatorPassword!);
  await page.getByRole('link', { name: 'Account settings' }).click();
  const name = page.getByLabel('Your name', { exact: true });
  await name.fill('Jo Lee');
  const save = page.getByRole('button', { name: 'Save name' });
  const posted = page.waitForResponse('**/ui/api/v1/account/name');
  await save.click();
  expect((await posted).status()).toBe(200);
  await expect(name).toBeEnabled();
  await expect(save).toBeDisabled();
  await page.reload();
  await expect(name).toHaveValue('Jo Lee');
});

async function openTeammates(page: Page) {
  await visitSettings(page, 'users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await expect(teammateCard(page)).toBeVisible();
}

async function addTeammate(page: Page, name: string, username: string) {
  await page.getByRole('button', { name: 'Add person', exact: true }).click();
  await page.getByRole('button', { name: 'Use username' }).click();
  await page.getByRole('dialog').getByLabel('Name', { exact: true }).fill(name);
  await page.getByRole('dialog').getByLabel('Username to sign in with', { exact: true }).fill(username);
  await page.getByRole('dialog').getByRole('button', { name: 'Add person', exact: true }).click();
  await expect(issuedPanel(page)).toBeVisible();
  await expect(issuedPanel(page)).toBeFocused();
  // The list reloads after the add, so the new teammate is listed with no page reload.
  await expect(teammateCard(page).locator('li', { hasText: name })).toBeVisible();
  return (await issuedPanel(page).locator('.teammates-password code').textContent()) ?? '';
}

// Factory has just checked the starting password at sign-in, so the page asks only for the new one.
async function chooseOwnPassword(page: Page, chosen: string) {
  await expect(page.getByRole('heading', { name: 'Choose your password', exact: true })).toBeVisible();
  await expect(page.getByLabel('Starting password', { exact: true })).toHaveCount(0);
  await page.getByLabel('New password', { exact: true }).fill(chosen);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
}

test('an operator adds a teammate, passes the starting password on once, and the teammate chooses their own password', async ({ page, context }) => {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: new URL(url).origin });
  await signInOperator(page, url, operatorPassword);
  await openTeammates(page);
  await expect(teammateCard(page).getByText("This address only works on this device. Use a shared address for invites.")).toBeVisible();

  const starting = await addTeammate(page, 'Riley Chen', 'riley');
  expect(starting.length).toBeGreaterThanOrEqual(16);
  await expect(issuedPanel(page).getByText('Shown only once', { exact: true })).toBeVisible();
  await expect(issuedPanel(page).getByText('Pass this on privately')).toBeVisible();
  await issuedPanel(page).getByRole('button', { name: 'Copy password', exact: true }).click();
  await expect(issuedPanel(page).getByRole('button', { name: 'Copied', exact: true })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(starting);

  await expect(teammateCard(page).locator('li', { hasText: 'Riley Chen' }).getByText('Must choose a password')).toBeVisible();
  await issuedPanel(page).getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Add person', exact: true })).toBeFocused();
  await expect(issuedPanel(page)).toHaveCount(0);
  await expect(page.getByText(starting)).toHaveCount(0);
  await reopen(page);
  await openTeammates(page);
  await expect(page.getByText(starting)).toHaveCount(0);

  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  const chosen = 'riley likes the quiet hour 2026';
  await signIn(page, url, 'riley', starting);
  await chooseOwnPassword(page, chosen);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await openAccount(page);
  await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();

  await page.goto(`${url}/#harness`);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(teammateCard(page)).toHaveCount(0);
});

test('wide initials stay on one line inside the face', async ({ page }) => {
  const fixture = await runtime();
  await signInOperator(page, fixture.url, fixture.operatorPassword!);
  await openTeammates(page);
  await addTeammate(page, 'Marcus Webb', 'marcus');
  const face = teammateCard(page).locator('li', { hasText: 'Marcus Webb' }).locator('.team-avatar');
  const fits = await face.evaluate((node) => {
    const words = document.createRange();
    words.selectNodeContents(node);
    const [text, box] = [words.getBoundingClientRect(), node.getBoundingClientRect()];
    return text.left >= box.left && text.right <= box.right && text.height <= box.height;
  });
  expect(fits).toBe(true);
});

test('an operator resets a password, and removing a teammate ends their access', async ({ page }) => {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');
  await signInOperator(page, url, operatorPassword);
  await openTeammates(page);
  await addTeammate(page, 'Sam Ortiz', 'sam');
  await issuedPanel(page).getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();

  const menu = teammateCard(page).getByRole('button', { name: 'Actions for Sam Ortiz' });
  await menu.press('Enter');
  await expect(page.getByLabel('Email', { exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(menu).toBeFocused();
  await menu.click();
  await page.getByRole('dialog').getByRole('button', { name: 'Reset password', exact: true }).click();
  await expect(issuedPanel(page).getByRole('heading', { name: 'New starting password for Sam Ortiz' })).toBeVisible();
  await expect(issuedPanel(page)).toBeFocused();
  const reset = (await issuedPanel(page).locator('.teammates-password code').textContent()) ?? '';
  expect(reset.length).toBeGreaterThanOrEqual(16);
  await issuedPanel(page).getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();

  await menu.click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove Sam Ortiz', exact: true }).click();
  const confirm = teammateCard(page).getByRole('group', { name: 'Remove Sam Ortiz', exact: true });
  await expect(confirm.getByText('Their past tickets keep their name.')).toBeVisible();
  await confirm.getByRole('button', { name: 'Keep user', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await expect(page.getByRole('dialog').getByRole('button', { name: 'Remove Sam Ortiz', exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(menu).toBeFocused();
  await expect(teammateCard(page).locator('li', { hasText: 'Sam Ortiz' }).getByText('Must choose a password')).toBeVisible();

  await menu.click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove Sam Ortiz', exact: true }).click();
  await expect(teammateCard(page).getByRole('button', { name: 'Remove Sam Ortiz', exact: true })).toBeFocused();
  await teammateCard(page).getByRole('button', { name: 'Remove Sam Ortiz', exact: true }).click();
  await expect(teammateCard(page).getByText('Sam Ortiz was removed. Their tickets keep their name.')).toBeVisible();
  await expect(teammateCard(page).getByText('Sam Ortiz was removed. Their tickets keep their name.')).toBeFocused();
  await expect(teammateCard(page).locator('li', { hasText: 'Sam Ortiz' }).getByText('Removed')).toBeVisible();

  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await signIn(page, url, 'sam', reset);
  await expect(page.locator('[data-message="error"]')).toContainText('Username or password was not accepted.');
});

test('a teammate who must choose a password sees only that screen until it is done', async ({ page }) => {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');
  await signInOperator(page, url, operatorPassword);
  await openTeammates(page);
  const starting = await addTeammate(page, 'Jo Park', 'jo-park');
  await issuedPanel(page).getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();

  await signIn(page, url, 'jo-park', starting);
  await expect(page.getByRole('heading', { name: 'Choose your password', exact: true })).toBeVisible();
  await expect(page.getByText('Where amazing things start')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Reset password', exact: true })).toHaveCount(0);
  await expect(page.getByLabel('Starting password', { exact: true })).toHaveCount(0);
  await page.getByLabel('New password', { exact: true }).fill('short one');
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toContainText('Use a new password of at least 16 characters.');
  await expect(page.getByLabel('New password', { exact: true })).toBeFocused();

  await page.getByLabel('New password', { exact: true }).fill(starting);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Choose a password that is different from the starting password.');

  // Once the server no longer remembers the sign-in, the page asks for the starting password and keeps the new one.
  await page.route('**/ui/api/v1/account/password', (route) => route.fulfill({ status: 403, json: { error: { code: 'current_password_needed', message: 'Enter your current password.' } } }), { times: 1 });
  await page.getByLabel('New password', { exact: true }).fill('jo keeps a longer phrase');
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Enter the starting password you signed in with.');
  await expect(page.getByLabel('Starting password', { exact: true })).toBeFocused();
  await expect(page.getByLabel('New password', { exact: true })).toHaveValue('jo keeps a longer phrase');
  await page.getByLabel('Starting password', { exact: true }).fill('not the starting one 1');
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toContainText('The starting password is not right.');
  await expect(page.getByLabel('Starting password', { exact: true })).toBeFocused();

  await page.getByLabel('Starting password', { exact: true }).fill(starting);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
});

test('people change their own password, which signs out their other browsers and keeps this one', async ({ page, browser }) => {
  const { url, operatorPassword } = await runtime();
  await signInOperator(page, url, operatorPassword!);
  await openTeammates(page);
  const starting = await addTeammate(page, 'Ada Quinn', 'ada-quinn');
  // The admin has the same row; opening and closing it changes nothing.
  await page.goto(`${url}/#account`);
  const section = page.getByRole('region', { name: 'Password', exact: true });
  await section.getByRole('button', { name: 'Change password', exact: true }).click();
  await expect(section.getByLabel('Current password', { exact: true })).toBeFocused();
  await section.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(section.getByRole('button', { name: 'Change password', exact: true })).toBeFocused();

  await page.context().clearCookies();
  await signIn(page, url, 'ada-quinn', starting);
  await chooseOwnPassword(page, 'ada keeps the first phrase');
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  const laptop = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const other = await laptop.newPage();
    await signIn(other, url, 'ada-quinn', 'ada keeps the first phrase');
    await expect(other.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();

    await page.goto(`${url}/#account`);
    await section.getByRole('button', { name: 'Change password', exact: true }).click();
    await expect(section).toContainText('Your other browsers will be signed out. This one stays signed in.');
    const current = section.getByLabel('Current password', { exact: true });
    const next = section.getByLabel('New password', { exact: true });
    const save = section.getByRole('button', { name: 'Save password', exact: true });
    await save.click();
    await expect(section.locator('[data-message="error"]')).toHaveText('Enter your current password.');
    await current.fill('not the current one');
    await next.fill('ada keeps');
    await expect(section).toContainText('At least 16 characters7 more');
    await section.getByRole('button', { name: 'Show new password', exact: true }).click();
    await expect(next).toHaveAttribute('type', 'text');
    await next.fill('ada keeps the second phrase');
    await save.click();
    await expect(section.locator('[data-message="error"]')).toHaveText('That is not your current password. Try again.');
    await expect(current).toBeFocused();
    await current.fill('ada keeps the first phrase');
    await save.click();
    const done = section.getByText("Password changed. You're still signed in here. Your other browsers were signed out.", { exact: true });
    await expect(done).toBeVisible();
    await expect(section.getByRole('button', { name: 'Change password', exact: true })).toBeFocused();

    await page.reload();
    await expect(section).toBeVisible();
    await expect(done).toHaveCount(0);
    await other.reload();
    await expect(other.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
    await signIn(other, url, 'ada-quinn', 'ada keeps the second phrase');
    await expect(other.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  } finally {
    await laptop.close();
  }
});

test('on a phone a teammate changes the name other people see', async ({ page }) => {
  const { url, operatorPassword } = await runtime();
  await signInOperator(page, url, operatorPassword!);
  await openTeammates(page);
  const starting = await addTeammate(page, 'Noor K', 'noork');
  await page.context().clearCookies();
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page, url, 'noork', starting);
  await chooseOwnPassword(page, 'noork keeps a longer phrase');
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();

  await page.goto(`${url}/#account`);
  const name = page.getByLabel('Your name', { exact: true });
  const save = page.getByRole('button', { name: 'Save name', exact: true });
  await expect(name).toHaveValue('Noor K');
  await expect(save).toBeDisabled();
  expect((await name.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  expect((await save.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);

  await name.fill('n'.repeat(81));
  await save.click();
  await expect(name).toHaveAccessibleDescription('Enter your name, up to 80 characters.');
  await name.fill('Admin');
  await save.click();
  await expect(name).toHaveAccessibleDescription('Someone here already uses that name. Add a last name or choose another.');
  await name.fill('Noor Khan');
  await save.click();
  await expect(save).toBeDisabled();
  await expect(name).not.toHaveAttribute('aria-describedby');
  await page.reload();
  await expect(name).toHaveValue('Noor Khan');

  // The admin sees the new name.
  await page.context().clearCookies();
  await page.setViewportSize({ width: 1280, height: 800 });
  await signInOperator(page, url, operatorPassword!);
  await openTeammates(page);
  await expect(teammateCard(page).locator('li', { hasText: 'Noor Khan' })).toBeVisible();
});
