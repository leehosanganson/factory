import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { openAccount } from './controls.js';
import type { Locator, Page } from '@playwright/test';
import { createHmac } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Two-step sign-in needs browser-created accounts and a server key (FACTORY_E2E_SETUP_DIR=1), not the strict password-file fixture.
test.skip(process.env.FACTORY_E2E_SETUP_DIR !== '1', 'Dedicated setup-directory fixture');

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

const stepNow = () => Math.floor(Date.now() / 30000);

// wrongCode is a six-digit code that no step near step accepts.
function wrongCode(secret: string, step: number) {
  const near = [step - 1, step, step + 1, step + 2].map((s) => authenticatorCode(secret, s));
  for (let i = 1; ; i += 1) {
    const code = String((i * 137713) % 1000000).padStart(6, '0');
    if (!near.includes(code)) return code;
  }
}

const teammateCard = (page: Page) => page.getByRole('region', { name: 'People', exact: true });
const twoStepCard = (page: Page) => page.getByRole('region', { name: 'Two-step sign-in', exact: true });
async function expectFieldError(page: Page, field: Locator, errorId: string, message: string) {
  await expect(page.locator(`#${errorId}`)).toHaveText(message);
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(field).toHaveAttribute('aria-describedby', new RegExp(errorId));
  await expect(field).toBeFocused();
}

const signOut = (page: Page) => page.getByRole('button', { name: 'Sign out', exact: true });

async function signInWithPassword(page: Page, url: string, username: string, password: string) {
  await page.goto(url);
  await page.getByLabel('Email or username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

test('a teammate turns on two-step sign-in, signs in with a code or a recovery code, and the admin can reset it', async ({ page, context }) => {
  const { url, operatorPassword } = await runtime();
  if (!operatorPassword) throw new Error('operator password is missing from the setup fixture');
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: new URL(url).origin });

  // The admin adds a teammate, who chooses their own password.
  await signInWithPassword(page, url, 'operator', operatorPassword);
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();
  await visitSettings(page, 'users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await page.getByRole('button', { name: 'Add person', exact: true }).click();
  await page.getByRole('button', { name: 'Use username' }).click();
  await page.getByRole('dialog').getByLabel('Name', { exact: true }).fill('Sasha Okafor');
  await page.getByRole('dialog').getByLabel('Username to sign in with', { exact: true }).fill('sasha');
  await page.getByRole('dialog').getByRole('button', { name: 'Add person', exact: true }).click();
  const starting = (await teammateCard(page).locator('.teammates-issued .teammates-password code').textContent()) ?? '';
  await page.getByRole('button', { name: 'Done, I have passed it on' }).click();
  await openAccount(page);
  await signOut(page).click();
  const password = 'sasha keeps the lighthouse 2026';
  await signInWithPassword(page, url, 'sasha', starting);
  await page.getByLabel('New password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();

  // Turning it on needs the password and a code from the new secret; the recovery codes are shown once.
  await openAccount(page);
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
  await expect(twoStepCard(page).getByText('Two-step sign-in is Off')).toBeVisible();
  await twoStepCard(page).getByRole('button', { name: 'Turn on two-step sign-in', exact: true }).click();
  await expect(twoStepCard(page).getByRole('img', { name: /QR code/ })).toBeVisible();
  await expect(twoStepCard(page).getByRole('link', { name: /Open in an authenticator app/ })).toHaveAttribute('href', /^otpauth:\/\/totp\/Factory:sasha\?/);
  const secret = ((await twoStepCard(page).locator('.two-step-key code').textContent()) ?? '').replace(/\s/g, '');
  expect(secret).toMatch(/^[A-Z2-7]{32}$/);
  const enrolled = stepNow();
  const enableField = twoStepCard(page).getByLabel('6-digit code the app shows', { exact: true });
  await expect(enableField).toHaveAttribute('inputmode', 'numeric');
  await expect(enableField).toHaveAttribute('autocomplete', 'one-time-code');
  const enablePassword = twoStepCard(page).getByLabel('Password', { exact: true });
  await enablePassword.fill('not the password');
  await enableField.fill(authenticatorCode(secret, enrolled));
  await twoStepCard(page).getByRole('button', { name: 'Turn on', exact: true }).click();
  await expectFieldError(page, enablePassword, 'two-step-enable-password-error', 'That password is not right.');
  await enablePassword.fill(password);
  await twoStepCard(page).getByRole('button', { name: 'Turn on', exact: true }).click();
  const recovery = page.getByRole('region', { name: /Save your recovery codes/ });
  await expect(recovery.getByRole('heading')).toBeFocused();
  await expect(recovery.getByText('Shown only once', { exact: true })).toBeVisible();
  const codes = await recovery.locator('.two-step-codes code').allTextContents();
  expect(codes).toHaveLength(10);
  await recovery.getByRole('button', { name: 'Copy codes', exact: true }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(codes.join('\n'));
  await recovery.getByRole('button', { name: 'Done, I have saved them', exact: true }).click();
  await expect(twoStepCard(page).getByText('10 recovery codes left')).toBeVisible();

  // Mistakes on the other forms are explained under their own field.
  await twoStepCard(page).getByRole('button', { name: 'New recovery codes', exact: true }).click();
  const newCodesField = twoStepCard(page).getByLabel('6-digit code from your app', { exact: true });
  await newCodesField.fill(wrongCode(secret, enrolled));
  await twoStepCard(page).getByRole('button', { name: 'Make new codes', exact: true }).click();
  await expectFieldError(page, newCodesField, 'two-step-codes-code-error', "That code didn't work. Try again.");
  await twoStepCard(page).getByRole('button', { name: 'Cancel', exact: true }).click();
  await twoStepCard(page).getByRole('button', { name: 'Turn off', exact: true }).click();
  const offPassword = twoStepCard(page).getByLabel('Password', { exact: true });
  await offPassword.fill('not the password');
  await twoStepCard(page).getByLabel('6-digit code or recovery code', { exact: true }).fill(codes[9]);
  await twoStepCard(page).getByRole('button', { name: 'Turn off two-step sign-in', exact: true }).click();
  await expectFieldError(page, offPassword, 'two-step-off-password-error', 'That password is not right.');
  await twoStepCard(page).getByRole('button', { name: 'Keep it on', exact: true }).click();
  await reopen(page);
  await expect(twoStepCard(page).getByText('Two-step sign-in is On')).toBeVisible();
  for (const code of codes) await expect(page.getByText(code)).toHaveCount(0);
  await openAccount(page);
  await signOut(page).click();

  // The password alone no longer signs in; a wrong code shows its error under the field.
  await signInWithPassword(page, url, 'sasha', password);
  await expect(page.getByRole('heading', { name: 'Enter your code', exact: true })).toBeVisible();
  await expect(page.getByText('Where amazing things start')).toHaveCount(0);
  await expect(signOut(page)).toHaveCount(0);
  const codeField = page.getByLabel('6-digit code from your authenticator app', { exact: true });
  await expect(codeField).toBeFocused();
  await expect(codeField).toHaveAttribute('inputmode', 'numeric');
  await expect(codeField).toHaveAttribute('autocomplete', 'one-time-code');
  await codeField.fill(wrongCode(secret, enrolled));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  const fieldError = page.locator('#sign-in-code-error');
  await expect(fieldError).toHaveText("That code didn't work. Try again.");
  await expect(codeField).toHaveAttribute('aria-invalid', 'true');
  await expect(codeField).toHaveAttribute('aria-describedby', /sign-in-code-error/);
  await expect(codeField).toBeFocused();
  const fieldBox = await codeField.boundingBox();
  const errorBox = await fieldError.boundingBox();
  expect(errorBox!.y - (fieldBox!.y + fieldBox!.height)).toBeLessThan(24);
  // A double click sends the code once, so it cannot use up the one-time ticket and return to the password step.
  await codeField.fill(authenticatorCode(secret, enrolled + 1));
  await page.getByRole('button', { name: 'Sign in', exact: true }).dblclick();
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Enter your code', exact: true })).toHaveCount(0);
  await openAccount(page);
  await signOut(page).click();

  // A recovery code works once.
  for (const attempt of ['first', 'again']) {
    await signInWithPassword(page, url, 'sasha', password);
    await page.getByRole('button', { name: 'Use a recovery code', exact: true }).click();
    const recoveryField = page.getByLabel('Recovery code', { exact: true });
    await expect(recoveryField).toBeFocused();
    await recoveryField.fill(codes[0]);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    if (attempt === 'first') {
      await openAccount(page);
      await expect(signOut(page)).toBeVisible();
      await openAccount(page);
      await page.getByRole('link', { name: 'Account settings', exact: true }).click();
      await expect(twoStepCard(page).getByText('9 recovery codes left')).toBeVisible();
      await openAccount(page);
      await signOut(page).click();
    } else {
      await expect(page.locator('#sign-in-code-error')).toHaveText("That recovery code didn't work. Each one works only once.");
      await expect(signOut(page)).toHaveCount(0);
    }
  }

  // The admin resets the teammate's two-step sign-in after a confirm step.
  await signInWithPassword(page, url, 'operator', operatorPassword);
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();
  await visitSettings(page, 'users');
  const row = teammateCard(page).locator('li', { hasText: 'Sasha Okafor' });
  await expect(row.getByText('Two-step sign-in on', { exact: true })).toBeVisible();
  await row.getByRole('button', { name: 'Actions for Sasha Okafor' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Reset two-step sign-in', exact: true }).click();
  const confirm = page.getByRole('group', { name: 'Reset two-step sign-in for Sasha Okafor' });
  await expect(confirm).toBeVisible();
  await expect(confirm.getByRole('button', { name: 'Reset two-step sign-in', exact: true })).toBeFocused();
  await confirm.getByRole('button', { name: 'Reset two-step sign-in', exact: true }).click();
  await expect(teammateCard(page).getByText('Two-step sign-in is off for Sasha Okafor.', { exact: false })).toBeVisible();
  await expect(row.getByText('Two-step sign-in on', { exact: true })).toHaveCount(0);
  await openAccount(page);
  await signOut(page).click();
  await signInWithPassword(page, url, 'sasha', password);
  await openAccount(page);
  await expect(signOut(page)).toBeVisible();
});
