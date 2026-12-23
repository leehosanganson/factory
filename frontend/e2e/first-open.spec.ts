import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { mockAISetup } from './ai-setup-mocks.js';
import { expect, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The screens before the app and the account page. Setup, sessions and invites are mocked, so each test sets a known state.
async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
}

const errors = (page: Page) => page.locator('[data-message="error"]:not(:empty)');
const violations = async (page: Page) => (await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'best-practice']).analyze()).violations;
const signedOut = (page: Page) => page.route('**/ui/session', (route) => route.fulfill({ json: { authenticated: false, password_login: true, sign_in_providers: ['github', 'google'] } }));

test('when Factory does not answer, the page says so and opens on another try, without mentioning setup', async ({ page }) => {
  const { url } = await fixture();
  await page.route('**/ui/setup', (route) => route.abort());
  await page.goto(url);
  await expect(page.getByRole('heading', { name: 'Factory did not open', exact: true })).toBeVisible();
  await expect(errors(page)).toHaveText('Could not reach Factory. Check your connection, then try again.');
  await expect(page.getByText('Set up Factory')).toHaveCount(0);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.unroute('**/ui/setup');
  await page.route('**/ui/setup', async (route) => { await gate; await route.fulfill({ json: { required: false } }); });
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByText('Opening Factory…')).toBeVisible();
  await expect(page.getByText('Set up Factory')).toHaveCount(0);
  release();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
});

test('the first account is checked field by field before it is sent', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  const posted: string[] = [];
  await page.route('**/ui/setup', (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { required: true, token_required: true, token_available: true } });
    posted.push(route.request().postData() ?? '');
    return posted.length === 1 ? route.fulfill({ status: 401, body: '' }) : route.fulfill({ json: {} });
  });
  await page.route('**/ui/login', (route) => route.fulfill({ status: 401, json: {} }));
  await page.goto(url);
  await expect(page.getByRole('heading', { name: 'Set up Factory', exact: true })).toBeVisible();
  const create = page.getByRole('button', { name: 'Create account', exact: true });
  const token = page.getByLabel('Setup token', { exact: true });
  const username = page.getByLabel('Username', { exact: true });
  const password = page.getByLabel('Password', { exact: true });
  await create.click();
  await expect(token).toBeFocused();
  await token.fill('wrong token');
  await username.fill('two words');
  await create.click();
  await expect(username).toBeFocused();
  await expect(username).toHaveAccessibleDescription(/^Use letters, numbers/);
  await username.fill('owner');
  await password.fill('short');
  await expect(password).toHaveAccessibleDescription('At least 16 characters: 11 more to go.');
  await create.click();
  await expect(password).toBeFocused();
  await expect(errors(page)).toHaveText('Use a password of at least 16 characters.');
  await password.fill('a long enough phrase');
  await create.click();
  await expect(token).toBeFocused();
  await expect(errors(page)).toHaveText('The setup token is not valid.');
  await token.fill('right token');
  await create.click();
  await expect(page.getByText('Account created. Sign in to continue.')).toBeVisible();
  expect(new URLSearchParams(posted[1]).get('username')).toBe('owner');
  expect(posted).toHaveLength(2);
});

test('a refused sign-in is explained between the password and the button, and the password is ready to retype', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/login', async (route) => { await gate; await route.fulfill({ status: 401, json: {} }); });
  await page.goto(url);
  const password = page.getByLabel('Password', { exact: true });
  await expect(page.getByLabel('Username', { exact: true })).toBeFocused();
  await page.keyboard.type('alex');
  await password.fill('not the password');
  await password.press('Enter');
  await expect(page.getByRole('button', { name: 'Signing in…', exact: true })).toBeVisible();
  release();
  await expect(errors(page)).toHaveText('Username or password was not accepted.');
  await expect(password).toBeFocused();
  await expect(password).toHaveValue('');
  await expect(password).toHaveAccessibleDescription(/^Username or password was not accepted\. Check both, then try again\./);
  await expect(page.getByLabel('Username', { exact: true })).toHaveValue('alex');
  const top = async (selector: string) => (await page.locator(selector).boundingBox())!.y;
  expect(await top('#token')).toBeLessThan(await top('.error'));
  expect(await top('.error')).toBeLessThan(await top('button[type=submit]'));
  expect(await top('button[type=submit]')).toBeLessThan(await top('.sign-in-providers'));
});

test('a password can be shown while typing, by keyboard too, and is hidden again when it is sent', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  await page.route('**/ui/login', (route) => route.fulfill({ status: 401, json: {} }));
  await page.goto(url);
  const password = page.getByLabel('Password', { exact: true });
  await page.getByLabel('Username', { exact: true }).fill('alex');
  await password.fill('an example phrase');
  await expect(password).toHaveAttribute('type', 'password');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Show password', exact: true })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(password).toHaveAttribute('type', 'text');
  await expect(page.getByRole('button', { name: 'Hide password', exact: true })).toBeFocused();
  await password.press('Enter');
  await expect(password).toHaveAttribute('type', 'password');
});

async function openInvite(page: Page, name: string) {
  const { url } = await fixture();
  await page.route('**/ui/api/v1/invites/check', (route) => route.fulfill({ json: { name, expires_at: '2027-02-10T22:00:00Z', sign_in_providers: ['github'] } }));
  await page.goto(`${url}/ui/invite#example`);
  await expect(page.getByRole('heading', { name: 'Join Factory', exact: true })).toBeVisible();
}

test('the username follows the name until the person chooses their own', async ({ page }) => {
  await openInvite(page, "Zoë O'Neill-Åberg");
  const name = page.getByLabel('Your name', { exact: true });
  const username = page.getByLabel('Username', { exact: true });
  await expect(username).toHaveValue('zoe-oneill-aberg');
  await name.fill('陳');
  await expect(username).toHaveValue('');
  await name.fill('n'.repeat(70));
  await expect(username).toHaveValue('n'.repeat(64));
  await username.fill('zoe');
  await name.fill('Zoë Åberg');
  await expect(username).toHaveValue('zoe');
  await username.fill('');
  await name.fill('Zoë A');
  await expect(username).toHaveValue('zoe-a');
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`joining, signing in and the account page pass axe on a phone in ${colorScheme} mode`, async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 780 });
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const fits = async () => {
      expect(await violations(page)).toEqual([]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      for (const control of await page.locator('main :is(a, button, input, summary):visible').all()) expect((await control.boundingBox())!.height, await control.innerText()).toBeGreaterThanOrEqual(44);
    };
    await openInvite(page, 'Alexandra'.repeat(8));
    await page.getByRole('button', { name: 'Create account and sign in', exact: true }).click();
    await expect(errors(page)).toBeVisible();
    await fits();
    const { url, token } = await fixture();
    const setup = { required: true, token_required: true, token_available: false };
    await page.route('**/ui/setup', (route) => route.fulfill({ json: setup }));
    await page.goto(url);
    await expect(page.getByText('does not let the first visitor become its owner')).toBeVisible();
    await fits();
    setup.required = false;
    await mockAISetup(page, { ready: true, repositories: ['fixture'] });
    await page.reload();
    await expect(page.getByLabel('Access token')).toBeVisible();
    await fits();
    await page.getByLabel('Access token').fill(token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
    await page.route('**/ui/api/v1/account/two-step', (route) => route.fulfill({ json: { available: true, enabled: false } }));
    await page.route('**/ui/api/v1/account/sign-in', (route) => route.fulfill({ json: { providers: ['github'], linked: [{ provider: 'github', label: 'alexandra'.repeat(8), linked_at: '2026-12-01T10:00:00Z' }] } }));
    await page.evaluate(() => { window.location.hash = '#account'; });
    await expect(page.getByRole('heading', { name: 'Account', level: 1, exact: true })).toBeVisible();
    await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
    await expect(page.getByRole('button', { name: 'Unlink GitHub', exact: true })).toBeVisible();
    await fits();
  });
}
