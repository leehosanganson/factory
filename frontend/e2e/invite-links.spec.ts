import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { chooseOption, openAccount } from './controls.js';
import type { Browser, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Invite links need browser-created accounts (FACTORY_E2E_SETUP_DIR=1), not the strict password-file fixture.
test.skip(process.env.FACTORY_E2E_SETUP_DIR !== '1', 'Dedicated setup-directory fixture');

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

const teammateCard = (page: Page) => page.getByRole('region', { name: 'People', exact: true });
const linkPanel = (page: Page) => page.getByRole('region', { name: /^Invite link/ });
const pendingInvites = (page: Page) => teammateCard(page).getByRole('list', { name: 'Open invites', exact: true });

async function signInOperator(page: Page) {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');
  await page.goto(url);
  await page.getByLabel('Username', { exact: true }).fill('operator');
  await page.getByLabel('Password', { exact: true }).fill(operatorPassword);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await openAccount(page);
  await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
  await visitSettings(page, 'teammates');
  await expect(teammateCard(page)).toBeVisible();
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
}

async function createInvite(page: Page, name: string, days = '7 days') {
  await teammateCard(page).getByLabel('Their name (optional)', { exact: true }).fill(name);
  await chooseOption(teammateCard(page).getByLabel('Link works for', { exact: true }), { label: days });
  await teammateCard(page).getByRole('button', { name: 'Create invite link', exact: true }).click();
  await expect(linkPanel(page)).toBeVisible();
  await expect(linkPanel(page)).toBeFocused();
  const link = (await linkPanel(page).locator('code').textContent()) ?? '';
  expect(link).toMatch(/\/ui\/invite#[A-Za-z0-9_-]{43}$/);
  return link;
}

// openInvite opens the link in a fresh browser with no Factory session, as the invited person would.
async function openInvite(browser: Browser, link: string, viewport = { width: 1280, height: 900 }) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true, viewport });
  const page = await context.newPage();
  await page.goto(link);
  return { context, page };
}

const unusable = (page: Page) => page.getByRole('heading', { name: "This invite link can't be used", exact: true });

test('the invite page says who invited you and to which team, and a link that does not work says neither', async ({ page, browser }) => {
  const { url } = await runtime();
  await signInOperator(page);
  await page.goto(`${url}/#account`);
  const name = page.getByLabel('Your name', { exact: true });
  await name.fill('Priya Nair');
  await page.getByRole('button', { name: 'Save name', exact: true }).click();
  await visitSettings(page, 'teammates');
  await page.getByText('Team settings', { exact: true }).click();
  const team = teammateCard(page).getByLabel('Team name (optional)', { exact: true });
  const save = teammateCard(page).getByRole('button', { name: 'Save team name', exact: true });
  await expect(team).toHaveValue('');
  await expect(save).toBeDisabled();
  await team.fill('n'.repeat(61));
  await save.click();
  await expect(teammateCard(page).locator('[data-message="error"]')).toHaveText('Use a team name of up to 60 characters, or leave it empty.');
  await team.fill('<b>Harbour</b> Lab');
  await save.click();
  await expect(save).toBeDisabled();
  await page.reload();
  await page.getByText('Team settings', { exact: true }).click();
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await expect(team).toHaveValue('<b>Harbour</b> Lab');
  // On a phone the name keeps room to be read beside its button.
  await page.setViewportSize({ width: 390, height: 844 });
  expect((await team.boundingBox())!.width).toBeGreaterThan(180);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.setViewportSize({ width: 1280, height: 860 });

  const link = await createInvite(page, '');
  const invited = await openInvite(browser, link);
  try {
    // The names are shown as typed, never read as markup.
    await expect(invited.page.getByRole('heading', { name: 'Priya Nair invited you to <b>Harbour</b> Lab', exact: true })).toBeVisible();
    // Someone without a working link learns neither name, on the sign-in page or on a refused invite.
    await invited.page.goto(`${url}/ui`);
    await expect(invited.page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
    await expect(invited.page.locator('body')).not.toContainText('Harbour');
    await invited.page.goto('about:blank');
    await invited.page.goto(`${url}/ui/invite#${'a'.repeat(43)}`);
    await expect(unusable(invited.page)).toBeVisible();
    await expect(invited.page.locator('body')).not.toContainText(/Harbour|Priya/);

    await team.fill('');
    await save.click();
    await expect(save).toBeDisabled();
    await invited.page.goto('about:blank');
    await invited.page.goto(link);
    await expect(invited.page.getByRole('heading', { name: 'Priya Nair invited you to Factory', exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Revoke invite', exact: true }).click();
    await expect(pendingInvites(page)).toHaveCount(0);
  } finally {
    await invited.context.close();
  }
});

test('an admin sends an invite link once, and the invited person chooses their own account and is signed in', async ({ page, context, browser }) => {
  const { url } = await runtime();
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: new URL(url).origin });
  await signInOperator(page);
  const link = await createInvite(page, 'Morgan Diaz');
  await expect(linkPanel(page).getByRole('heading', { name: 'Invite link for Morgan Diaz', exact: true })).toBeVisible();
  await expect(linkPanel(page).getByText(/Works once, until /)).toBeVisible();
  await expect(linkPanel(page).getByText('Shown only once', { exact: true })).toBeVisible();
  await linkPanel(page).getByRole('button', { name: 'Copy link', exact: true }).click();
  await expect(linkPanel(page).getByRole('button', { name: 'Copied', exact: true })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(link);
  await expect(pendingInvites(page).locator('li', { hasText: 'Morgan Diaz' })).toBeVisible();
  await linkPanel(page).getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  await expect(linkPanel(page)).toHaveCount(0);
  await expect(page.getByText(link)).toHaveCount(0);

  const invited = await openInvite(browser, link);
  await expect(invited.page.getByRole('heading', { name: /invited you to Factory$|^You're invited to Factory$/ })).toBeVisible();
  await expect(invited.page.getByText(/Works once, until /)).toBeVisible();
  await expect(invited.page.getByText('Where amazing things start')).toHaveCount(0);
  // The username follows the name on the invite, so the person can keep it or choose another.
  await expect(invited.page.getByLabel('Username', { exact: true })).toHaveValue('morgan-diaz');
  await invited.page.getByLabel('Username', { exact: true }).fill('morgan');
  await invited.page.getByLabel('Password', { exact: true }).fill('short');
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  const passwordField = invited.page.getByLabel('Password', { exact: true });
  await expect(passwordField).toBeFocused();
  await expect(passwordField).toHaveAttribute('aria-invalid', 'true');
  await expect(passwordField).toHaveAccessibleDescription(/^Use a password of at least 16 characters\./);
  await expect(invited.page.locator('.entry-page .error')).toHaveCount(0);
  const chosen = 'morgan picks a long phrase';
  await invited.page.getByLabel('Username', { exact: true }).fill('operator');
  await invited.page.getByLabel('Password', { exact: true }).fill(chosen);
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  const usernameField = invited.page.getByLabel('Username', { exact: true });
  await expect(usernameField).toBeFocused();
  await expect(usernameField).toHaveAttribute('aria-invalid', 'true');
  await expect(usernameField).toHaveAccessibleDescription(/^That username is already used on this server\. Choose another\./);
  await expect(passwordField).not.toHaveAttribute('aria-invalid', 'true');
  await invited.page.getByLabel('Username', { exact: true }).fill('morgan');
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  await expect(invited.page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await openAccount(invited.page);
  await expect(invited.page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
  expect(new URL(invited.page.url()).hash).toBe('');
  await invited.context.close();

  await reopen(page);
  await visitSettings(page, 'teammates');
  const morgan = teammateCard(page).locator('li', { hasText: 'Morgan Diaz' });
  await expect(morgan.getByRole('button', { name: 'Actions for Morgan Diaz' })).toBeVisible();
  await expect(morgan).not.toContainText(/Removed|Must choose a password/);
  await expect(pendingInvites(page)).toHaveCount(0);

  const reused = await openInvite(browser, link);
  await expect(unusable(reused.page)).toBeVisible();
  await expect(reused.page.getByText("Ask the person who invited you for a new one.", { exact: true })).toBeVisible();
  await expect(reused.page.getByLabel('Username', { exact: true })).toHaveCount(0);
  await reused.context.close();
});

test('on a phone the invited person sees the name on the invite and can change it', async ({ page, browser }) => {
  await signInOperator(page);
  const link = await createInvite(page, 'Morgan D');
  const invited = await openInvite(browser, link, { width: 390, height: 844 });
  const name = invited.page.getByLabel('Your name', { exact: true });
  await expect(name).toHaveValue('Morgan D');
  await expect(name).toHaveAccessibleDescription('Your teammates see this name.');
  // Joining fits one phone screen, down to the button.
  await expect(invited.page.getByRole('button', { name: 'Join', exact: true })).toBeInViewport({ ratio: 1 });
  // The name is the first field in the form.
  await expect(invited.page.locator('form input').first()).toHaveAttribute('id', 'invite-name');
  expect((await name.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  expect(await invited.page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);

  await invited.page.getByLabel('Username', { exact: true }).fill('morgan-phone');
  await invited.page.getByLabel('Password', { exact: true }).fill('morgan picks a long phrase');
  // The page refuses an empty or too long name, and the server refuses a control character; each shows at the field.
  for (const wrong of ['  ', 'n'.repeat(81), 'Morgan\u0007Diaz']) {
    await name.fill(wrong);
    await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
    await expect(name).toBeFocused();
    await expect(name).toHaveAttribute('aria-invalid', 'true');
    await expect(name).toHaveAccessibleDescription(/^Enter your name, up to 80 characters\./);
  }
  // A name somebody here already uses is refused at the field, and the rest of the form stays filled in.
  await name.fill('factory');
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  await expect(name).toHaveAccessibleDescription(/^Someone here already uses that name\. Add a last name or choose another\./);
  await expect(name).toBeFocused();
  await expect(name).toHaveValue('factory');
  await expect(invited.page.getByLabel('Username', { exact: true })).toHaveValue('morgan-phone');
  await expect(invited.page.getByLabel('Password', { exact: true })).toHaveValue('morgan picks a long phrase');
  await name.fill('Morgan Diaz-Reyes');
  await expect(name).not.toHaveAttribute('aria-invalid', 'true');
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  await expect(invited.page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await invited.context.close();

  await reopen(page);
  await visitSettings(page, 'teammates');
  await expect(teammateCard(page).locator('li', { hasText: 'Morgan Diaz-Reyes' }).getByRole('button', { name: /Actions for/ })).toBeVisible();
});

test('an invite without a name lets the person leave the name empty and uses the username', async ({ page, browser }) => {
  await signInOperator(page);
  const link = await createInvite(page, '');
  const invited = await openInvite(browser, link);
  const name = invited.page.getByLabel('Your name', { exact: true });
  await expect(name).toHaveValue('');
  await expect(name).toHaveAccessibleDescription('Your teammates see this name. Leave it empty to use your username.');
  await invited.page.getByLabel('Username', { exact: true }).fill('riley-no-name');
  await invited.page.getByLabel('Password', { exact: true }).fill('riley picks a long phrase');
  await invited.page.getByRole('button', { name: 'Join', exact: true }).click();
  await expect(invited.page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await invited.context.close();
  await reopen(page);
  await visitSettings(page, 'teammates');
  await expect(teammateCard(page).locator('li', { hasText: 'riley-no-name' }).getByRole('button', { name: /Actions for/ })).toBeVisible();
});

test('a revoked invite link stops working', async ({ page, browser }) => {
  await signInOperator(page);
  const link = await createInvite(page, 'Quinn Ng', '1 day');
  await linkPanel(page).getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  await expect(teammateCard(page).getByLabel('Their name (optional)', { exact: true })).toBeFocused();
  await pendingInvites(page).getByRole('button', { name: 'Revoke invite for Quinn Ng', exact: true }).click();
  await expect(teammateCard(page).getByText('The invite for Quinn Ng was revoked. Its link no longer works.')).toBeFocused();
  await expect(pendingInvites(page).locator('li', { hasText: 'Quinn Ng' })).toHaveCount(0);

  const invited = await openInvite(browser, link);
  await expect(unusable(invited.page)).toBeVisible();
  await expect(unusable(invited.page)).toBeFocused();
  await invited.context.close();
});

test('the admin lets members invite: a member invites someone who joins, and turning it off stops the next link', async ({ page, browser }) => {
  const allow = page.getByRole('switch', { name: 'Members can invite people', exact: true });
  const password = 'a long phrase to sign in with';
  const join = async (link: string, name: string, username: string) => {
    const joined = await openInvite(browser, link);
    await joined.page.getByLabel('Your name', { exact: true }).fill(name);
    await joined.page.getByLabel('Username', { exact: true }).fill(username);
    await joined.page.getByLabel('Password', { exact: true }).fill(password);
    await joined.page.getByRole('button', { name: 'Join', exact: true }).click();
    await expect(joined.page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    return joined;
  };
  await signInOperator(page);
  await page.getByText('Team settings', { exact: true }).click();
  await expect(allow).not.toBeChecked();
  const member = await join(await createInvite(page, 'Tom Becker'), 'Tom Becker', 'tom-b');
  const inviteLink = member.page.getByRole('link', { name: 'Teammates', exact: true });
  await openAccount(member.page);
  await expect(member.page.getByRole('link', { name: 'Account settings', exact: true })).toBeVisible();
  await inviteLink.click();
  await expect(teammateCard(member.page)).toBeVisible();
  await expect(member.page.getByRole('button', { name: 'Invite', exact: true })).toHaveCount(0);

  await allow.click();
  await expect(allow).toBeChecked();
  await reopen(member.page);
  await openAccount(member.page);
  await inviteLink.click();
  await member.page.getByRole('button', { name: 'Invite', exact: true }).click();
  await createInvite(member.page, 'Ana Silva');
  const link = (await linkPanel(member.page).locator('code').textContent())!;

  // The new person sees the member's name, never the username they sign in with.
  const invited = await openInvite(browser, link);
  await expect(invited.page.getByRole('heading', { name: 'Tom Becker invited you to Factory', exact: true })).toBeVisible();
  await expect(invited.page.locator('body')).not.toContainText('tom-b');
  await invited.context.close();
  const ana = await join(link, 'Ana Silva', 'ana-s');
  await openAccount(ana.page);
  await ana.page.getByRole('link', { name: 'Teammates', exact: true }).click();
  await expect(ana.page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();

  await member.page.getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  await createInvite(member.page, 'Max Berg');
  const next = (await linkPanel(member.page).locator('code').textContent())!;
  await reopen(page);
  await visitSettings(page, 'teammates');
  await expect(teammateCard(page).locator('.teammates-list li', { hasText: 'Ana Silva' })).toContainText('Invited by Tom Becker');
  await expect(pendingInvites(page).locator('li', { hasText: 'Max Berg' })).toContainText(/From TB\s*Tom Becker/);

  await page.getByText('Team settings', { exact: true }).click();
  await allow.click();
  const confirm = page.getByRole('group', { name: 'Turn off invites from members' });
  await expect(confirm).toContainText('Members have 1 open invite link.');
  await confirm.getByRole('button', { name: 'Turn off', exact: true }).click();
  await expect(allow).not.toBeChecked();
  const late = await openInvite(browser, next);
  await expect(unusable(late.page)).toBeVisible();
  await expect(late.page.locator('body')).not.toContainText('Tom Becker');
  await member.page.getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  await member.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
  await expect(member.page.getByText('The admin turned off invites from members. Any open links you made no longer work.', { exact: true })).toBeVisible();
  // Turning it on again does not bring the old link back.
  await allow.click();
  await expect(allow).toBeChecked();
  await late.page.reload();
  await expect(unusable(late.page)).toBeVisible();
  await allow.click();
  await expect(allow).not.toBeChecked();
  for (const other of [member, ana, late]) await other.context.close();
});
