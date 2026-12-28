import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { openAccount } from './controls.js';
import type { Browser, Page } from '@playwright/test';
import { createHmac } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Provider sign-ins need browser-created accounts (FACTORY_E2E_SETUP_DIR=1) and the fixture's fake
// provider (FACTORY_E2E_SIGN_IN_PROVIDERS=1), which stands in for Google, GitHub and Authentik on this computer. It runs on its
// own fixture: its refused sign-ins count toward the same per-client limit as the other setup-directory tests.
test.skip(process.env.FACTORY_E2E_SETUP_DIR !== '1' || process.env.FACTORY_E2E_SIGN_IN_PROVIDERS !== '1', 'Dedicated sign-in provider fixture');

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// authenticatorCode is what an authenticator app shows for the base32 secret at the 30-second step (RFC 6238).
function authenticatorCode(secret: string, step: number) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const letter of secret.replace(/\s/g, '')) bits += alphabet.indexOf(letter).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g)!.map((byte) => parseInt(byte, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const sum = createHmac('sha1', key).update(counter).digest();
  const offset = sum[sum.length - 1] & 0x0f;
  return String((sum.readUInt32BE(offset) & 0x7fffffff) % 1000000).padStart(6, '0');
}

const unlinked = "This account isn't linked to Factory. Sign in with your password and link it from Account, or ask for an invite.";
const signOut = (page: Page) => page.getByRole('button', { name: 'Sign out', exact: true });
const linkedCard = (page: Page) => page.getByRole('region', { name: 'Linked sign-ins', exact: true });
const twoStepCard = (page: Page) => page.getByRole('region', { name: 'Two-step sign-in', exact: true });
const teammateCard = (page: Page) => page.getByRole('region', { name: 'People', exact: true });

// chooseAtProvider plays the person at the fake service page, which a real provider would show.
async function chooseAtProvider(page: Page, provider: 'Google' | 'GitHub' | 'Authentik', account: string) {
  await expect(page.getByRole('heading', { name: `Fake ${provider}: choose an account`, exact: true })).toBeVisible();
  await page.getByRole('button', { name: account, exact: true }).click();
}

async function signInWithPassword(page: Page, url: string, password: string) {
  await page.goto(url);
  await page.getByLabel('Email or username', { exact: true }).fill('operator');
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();
}

async function freshPage(browser: Browser) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  return { context, page: await context.newPage() };
}

test('an admin links Authentik and Google, signs in with both and still gives the two-step code, and a teammate joins through GitHub', async ({ page, browser }) => {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');

  // The sign-in page offers each provider set up on the server; an unlinked account is told what to do.
  await page.goto(url);
  await expect(page.getByRole('button', { name: 'Continue with Google', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Continue with GitHub', exact: true }).click();
  await chooseAtProvider(page, 'GitHub', 'octo-operator');
  // It is advice, not an error: a note, announced politely to screen readers.
  await expect(page.locator('.sign-in-notice')).toHaveText(unlinked);
  await expect(page.locator('.sign-in-notice')).toHaveAttribute('data-message', 'note');
  await expect(page.locator('[data-announcer="polite"]')).toContainText(unlinked);
  await expect(page).toHaveURL(`${url}/ui/`);
  await expect(signOut(page)).toHaveCount(0);

  const buttons = page.locator('.sign-in-provider-row button');
  await expect(buttons).toHaveText(['Continue with GitHub', 'Continue with Google', 'Continue with Authentik']);
  await expect(buttons.locator('svg[aria-hidden="true"]')).toHaveCount(3);
  await page.getByRole('button', { name: 'Continue with Authentik' }).click();
  await chooseAtProvider(page, 'Authentik', 'owner@example.org');
  await expect(page.getByText("Couldn't sign you in with Authentik. If you have a password, sign in with it and link Authentik under Account. Otherwise ask your admin.", { exact: true })).toBeVisible();
  // Linking from Account asks for the password first, then goes to the provider.
  await signInWithPassword(page, url, operatorPassword);
  await openAccount(page);
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
  await linkedCard(page).getByRole('button', { name: 'Link Authentik' }).click();
  await linkedCard(page).getByLabel('Password', { exact: true }).fill(operatorPassword);
  await linkedCard(page).getByRole('button', { name: 'Continue to Authentik' }).click();
  await chooseAtProvider(page, 'Authentik', 'owner@example.org');
  await expect(linkedCard(page).getByRole('button', { name: 'Unlink Authentik' })).toBeVisible();
  await expect(linkedCard(page).locator('strong svg[aria-hidden="true"]')).toHaveCount(3);
  const google = linkedCard(page).getByRole('listitem').filter({ hasText: 'Google' });
  await expect(google).toContainText('Not linked');
  await linkedCard(page).getByRole('button', { name: 'Link Google', exact: true }).click();
  const confirm = linkedCard(page).getByLabel('Password', { exact: true });
  await expect(confirm).toBeFocused();
  await confirm.fill('not the password');
  await linkedCard(page).getByRole('button', { name: 'Continue to Google', exact: true }).click();
  await expect(linkedCard(page).locator('#link-google-password-error')).toHaveText('That password is not right.');
  await confirm.fill(operatorPassword);
  await linkedCard(page).getByRole('button', { name: 'Continue to Google', exact: true }).click();
  await chooseAtProvider(page, 'Google', 'operator@example.com');
  await expect(page).toHaveURL(`${url}/ui/#account`);
  await expect(linkedCard(page).locator('[data-message="note"]')).toHaveText('Linked. You can now sign in with it from the sign-in page.');
  await expect(google).toContainText('Linked as operator@example.com');
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();

  // Signed out, Google alone signs the admin back in.
  await openAccount(page);
  await signOut(page).click();
  await page.getByRole('button', { name: 'Continue with Google', exact: true }).click();
  await chooseAtProvider(page, 'Google', 'operator@example.com');
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();

  await openAccount(page);
  await signOut(page).click();
  await expect(page.getByRole('button', { name: 'Continue with Authentik' })).toBeVisible();
  await page.getByRole('button', { name: 'Continue with Authentik' }).click();
  await chooseAtProvider(page, 'Authentik', 'owner@example.org');
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();

  // A teammate accepts an invite through GitHub: they choose a username, and the account is created linked to GitHub.
  await visitSettings(page, 'users');
  await page.getByRole('button', { name: 'Team settings', exact: true }).click();
  await expect(page.getByText('Connected', { exact: true })).toBeVisible();
  const checked = page.waitForResponse('**/teammates/sign-in/test');
  await page.getByRole('button', { name: 'Test again' }).click();
  expect((await checked).ok()).toBe(true);
  await expect(page.getByRole('button', { name: 'Test again' })).toBeEnabled();
  await page.getByRole('button', { name: 'Close team settings' }).click();
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await teammateCard(page).getByLabel('Their name (optional)', { exact: true }).fill('Noor Haddad');
  await teammateCard(page).getByRole('button', { name: 'Create invite link', exact: true }).click();
  const link = (await page.getByRole('region', { name: /^Invite link/ }).locator('code').textContent()) ?? '';
  expect(link).toMatch(/\/ui\/invite#[A-Za-z0-9_-]{43}$/);
  await page.getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  const invited = await freshPage(browser);
  await invited.page.goto(link);
  await expect(invited.page.locator('.sign-in-provider-row button')).toHaveText(['Continue with GitHub', 'Continue with Google', 'Continue with Authentik']);
  await expect(invited.page.getByRole('heading', { name: /invited you to Factory$|^You're invited to Factory$/ })).toBeVisible();
  await expect(invited.page.getByLabel('Username', { exact: true })).toHaveValue('noor-haddad');
  await invited.page.getByRole('button', { name: 'Continue with Authentik' }).click();
  await chooseAtProvider(invited.page, 'Authentik', 'owner@example.org');
  await expect(invited.page.getByText('Team sign-in was refused. Ask your admin.', { exact: true })).toBeVisible();
  await invited.page.getByLabel('Username', { exact: true }).fill('');
  await invited.page.getByRole('button', { name: 'Continue with GitHub', exact: true }).click();
  await expect(invited.page.locator('#invite-username-error')).toHaveText(/Use letters, numbers/);
  await expect(invited.page.getByLabel('Your name', { exact: true })).toHaveValue('Noor Haddad');
  await invited.page.getByLabel('Your name', { exact: true }).fill('Noor H. Haddad');
  await invited.page.getByLabel('Username', { exact: true }).fill('noor');
  await invited.page.getByRole('button', { name: 'Continue with GitHub', exact: true }).click();
  await chooseAtProvider(invited.page, 'GitHub', 'octo-newcomer');
  await openAccount(invited.page);
  await expect(invited.page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
  await expect(invited.page).toHaveURL(`${url}/ui/`);
  await openAccount(invited.page);
  await invited.page.getByRole('link', { name: 'Account settings', exact: true }).click();
  await expect(linkedCard(invited.page).getByRole('listitem').filter({ hasText: 'GitHub' })).toContainText('Linked as octo-newcomer');
  await expect(linkedCard(invited.page)).toContainText('Your account has no Factory password');
  await invited.context.close();
  await reopen(page);
  const noor = teammateCard(page).getByRole('listitem').filter({ hasText: 'noor' });
  await expect(noor).toContainText('Noor H. Haddad');
  await expect(noor.locator('.teammate-provider')).toHaveText('GitHub');
  await expect(teammateCard(page)).not.toContainText('octo-newcomer');

  // With two-step sign-in on, Google still leads to the code step.
  await openAccount(page);
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
  await twoStepCard(page).getByRole('button', { name: 'Turn on two-step sign-in', exact: true }).click();
  const secret = ((await twoStepCard(page).locator('.two-step-key code').textContent()) ?? '').replace(/\s/g, '');
  const enrolled = Math.floor(Date.now() / 30000);
  await twoStepCard(page).getByLabel('Password', { exact: true }).fill(operatorPassword);
  await twoStepCard(page).getByLabel('6-digit code the app shows', { exact: true }).fill(authenticatorCode(secret, enrolled));
  await twoStepCard(page).getByRole('button', { name: 'Turn on', exact: true }).click();
  await expect(page.locator('.two-step-codes code')).toHaveCount(10);
  const recovery = await page.locator('.two-step-codes code').allTextContents();
  await page.getByRole('button', { name: 'Done, I have saved them', exact: true }).click();
  await openAccount(page);
  await signOut(page).click();
  await page.getByRole('button', { name: 'Continue with Google', exact: true }).click();
  await chooseAtProvider(page, 'Google', 'operator@example.com');
  await expect(page.getByRole('heading', { name: 'Enter your code', exact: true })).toBeVisible();
  await expect(signOut(page)).toHaveCount(0);
  await page.getByLabel('6-digit code from your authenticator app', { exact: true }).fill(authenticatorCode(secret, enrolled + 1));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();

  // The fixture's server is shared with later tests, which sign the admin in with the password alone.
  await openAccount(page);
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
  await twoStepCard(page).getByRole('button', { name: 'Turn off', exact: true }).click();
  await twoStepCard(page).getByLabel('Password', { exact: true }).fill(operatorPassword);
  await twoStepCard(page).getByLabel('6-digit code or recovery code', { exact: true }).fill(recovery[0]);
  await twoStepCard(page).getByRole('button', { name: 'Turn off two-step sign-in', exact: true }).click();
  await expect(twoStepCard(page).locator('[data-message="note"]')).toHaveText('Two-step sign-in is off. Your other signed-in browsers were signed out.');
  await page.route('**/ui/api/v1/account/sign-in', async route => {
    const response = await route.fetch();
    const data = await response.json();
    for (const item of data.linked) if (item.provider === 'oidc') item.inactive = true;
    await route.fulfill({ response, json: data });
  });
  await page.reload();
  const previous = linkedCard(page).locator('[data-provider="oidc"]');
  await expect(previous).toContainText('No longer in use');
  await expect(previous).not.toContainText('Authentik');
  await previous.getByRole('button', { name: /Unlink/ }).click();
  await previous.getByLabel('Password', { exact: true }).fill(operatorPassword);
  await previous.getByRole('button', { name: /Unlink/ }).click();
  await expect(linkedCard(page)).toContainText('It no longer signs you in to this account.');
});
