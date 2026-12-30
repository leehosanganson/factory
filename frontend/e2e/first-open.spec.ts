import { colour } from './colours.js';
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

test('after Try again the title of the next page has the focus', async ({ page }) => {
  const { url } = await fixture();
  let answer: 'nothing' | 'busy' | 'needed' = 'nothing';
  await page.route('**/ui/setup', (route) => answer === 'nothing' ? route.abort() : answer === 'busy' ? route.fulfill({ status: 503, body: '' }) : route.fulfill({ json: { required: true, token_required: false } }));
  await page.goto(url);
  const failed = page.getByRole('heading', { name: 'Factory did not open', exact: true });
  await expect(failed).toBeFocused();
  answer = 'busy';
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(errors(page)).toHaveText('Factory answered, but it is not ready yet. Try again in a moment.');
  await expect(failed).toBeFocused();
  answer = 'needed';
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Set up Factory', exact: true })).toBeFocused();
  await expect(page.getByText('Where great things start')).toHaveCount(0);
});

// submitTwice sends the page's form twice in one go, before the page can draw the button as busy.
const submitTwice = (page: Page) => page.locator('form').first().evaluate((form: HTMLFormElement) => { form.requestSubmit(); form.requestSubmit(); });

test('setup sends one request for a double submit, and says so when it is offline or tried too often', async ({ page }) => {
  const { url } = await fixture();
  let answer: 'offline' | 'too many' | 'refused' = 'offline';
  let posts = 0;
  let release: () => void = () => undefined;
  await page.route('**/ui/setup', async (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { required: true, token_required: false } });
    posts += 1;
    if (answer === 'offline') return route.abort();
    if (answer === 'too many') return route.fulfill({ status: 429, body: '' });
    await new Promise<void>((resolve) => { release = resolve; });
    return route.fulfill({ status: 503, body: '' });
  });
  await page.goto(url);
  const steps = page.getByRole('list', { name: 'Setup steps', exact: true }).getByRole('listitem');
  await expect(steps).toHaveText(['Account', 'Agent']);
  await expect(steps.first()).toHaveAttribute('aria-current', 'step');
  await page.getByLabel('Username', { exact: true }).fill('owner');
  const password = page.getByLabel('Password', { exact: true });
  await password.fill('a long enough phrase');
  const create = page.getByRole('button', { name: 'Create account', exact: true });
  await create.click();
  await expect(errors(page)).toHaveText('Could not reach Factory. Check your connection, then try again.');
  answer = 'too many';
  await create.click();
  await expect(errors(page)).toHaveText('Too many tries. Wait a few minutes, then try again.');
  await expect(password).toHaveValue('a long enough phrase');
  answer = 'refused';
  posts = 0;
  await submitTwice(page);
  await expect.poll(() => posts).toBe(1);
  release();
  await expect(errors(page)).toHaveText('Setup failed. Check your inputs and try again.');
  expect(posts).toBe(1);
});

test('each setup command shows whole with a copy button, and is selected when the browser refuses the clipboard', async ({ page, context }) => {
  const { url } = await fixture();
  await page.setViewportSize({ width: 360, height: 780 });
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: new URL(url).origin });
  await page.route('**/ui/setup', (route) => route.fulfill({ json: { required: true, token_required: true, token_available: false } }));
  await page.goto(url);
  const setting = 'FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password';
  const line = page.getByRole('group', { name: 'password file line', exact: true });
  await expect(line).toHaveText(setting);
  await expect(page.locator('.command-line')).toHaveCount(4);
  // A long line wraps inside its box, so none of it is cut off.
  expect((await line.boundingBox())!.height).toBeGreaterThan(60);
  expect(await line.evaluate((element) => element.scrollWidth <= element.clientWidth && element.scrollHeight <= element.clientHeight)).toBe(true);
  const button = page.locator('.command-line').filter({ has: line }).getByRole('button');
  await expect(button).toHaveAccessibleName('Copy password file line');
  await button.click();
  await expect(button).toHaveAccessibleName('Copied password file line');
  await expect(page.locator('[data-announcer="polite"]')).toHaveText('Copied.');
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(setting);
  // A page opened over plain http from another computer has no clipboard at all.
  await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true }));
  await button.click();
  await expect(page.getByText('Your browser did not allow copying. The text is selected, so you can copy it yourself.', { exact: true }).first()).toBeVisible();
  await expect(button).toHaveAccessibleName('Copy password file line');
  expect(await page.evaluate(() => window.getSelection()?.toString())).toBe(setting);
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
  await expect(password).toHaveAccessibleDescription('At least 16 characters 11 more');
  await create.click();
  await expect(password).toBeFocused();
  await expect(errors(page)).toHaveText('Use a password of at least 16 characters.');
  // The error replaces the rule under the field, which comes back with the next key.
  await expect(password).toHaveAccessibleDescription('Use a password of at least 16 characters.');
  await expect(page.getByText(/at least 16 characters/i)).toHaveCount(1);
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

test('token sign-in centres the card without a decorative scene on desktop and phone', async ({ page }) => {
  const { url } = await fixture();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(url);
  await expect(page.getByLabel('Access token')).toBeVisible();
  await expect(page.getByText('It stays in this form and is not saved.')).toHaveCount(0);
  await expect(page.locator('.entry-scene')).toHaveCount(0);
  const card = page.locator('.entry-card');
  const desktop = (await card.boundingBox())!;
  expect(desktop.x + desktop.width / 2).toBeCloseTo(720, 0);
  expect(desktop.y + desktop.height / 2).toBeCloseTo(450, 0);
  await page.setViewportSize({ width: 390, height: 844 });
  const phone = (await card.boundingBox())!;
  expect(phone.y).toBeGreaterThan(100);
  expect(phone.y + phone.height).toBeLessThanOrEqual(844);
});

test('an email longer than a username reaches sign-in unchanged', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  await page.route('**/ui/login', route => route.fulfill({ status: 401, json: {} }));
  await page.goto(url);
  const email = 'Lee.' + 'a'.repeat(55) + '@Example.com';
  const field = page.getByLabel('Email or username', { exact: true });
  await expect(field).toBeFocused();
  await page.evaluate(() => { document.documentElement.style.fontSize = '107%'; });
  for (const [width, height] of [[390, 844], [768, 1024], [1024, 768], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme: width === 390 || width === 1024 ? 'dark' : 'light' });
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    for (const target of await page.locator('.entry-card :is(input, button):visible').all()) {
      const box = (await target.boundingBox())!;
      expect(Math.min(box.height, box.width)).toBeGreaterThanOrEqual(44);
    }
    if (process.env.SHOTS) await page.screenshot({ path: process.env.SHOTS + '/sign-in-' + width + '.png' });
  }
  await field.fill(email);
  const posted = page.waitForRequest('**/ui/login');
  await page.getByLabel('Password', { exact: true }).fill('wrong password');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await posted).postDataJSON().username).toBe(email);
});

test('provider buttons match Sign in and show when a provider is opening', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/sign-in/google/start', async route => { await gate; await route.fulfill({ status: 503 }); });
  await page.goto(url);
  const signIn = page.getByRole('button', { name: 'Sign in', exact: true });
  for (const name of ['Google', 'GitHub']) {
    const provider = page.getByRole('button', { name: 'Continue with ' + name });
    expect((await provider.boundingBox())!.height).toBe((await signIn.boundingBox())!.height);
    await expect(provider).toHaveCSS('background-color', await colour(page, 'button-face'));
  }
  await page.getByRole('button', { name: 'Continue with Google' }).click();
  const opening = page.getByRole('button', { name: 'Opening Google…' });
  await expect(opening.locator('svg[aria-hidden="true"]')).toBeVisible();
  await expect(opening).toHaveCSS('cursor', 'wait');
  await expect(opening).toHaveCSS('background-color', await colour(page, 'accent-tint'));
  release();
});

test('password and service sign-in wait for each other', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  let release!: () => void;
  let gate = new Promise<void>((resolve) => { release = resolve; });
  const sent: string[] = [];
  for (const path of ['login', 'sign-in/google/start', 'sign-in/github/start']) await page.route(`**/ui/${path}`, async (route) => {
    sent.push(path);
    await gate;
    await route.fulfill({ status: path === 'login' ? 401 : 503, json: {} });
  });
  await page.goto(url);
  const password = page.getByLabel('Password', { exact: true });
  const signIn = page.getByRole('button', { name: 'Sign in', exact: true });
  const google = page.getByRole('button', { name: 'Continue with Google', exact: true });
  await page.getByLabel('Email or username', { exact: true }).fill('alex');
  await password.fill('a password');

  await google.click();
  await expect(page.getByRole('button', { name: 'Opening Google…', exact: true })).toBeFocused();
  await expect(signIn).toHaveAttribute('aria-disabled', 'true');
  await signIn.click({ force: true });
  await password.press('Enter');
  await expect(password).toBeFocused();
  await expect(password).toHaveValue('a password');
  release();
  await expect(errors(page)).toBeVisible();
  await expect(signIn).toHaveAttribute('aria-disabled', 'false');
  expect(sent).toEqual(['sign-in/google/start']);

  gate = new Promise<void>((resolve) => { release = resolve; });
  await signIn.click();
  await expect(page.getByRole('button', { name: 'Signing in…', exact: true })).toBeFocused();
  await expect(google).toHaveAttribute('aria-disabled', 'true');
  await google.click({ force: true });
  await page.getByRole('button', { name: 'Continue with GitHub', exact: true }).click({ force: true });
  release();
  await expect(errors(page)).toHaveText('Username or password was not accepted.');
  await expect(google).toHaveAttribute('aria-disabled', 'false');
  expect(sent).toEqual(['sign-in/google/start', 'login']);
});

test('a refused service sign-in is explained when the session cannot be read', async ({ page }) => {
  const { url } = await fixture();
  await page.route('**/ui/session', (route) => route.abort());
  await page.goto(`${url}#sign-in=refused`);
  await expect(errors(page)).toHaveText("Couldn't sign you in with Team sign-in. If you have a password, sign in with it and link Team sign-in under Account. Otherwise ask your admin.");
});

// openLinkedSignIns opens the account page with the given linked sign-ins; unlinking removes one.
async function openLinkedSignIns(page: Page, providers: string[], linked: { provider: string; label: string; linked_at: string; inactive?: boolean }[]) {
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true, repositories: ['fixture'] });
  await page.route('**/ui/api/v1/account/sign-in', (route) => route.fulfill({ json: { providers, linked, password: true } }));
  await page.route('**/ui/api/v1/account/sign-in/unlink', (route) => {
    const { provider } = route.request().postDataJSON();
    linked = linked.filter((item) => item.provider !== provider);
    return route.fulfill({ json: { unlinked: true } });
  });
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate(() => { window.location.hash = '#account'; });
  await expect(page.getByRole('heading', { name: 'Account', level: 1, exact: true })).toBeVisible();
  return page.getByRole('region', { name: 'Linked sign-ins', exact: true });
}

for (const providers of [['google'], []]) test(`a link to a service that is no longer set up can be removed with ${providers.length || 'no'} other service`, async ({ page }) => {
  const card = await openLinkedSignIns(page, providers, [{ provider: 'github', label: 'alex-gh', linked_at: '2026-12-01T10:00:00Z' }]);
  const old = card.locator('[data-provider="github"]');
  await expect(old).toContainText('No longer in use');
  await expect(card.getByRole('listitem')).toHaveCount(providers.length + 1);
  await old.getByRole('button', { name: 'Unlink GitHub', exact: true }).click();
  await old.getByLabel('Password', { exact: true }).fill('the account password');
  await old.getByRole('button', { name: 'Unlink GitHub', exact: true }).click();
  await expect(card).toContainText('GitHub is unlinked. It no longer signs you in to this account.');
  await expect(card.getByRole('listitem')).toHaveCount(providers.length);
});

test('linking works again after Back from the service', async ({ page }) => {
  const card = await openLinkedSignIns(page, ['google', 'github'], []);
  let started = 0;
  await page.route('**/stand-in-service', (route) => route.fulfill({ contentType: 'text/html', body: '<title>Google</title>' }));
  // An empty answer leaves this page open, as the browser's cache does.
  await page.route('**/stand-in-service', (route) => route.fulfill({ status: 204 }), { times: 1 });
  await page.route('**/ui/api/v1/account/sign-in/link', (route) => { started++; return route.fulfill({ json: { url: '/stand-in-service' } }); });
  await card.getByRole('button', { name: 'Link Google', exact: true }).click();
  await card.getByLabel('Password', { exact: true }).fill('the account password');
  await card.getByRole('button', { name: 'Continue to Google', exact: true }).click();
  await expect(card.getByRole('button', { name: 'Opening Google…', exact: true })).toBeVisible();
  await expect.poll(() => started).toBe(1);
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })));
  await expect(card.getByRole('button', { name: 'Link GitHub', exact: true })).toHaveAttribute('aria-disabled', 'false');
  // A test that ends while the page is leaving cannot remove its routes.
  const left = page.waitForResponse('**/stand-in-service');
  await card.getByRole('button', { name: 'Continue to Google', exact: true }).click();
  await expect.poll(() => started).toBe(2);
  await left;
  await page.waitForURL('**/stand-in-service');
});

test('a refused sign-in is explained between the password and the button, and the password is ready to retype', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/login', async (route) => { await gate; await route.fulfill({ status: 401, json: {} }); });
  await page.goto(url);
  const password = page.getByLabel('Password', { exact: true });
  await expect(page.getByLabel('Email or username', { exact: true })).toBeFocused();
  await page.keyboard.type('alex');
  await password.fill('not the password');
  await password.press('Enter');
  await expect(page.getByRole('button', { name: 'Signing in…', exact: true })).toBeVisible();
  release();
  await expect(errors(page)).toHaveText('Username or password was not accepted.');
  await expect(password).toBeFocused();
  await expect(password).toHaveValue('');
  await expect(password).toHaveAccessibleDescription(/^Username or password was not accepted\. Check both, then try again\./);
  await expect(page.getByLabel('Email or username', { exact: true })).toHaveValue('alex');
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
  await page.getByLabel('Email or username', { exact: true }).fill('alex');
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

async function openInvite(page: Page, name: string, from: { inviter?: string; team?: string } = {}) {
  const { url } = await fixture();
  await page.route('**/ui/api/v1/invites/check', (route) => route.fulfill({ json: { name, ...from, expires_at: '2027-02-10T22:00:00Z', sign_in_providers: ['github'] } }));
  await page.goto(`${url}/ui/invite#example`);
  await expect(page.getByRole('heading', { name: from.inviter ? `${from.inviter} invited you to ${from.team || 'Factory'}` : `You're invited to ${from.team || 'Factory'}`, exact: true })).toBeVisible();
}

test('an invite from an admin without a shown name names only the team', async ({ page }) => {
  await openInvite(page, '', { inviter: '', team: 'Harbour Lab' });
});

test('an unnamed team still has a visible invitation title', async ({ page }) => {
  await openInvite(page, '');
  await expect(page.locator('#invite-title')).toHaveText(/Join Factory$/);
  await expect(page.locator('#invite-title')).not.toHaveClass(/sr-only/);
});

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
  await name.fill('Søren Straße');
  await expect(username).toHaveValue('soren-strasse');
  await name.fill('Łukasz Æther Þór Dağlı');
  await expect(username).toHaveValue('lukasz-aether-thor-dagli');
});

test('an invite shows who sent it beside the face the newcomer will have', async ({ page }) => {
  await openInvite(page, '', { inviter: 'Priya Nair', team: 'Harbour Lab' });
  const faces = page.locator('.invite-face');
  await expect(faces.locator('bdi')).toHaveText(['Priya Nair', 'You']);
  await page.getByLabel('Your name', { exact: true }).fill('Morgan Diaz');
  await expect(faces.locator('bdi')).toHaveText(['Priya Nair', 'Morgan Diaz']);
  await expect(faces.locator('.entry-face')).toHaveText(['PN', 'MD']);
  // Without a name, teammates see the username.
  await page.getByLabel('Your name', { exact: true }).fill('');
  await page.getByLabel('Username', { exact: true }).fill('mo');
  await expect(faces.locator('bdi')).toHaveText(['Priya Nair', 'mo']);
});

test('a bar under a new password fills one part for each character it still needs', async ({ page }) => {
  await openInvite(page, 'Alex');
  const password = page.getByLabel('Password', { exact: true });
  const bar = page.locator('.password-length');
  const filled = bar.locator('i[data-filled]');
  await expect(bar.locator('i')).toHaveCount(16);
  await expect(filled).toHaveCount(0);
  await password.fill('nine char');
  await expect(filled).toHaveCount(9);
  await page.getByRole('button', { name: 'Join', exact: true }).click();
  await expect(bar).toHaveAttribute('data-state', 'short');
  await password.fill('sixteen letters!');
  await expect(filled).toHaveCount(16);
  await expect(bar).toHaveAttribute('data-state', 'enough');
  await password.fill('sixteen letters and more');
  await expect(filled).toHaveCount(16);
});

test('the sign-in code is one field in six boxes, and a recovery code has a plain field', async ({ page }) => {
  const { url } = await fixture();
  await signedOut(page);
  await page.goto(`${url}#sign-in=code`);
  const boxes = page.locator('.code-boxes');
  const code = page.getByLabel(/^6-digit code/);
  await expect(boxes.locator('input')).toHaveCount(1);
  await code.pressSequentially('12a3-4');
  await expect(code).toHaveValue('1234');
  // Many apps show the code in two halves, so a pasted one brings a space.
  await code.selectText();
  await code.evaluate(() => document.execCommand('insertText', false, '482 913'));
  await expect(code).toHaveValue('482913');
  await code.press('End');
  await code.press('7');
  await expect(code).toHaveValue('482913');
  await page.getByRole('button', { name: 'Use a recovery code', exact: true }).click();
  await expect(boxes).toHaveCount(0);
  await page.getByLabel('Recovery code', { exact: true }).fill('ab1d-efgh-jkmn');
  await expect(page.getByLabel('Recovery code', { exact: true })).toHaveValue('ab1d-efgh-jkmn');
});

test('a password that is too long is refused with the reason and is never cut', async ({ page }) => {
  await openInvite(page, 'Alex');
  let posts = 0;
  await page.route('**/ui/api/v1/invites/accept', (route) => { posts += 1; return route.fulfill({ status: 503, json: {} }); });
  const password = page.getByLabel('Password', { exact: true });
  await password.fill('a'.repeat(1100));
  await expect(password).toHaveValue('a'.repeat(1100));
  await password.press('Enter');
  await expect(errors(page)).toHaveText('Use a password of at most 1024 bytes.');
  await expect(password).toBeFocused();
  expect(posts).toBe(0);
});

test('an invite sends one request for a double submit, and a shown password is hidden when the send is refused', async ({ page }) => {
  await openInvite(page, 'Alex');
  let posts = 0;
  let release: () => void = () => undefined;
  await page.route('**/ui/api/v1/invites/accept', async (route) => {
    posts += 1;
    await new Promise<void>((resolve) => { release = resolve; });
    await route.fulfill({ status: 409, json: { error: { code: 'username_taken', message: 'taken' } } });
  });
  const password = page.getByLabel('Password', { exact: true });
  await password.fill('too short');
  await page.getByRole('button', { name: 'Show password', exact: true }).click();
  await expect(password).toHaveAttribute('type', 'text');
  await password.press('Enter');
  await expect(errors(page)).toHaveText('Use a password of at least 16 characters.');
  await expect(password).toHaveAttribute('type', 'password');
  await password.fill('a long enough phrase');
  await page.getByRole('button', { name: 'Show password', exact: true }).click();
  await submitTwice(page);
  await expect.poll(() => posts).toBe(1);
  release();
  await expect(errors(page)).toHaveText('That username is already used on this server. Choose another.');
  await expect(password).toHaveAttribute('type', 'password');
  await expect(password).toHaveValue('a long enough phrase');
  expect(posts).toBe(1);
});

test('an accepted invite is not sent again while the app opens', async ({ page }) => {
  await openInvite(page, 'Alex');
  let posts = 0;
  await page.route('**/ui/api/v1/invites/accept', (route) => { posts += 1; return route.fulfill({ json: {} }); });
  // The app answers with nothing to show, so the browser keeps the used form on screen.
  const opening = page.waitForRequest((request) => request.isNavigationRequest());
  await page.route('**/ui/', (route) => route.fulfill({ status: 204 }));
  await page.getByLabel('Password', { exact: true }).fill('a long enough phrase');
  await submitTwice(page);
  await opening;
  await submitTwice(page);
  await page.waitForTimeout(200);
  expect(posts).toBe(1);
  await expect(errors(page)).toHaveCount(0);
});

test('an expired invite says who can help, also when it expires while the form is open', async ({ page }) => {
  await openInvite(page, 'Alex');
  const expired = { status: 404, json: { error: { code: 'invite_invalid', message: 'This invite link is not valid.' } } };
  await page.route('**/ui/api/v1/invites/accept', (route) => route.fulfill(expired));
  await page.getByLabel('Password', { exact: true }).fill('a long enough phrase');
  await page.getByRole('button', { name: 'Join', exact: true }).click();
  const title = page.getByRole('heading', { name: "This invite link can't be used", exact: true });
  await expect(title).toBeFocused();
  await expect(page.getByText('Ask the person who invited you for a new one.')).toBeVisible();
  await page.route('**/ui/api/v1/invites/check', (route) => route.fulfill(expired));
  await page.reload();
  await expect(title).toBeFocused();
  await expect(page.getByRole('link', { name: 'Sign in', exact: true })).toHaveAttribute('href', '/ui');
  await expect(page.getByRole('button', { name: 'Join' })).toHaveCount(0);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`joining, signing in and the account page pass axe on a phone in ${colorScheme} mode`, async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 780 });
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const fits = async () => {
      expect(await violations(page)).toEqual([]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      for (const control of await page.locator('main :is(a, button, input, summary):visible').all()) {
        const box = (await control.boundingBox())!;
        expect(Math.min(box.width, box.height), await control.innerText()).toBeGreaterThanOrEqual(44);
      }
    };
    await openInvite(page, 'Alexandra'.repeat(8), { inviter: 'Featherstonehaugh'.repeat(4), team: 'Harbour'.repeat(8) });
    await page.getByRole('button', { name: 'Join', exact: true }).click();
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
    // The code page, with both of its ways out, then the page for someone with a starting password.
    await signedOut(page);
    await page.route('**/ui/login', (route) => route.fulfill({ json: { two_step_required: true } }));
    await page.goto('about:blank');
    await page.goto(`${url}#sign-in=code`);
    await expect(page.getByRole('button', { name: 'Use a recovery code', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Start over', exact: true })).toBeVisible();
    await fits();
    await page.route('**/ui/session', (route) => route.fulfill({ json: { authenticated: true, role: 'submitter', csrf: 'mock', must_change_password: true } }));
    await page.goto('about:blank');
    await page.goto(url);
    await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
    await fits();
    await mockAISetup(page, { ready: true, repositories: ['fixture'] });
    for (const path of ['**/ui/session', '**/ui/login']) await page.route(path, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), execution_ready: true, repositories: ['fixture'], password_change: 'here' } });
    });
    await page.reload();
    await page.getByLabel('Access token').fill(token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    await page.route('**/ui/api/v1/account/two-step', (route) => route.fulfill({ json: { available: true, enabled: false } }));
    await page.route('**/ui/api/v1/account/sign-in', (route) => route.fulfill({ json: { providers: ['github'], linked: [{ provider: 'github', label: 'alexandra'.repeat(8), linked_at: '2026-12-01T10:00:00Z' }] } }));
    await page.evaluate(() => { window.location.hash = '#account'; });
    await expect(page.getByRole('heading', { name: 'Account', level: 1, exact: true })).toBeVisible();
    await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
    await expect(page.getByRole('button', { name: 'Unlink GitHub', exact: true })).toBeVisible();
    // A long linked name is cut on one line, with the whole name in its title.
    const label = page.locator('.linked-sign-in-label');
    await expect(label).toHaveAttribute('title', 'alexandra'.repeat(8));
    expect(await label.evaluate((element) => element.scrollWidth > element.clientWidth && element.clientHeight < 30)).toBe(true);
    await fits();
    // The password form, open and with a refusal.
    await page.getByRole('button', { name: 'Change password', exact: true }).click();
    await page.getByRole('button', { name: 'Save password', exact: true }).click();
    await expect(errors(page)).toHaveText('Enter your current password.');
    await fits();
  });
}
