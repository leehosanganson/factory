import { test, expect } from '@playwright/test';
import type { BrowserContext, Page, Response } from '@playwright/test';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';

// Preparation only: select this file alone on a fresh, isolated synthetic stack.
// The operator owns the Controller restart between separate before/after runs.
// Private input/state must never be mounted into the shared screenshot output.
test.use({ trace: 'off', screenshot: 'off', video: 'off' });

const provider = 'unconfigured-uat-persistence';
const model = 'unconfigured-uat-retained-model';
const statePath = '/run/browser-state/uat.json';
const username = 'beta-operator';
type Cookie = Awaited<ReturnType<BrowserContext['cookies']>>[number];
type Handoff = { cookies: Cookie[]; revision: number; provider: string; model: string };
type Settings = { revision: number; provider: string; model: string; status: string; confirmed: boolean; validation: number };
const harnessResponse = (response: Response, method: string) =>
  new URL(response.url()).pathname === '/ui/api/v1/harness' && response.request().method() === method;

async function signInForm(page: Page) {
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  await expect(page.getByLabel('Username', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Password', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Username', { exact: true })).toBeEditable();
  await expect(page.getByLabel('Password', { exact: true })).toBeEditable();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeEnabled();
  await expect(page.getByRole('heading', { name: 'Set up Factory' })).toHaveCount(0);
}

async function blocked(page: Page) {
  const heading = page.getByRole('heading', { name: 'Worker setup required', exact: true });
  await expect(heading).toBeVisible();
  await expect(heading.locator('..')).toContainText('Real work is blocked.');
}

async function exactSettings(page: Page, response: Response, revision: number) {
  expect(response.status()).toBe(200);
  const report = await response.json();
  expect(report.execution_ready).toBe(false);
  expect(report.settings).toMatchObject({ revision, provider, model, status: 'unvalidated', confirmed: false, validation: 0 });
  await expect(page.getByLabel('Provider ID')).toHaveValue(provider);
  await expect(page.getByLabel('Model ID')).toHaveValue(model);
  await expect(page.getByRole('status')).toHaveText('Not validated');
  await expect(page.getByRole('button', { name: 'Confirm readiness', exact: true })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Save configuration', exact: true })).toBeDisabled();
  await expect(page.getByText('Confirmed for new work', { exact: true })).toHaveCount(0);
}

async function safeCapture(page: Page, path: string, blockedOnly = false) {
  // Do not capture setup/login forms, even when their password fields are empty.
  await expect(page.locator('input[type="password"]')).toHaveCount(0);
  if (blockedOnly) {
    await page.getByRole('heading', { name: 'Worker setup required', exact: true }).locator('..').screenshot({ path, timeout: 4_000 });
  } else {
    await expect(page.getByRole('heading', { name: 'Harness settings', exact: true })).toBeVisible();
    await page.screenshot({ path, fullPage: true, timeout: 4_000 });
  }
}

test('UAT retains a saved selection but expires the old operator session', async ({ page, context }) => {
  test.skip(process.env.FACTORY_PERSISTENCE_PHASE === undefined, 'Select a persistence phase explicitly.');
  let operation = 'validate phase and private paths';
  try {
    const phase = process.env.FACTORY_PERSISTENCE_PHASE;
    if (phase !== 'before' && phase !== 'after') throw new Error('invalid phase');
    const evidence = process.env.FACTORY_TEST_EVIDENCE;
    if (!evidence || !isAbsolute(evidence)) throw new Error('absolute evidence path required');
    if (evidence.startsWith('/run/browser-state') || evidence.startsWith('/run/browser-input')) throw new Error('private evidence overlap');
    // Exclusive creation prevents a repeat invocation from overwriting evidence.
    const captures = join(evidence, `uat-persistence-${phase}`);
    mkdirSync(captures, { mode: 0o700 });
    const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8')) as { setup: string; password: string };
    if (typeof input.setup !== 'string' || !input.setup || typeof input.password !== 'string' || input.password.length < 16) throw new Error('invalid private input');
    await page.setViewportSize({ width: 1440, height: 900 });
    let revision: number;

    if (phase === 'before') {
      operation = 'open fresh setup';
      await page.goto('/ui');
      await expect(page.getByRole('heading', { name: 'Set up Factory', exact: true })).toBeVisible();
      operation = 'create synthetic account visibly';
      await page.getByLabel('Setup token').fill(input.setup);
      await page.getByLabel('Username', { exact: true }).fill(username);
      await page.getByLabel('Password (at least 16 characters)').fill(input.password);
      await page.getByRole('button', { name: 'Create account', exact: true }).click();
      await signInForm(page);
    } else {
      operation = 'restore private old session before navigation';
      const retained = JSON.parse(readFileSync(statePath, 'utf8')) as Handoff;
      expect(retained.provider).toBe(provider);
      expect(retained.model).toBe(model);
      expect(Number.isSafeInteger(retained.revision) && retained.revision > 0).toBe(true);
      expect(Array.isArray(retained.cookies) && retained.cookies.length === 1).toBe(true);
      // Assert metadata only. Never compare or print cookie values in assertions.
      const old = retained.cookies[0];
      expect(old.name).toBe('factory_operator_session');
      expect(old.domain).toBe('localhost');
      expect(old.path).toBe('/');
      expect(old.secure && old.httpOnly && old.sameSite === 'Strict').toBe(true);
      expect(old.expires > Date.now() / 1000).toBe(true);
      await context.clearCookies();
      await context.addCookies(retained.cookies);
      revision = retained.revision;
      operation = 'observe expired old session and retained password account';
      const sessionResponse = page.waitForResponse(response => new URL(response.url()).pathname === '/ui/session' && response.request().method() === 'GET', { timeout: 8_000 });
      await page.goto('/ui');
      const response = await sessionResponse;
      expect(response.status()).toBe(200);
      const session = await response.json();
      expect(session.authenticated).toBe(false);
      expect(session.password_login).toBe(true);
      expect(session.execution_ready).toBe(false);
      expect(Object.hasOwn(session, 'csrf')).toBe(false);
      expect(Object.hasOwn(session, 'role')).toBe(false);
      await signInForm(page);
    }

    operation = 'sign in visibly and observe blocked work';
    await page.getByLabel('Username', { exact: true }).fill(username);
    await page.getByLabel('Password', { exact: true }).fill(input.password);
    const loginResponse = page.waitForResponse(response => new URL(response.url()).pathname === '/ui/login' && response.request().method() === 'POST', { timeout: 8_000 });
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    const login = await loginResponse;
    expect(login.status()).toBe(200);
    const session = await login.json();
    expect(session.authenticated).toBe(true);
    expect(session.password_login).toBe(true);
    expect(session.execution_ready).toBe(false);
    expect(session.role).toBe('operator');
    expect(typeof session.csrf === 'string' && session.csrf.length > 0).toBe(true);
    await blocked(page);
    await expect(page.locator('input[type="password"]')).toHaveCount(0);

    operation = 'open saved configuration through visible navigation';
    const initialResponse = page.waitForResponse(response => harnessResponse(response, 'GET'), { timeout: 8_000 });
    await page.getByRole('link', { name: 'Harness settings', exact: true }).click();
    const initial = await initialResponse;
    expect(initial.status()).toBe(200);
    if (phase === 'before') {
      const initialReport = await initial.json();
      expect(initialReport.settings.revision).toBe(0);
      expect(initialReport.execution_ready).toBe(false);
      operation = 'save distinctive unconfigured selection visibly';
      await page.getByLabel('Provider ID').fill(provider);
      await page.getByLabel('Model ID').fill(model);
      const savedResponse = page.waitForResponse(response => harnessResponse(response, 'POST') && response.request().postDataJSON()?.action === 'save', { timeout: 8_000 });
      await page.getByRole('button', { name: 'Save configuration', exact: true }).click();
      const saved = await savedResponse;
      expect(saved.status()).toBe(200);
      const settings = await saved.json() as Settings;
      expect(settings).toMatchObject({ provider, model, status: 'unvalidated', confirmed: false, validation: 0 });
      expect(Number.isSafeInteger(settings.revision) && settings.revision > 0).toBe(true);
      revision = settings.revision;
      operation = 'reload and compare actual saved revision';
      const reloadResponse = page.waitForResponse(response => harnessResponse(response, 'GET'), { timeout: 8_000 });
      await page.reload();
      await exactSettings(page, await reloadResponse, revision);
      operation = 'retain only synthetic cookie and saved selection privately';
      const cookies = (await context.cookies('https://localhost')).filter(cookie => cookie.name === 'factory_operator_session');
      expect(cookies.length).toBe(1);
      mkdirSync('/run/browser-state', { recursive: true, mode: 0o700 });
      writeFileSync(statePath, JSON.stringify({ cookies, revision, provider, model } satisfies Handoff), { mode: 0o600, flag: 'wx' });
    } else {
      operation = 'compare persisted settings with pre-restart save';
      await exactSettings(page, initial, revision!);
    }

    // These are interaction checks and private captures, not a visual approval.
    for (const viewport of [
      { name: 'desktop-1440x900', width: 1440, height: 900 },
      { name: 'intermediate-1024x768', width: 1024, height: 768 },
      { name: 'mobile-390x844', width: 390, height: 844 },
    ]) {
      operation = `inspect settings and blocked screen at ${viewport.name}`;
      await page.setViewportSize({ width: viewport.width, height: viewport.height });
      await expect(page.getByLabel('Provider ID')).toHaveValue(provider);
      await expect(page.getByLabel('Model ID')).toHaveValue(model);
      await safeCapture(page, join(captures, `${phase}-${viewport.name}-settings.png`));
      await page.getByRole('link', { name: 'Back to dashboard', exact: true }).click();
      await blocked(page);
      await safeCapture(page, join(captures, `${phase}-${viewport.name}-blocked.png`), true);
      const settingsResponse = page.waitForResponse(response => harnessResponse(response, 'GET'), { timeout: 8_000 });
      await page.getByRole('link', { name: 'Harness settings', exact: true }).click();
      await exactSettings(page, await settingsResponse, revision!);
    }

    operation = 'check keyboard focus and reduced motion';
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    expect(await page.evaluate(() => matchMedia('(prefers-reduced-motion: reduce)').matches)).toBe(true);
    await page.getByLabel('Provider ID').click();
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Model ID')).toBeFocused();
    expect(await page.getByLabel('Model ID').evaluate(element => {
      const style = getComputedStyle(element);
      return style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0;
    })).toBe(true);
    await safeCapture(page, join(captures, `${phase}-desktop-1440x900-keyboard-reduced-motion.png`));

    operation = 'check 200 percent layout zoom with keyboard';
    // CSS layout zoom is explicit and verifiable, not native browser-chrome zoom.
    await page.evaluate(() => { document.documentElement.style.zoom = '2'; });
    expect(await page.evaluate(() => Number(getComputedStyle(document.documentElement).zoom))).toBe(2);
    await page.getByLabel('Provider ID').click();
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Model ID')).toBeFocused();
    await expect(page.getByLabel('Model ID')).toHaveValue(model);
    await safeCapture(page, join(captures, `${phase}-desktop-1440x900-layout-zoom-200.png`));
    await page.evaluate(() => { document.documentElement.style.zoom = ''; });
  } catch {
    // Drop original errors and Playwright call logs: they can include filled secrets.
    throw new Error(`Persistence UAT failed at operation: ${operation}`);
  }
});
