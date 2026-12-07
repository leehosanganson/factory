import { test, expect } from '@playwright/test';
import type { BrowserContext, Page } from '@playwright/test';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { isAbsolute, join, resolve } from 'node:path';

const phase = process.env.FACTORY_PERSISTENCE_PHASE;
const privateStatePath = '/run/browser-state/qa.json';
const provider = 'qa-persistence-unconfigured';
const model = 'qa-persistence-model-no-provider';
type Settings = { revision: number; provider: string; model: string; status: string; confirmed: boolean; validation: number };
type Handoff = {
  storage: Awaited<ReturnType<BrowserContext['storageState']>>;
  settings: Settings;
  csrf: string;
};

// The operator restarts only the owned Controller between separate invocations.
// This file never checks readiness, confirms it, or controls the runtime.
test.use({
  viewport: { width: 1440, height: 900 },
  trace: 'off', screenshot: 'off', video: 'off',
  actionTimeout: 10_000, navigationTimeout: 10_000,
});

test('QA settings persist while the old operator session expires', async ({ page, context }) => {
  test.setTimeout(60_000);
  test.skip(phase === undefined, 'Select a persistence phase explicitly.');
  let operation = 'validate phase and private input';
  try {
    if (phase !== 'before' && phase !== 'after') throw new Error('Invalid phase');
    const evidenceRoot = process.env.FACTORY_TEST_EVIDENCE;
    if (!evidenceRoot || !isAbsolute(evidenceRoot)) throw new Error('Evidence path required');
    const evidence = join(resolve(evidenceRoot), `qa-persistence-${phase}`);
    // Handoff storage must use a separate private mount, never the evidence mount.
    if (resolve(evidenceRoot) === '/run/browser-state' ||
        resolve(evidenceRoot).startsWith('/run/browser-state/') ||
        privateStatePath.startsWith(`${resolve(evidenceRoot)}/`)) throw new Error('Mounts overlap');
    mkdirSync(evidence, { recursive: true, mode: 0o700 });
    const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8')) as { setup: string; password: string };
    if (typeof input.setup !== 'string' || !input.setup || typeof input.password !== 'string' || input.password.length < 16) {
      throw new Error('Invalid synthetic input');
    }

    async function emptyJobs() {
      const response = await context.request.get('/ui/api/v1/jobs?limit=100', { timeout: 10_000 });
      expect(response.status()).toBe(200);
      const body = await response.json();
      expect(Array.isArray(body.jobs)).toBe(true);
      expect(body.jobs).toHaveLength(0);
      expect(body.has_more === true).toBe(false);
      return body;
    }
    async function session() {
      const response = await context.request.get('/ui/session', { timeout: 10_000 });
      expect(response.status()).toBe(200);
      return response.json();
    }
    async function signIn() {
      await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
      await page.getByLabel('Username', { exact: true }).fill('beta-operator');
      await page.getByLabel('Password', { exact: true }).fill(input.password);
      await page.getByRole('button', { name: 'Sign in', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Worker setup required' })).toBeVisible();
      const current = await session();
      expect(current.authenticated).toBe(true);
      expect(current.password_login).toBe(true);
      expect(current.execution_ready).toBe(false);
      expect(current.role).toBe('operator');
      expect(typeof current.csrf).toBe('string');
      expect(current.csrf.length).toBeGreaterThan(0);
      return current;
    }
    async function settingsMatch(saved: Settings) {
      await expect(page.getByRole('heading', { name: 'Harness settings', exact: true })).toBeVisible();
      await expect(page.getByLabel('Provider ID')).toHaveValue(saved.provider);
      await expect(page.getByLabel('Model ID')).toHaveValue(saved.model);
      await expect(page.getByText('Not validated', { exact: true })).toBeVisible();
      const response = await context.request.get('/ui/api/v1/harness', { timeout: 10_000 });
      expect(response.status()).toBe(200);
      const report = await response.json();
      expect(report.execution_ready).toBe(false);
      expect(report.settings.revision).toBe(saved.revision);
      expect(report.settings.provider).toBe(saved.provider);
      expect(report.settings.model).toBe(saved.model);
      expect(report.settings.status).toBe('unvalidated');
      expect(report.settings.confirmed).toBe(false);
      expect(report.settings.validation).toBe(saved.validation);
    }
    async function captureSafeStates() {
      await safeCapture(page, evidence, 'settings');
      await page.getByRole('link', { name: 'Back to dashboard', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Worker setup required' })).toBeVisible();
      await expect(page.getByText('No jobs yet. Submit a task to create the first job.', { exact: true })).toBeVisible();
      for (const name of ['Queue job', 'Create Thread']) {
        const button = page.getByRole('button', { name, exact: true });
        await expect(button).toBeDisabled();
        await expect(button).toHaveClass('setup-blocked');
        await expect(button).toHaveAccessibleDescription(/Submission is unavailable/);
      }
      await expect(page.getByRole('link', { name: 'Open Harness settings' })).toHaveCount(2);
      await safeCapture(page, evidence, 'blocked-dashboard');
    }

    if (phase === 'before') {
      operation = 'open fresh setup';
      await page.goto('/ui');
      await expect(page.getByRole('heading', { name: 'Set up Factory' })).toBeVisible();
      operation = 'create synthetic account';
      await page.getByLabel('Setup token').fill(input.setup);
      await page.getByLabel('Username', { exact: true }).fill('beta-operator');
      await page.getByLabel('Password (at least 16 characters)').fill(input.password);
      await page.getByRole('button', { name: 'Create account', exact: true }).click();
      operation = 'sign in before restart';
      const current = await signIn();
      operation = 'require empty initial jobs';
      await emptyJobs();
      operation = 'save unconfigured selection visibly';
      await page.getByRole('link', { name: 'Harness settings', exact: true }).click();
      await page.getByLabel('Provider ID').fill(provider);
      await page.getByLabel('Model ID').fill(model);
      const [response] = await Promise.all([
        page.waitForResponse(response => new URL(response.url()).pathname === '/ui/api/v1/harness' &&
          response.request().method() === 'POST' && response.request().postDataJSON()?.action === 'save', { timeout: 10_000 }),
        page.getByRole('button', { name: 'Save configuration', exact: true }).click(),
      ]);
      expect(response.status()).toBe(200);
      const saved = await response.json() as Settings;
      expect(Number.isSafeInteger(saved.revision) && saved.revision > 0).toBe(true);
      expect(saved.provider).toBe(provider);
      expect(saved.model).toBe(model);
      expect(saved.status).toBe('unvalidated');
      expect(saved.confirmed).toBe(false);
      operation = 'reload exact saved settings';
      await page.reload();
      await settingsMatch(saved);
      await emptyJobs();
      operation = 'capture credential-free before states';
      await captureSafeStates();
      operation = 'write private old-session handoff';
      const storage = await context.storageState();
      expect(storage.cookies.some(cookie => cookie.name === 'factory_operator_session' && cookie.value.length > 0)).toBe(true);
      // Exclusive creation prevents silently reusing another run's private state.
      writeFileSync(privateStatePath, JSON.stringify({ storage, settings: saved, csrf: current.csrf } satisfies Handoff), { mode: 0o600, flag: 'wx' });
    } else {
      operation = 'restore old synthetic state before navigation';
      const old = JSON.parse(readFileSync(privateStatePath, 'utf8')) as Handoff;
      expect(old.settings.provider).toBe(provider);
      expect(old.settings.model).toBe(model);
      expect(old.storage.cookies.some(cookie => cookie.name === 'factory_operator_session' && cookie.value.length > 0)).toBe(true);
      await context.clearCookies();
      await context.addCookies(old.storage.cookies);
      await context.addInitScript(origins => {
        const stored = origins.find(entry => entry.origin === window.location.origin);
        for (const item of stored?.localStorage || []) window.localStorage.setItem(item.name, item.value);
      }, old.storage.origins);
      operation = 'navigate with expired cookie and verify unauthenticated session';
      await page.goto('/ui');
      const expired = await session();
      expect(expired.authenticated).toBe(false);
      expect(expired.password_login).toBe(true);
      expect(expired.execution_ready).toBe(false);
      expect(Object.hasOwn(expired, 'csrf')).toBe(false);
      expect(Object.hasOwn(expired, 'role')).toBe(false);
      await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
      expect((await context.request.get('/ui/api/v1/jobs?limit=100', { timeout: 10_000 })).status()).toBe(401);
      operation = 'sign in visibly with fresh session';
      const fresh = await signIn();
      expect(fresh.csrf === old.csrf).toBe(false);
      operation = 'require empty jobs after restart';
      const before = await emptyJobs();
      operation = 'verify persisted exact settings after restart';
      await page.getByRole('link', { name: 'Harness settings', exact: true }).click();
      await settingsMatch(old.settings);
      operation = 'capture credential-free after states';
      await captureSafeStates();
      operation = 'reject one valid admission with fresh csrf';
      const rejection = await context.request.post('/ui/api/v1/jobs', {
        timeout: 10_000,
        headers: { 'X-CSRF-Token': fresh.csrf, 'Idempotency-Key': crypto.randomUUID(), Origin: 'https://localhost' },
        data: { repository: 'local', task: 'Change label.txt from draft to ready.' },
      });
      expect(rejection.status()).toBe(503);
      expect((await rejection.json()).error.code).toBe('execution_not_ready');
      operation = 'require unchanged empty jobs after rejection';
      expect(await emptyJobs()).toEqual(before);
      expect((await session()).execution_ready).toBe(false);
    }
  } catch {
    // Do not expose credentials, cookies, raw responses or Playwright fill logs.
    throw new Error(`Persistence QA failed at operation: ${operation}`);
  }
});

async function safeCapture(page: Page, directory: string, state: string) {
  // Only authenticated settings and blocked dashboard states are eligible.
  await expect(page.locator('input[type="password"], input[name="token"], input[name="password"]')).toHaveCount(0);
  for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    await page.screenshot({ path: join(directory, `${state}-${viewport.width}x${viewport.height}.png`), fullPage: true, timeout: 10_000 });
  }
  await page.setViewportSize({ width: 1440, height: 900 });
}
