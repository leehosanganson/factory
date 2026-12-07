import { test, expect } from '@playwright/test';
import { readFileSync } from 'node:fs';

// Requires fresh synthetic state, absent or malformed local credentials, and isolated networking.
test('fresh setup blocks admission after an actual failed Worker check', async ({ page, context }) => {
  let operation = 'read synthetic browser input';
  try {
    const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8')) as { setup: string; password: string };
    operation = 'open first-run setup';
    await page.goto('/ui');
    await expect(page.getByRole('heading', { name: 'Set up Factory' })).toBeVisible();
    operation = 'create first account';
    await page.getByLabel('Setup token').fill(input.setup);
    await page.getByLabel('Username', { exact: true }).fill('beta-operator');
    await page.getByLabel('Password (at least 16 characters)').fill(input.password);
    await page.getByRole('button', { name: 'Create account' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
    operation = 'reject wrong password';
    await page.getByLabel('Username', { exact: true }).fill('beta-operator');
    await page.getByLabel('Password', { exact: true }).fill('wrong password');
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect(page.getByRole('alert')).toContainText('Username or password was not accepted.');
    expect((await (await context.request.get('/ui/session')).json()).authenticated).toBe(false);
    operation = 'authenticate and show blocked readiness';
    await page.getByLabel('Password', { exact: true }).fill(input.password);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Worker setup required' })).toBeVisible();
    const session = await (await context.request.get('/ui/session')).json();
    expect(session.authenticated).toBe(true);
    expect(session.execution_ready).toBe(false);
    operation = 'save settings';
    await page.getByRole('link', { name: 'Harness settings' }).click();
    await page.getByLabel('Provider ID').fill('unconfigured');
    await page.getByLabel('Model ID').fill('unconfigured');
    const savedResponse = page.waitForResponse(response => response.url().endsWith('/ui/api/v1/harness') && response.request().method() === 'POST' && response.request().postDataJSON()?.action === 'save');
    await page.getByRole('button', { name: 'Save configuration' }).click();
    const saved = await (await savedResponse).json();
    operation = 'validate exact saved settings with online Worker';
    const checkedResponse = page.waitForResponse(response => response.url().endsWith('/ui/api/v1/harness') && response.request().method() === 'POST' && response.request().postDataJSON()?.action === 'validate');
    await page.getByRole('button', { name: 'Check readiness', exact: true }).click();
    const checked = await (await checkedResponse).json();
    expect(checked.revision).toBe(saved.revision);
    expect(checked.validation).toBeGreaterThan(0);
    await expect.poll(async () => {
      const report = await (await context.request.get('/ui/api/v1/harness')).json();
      return report.worker_online && report.settings.revision === checked.revision && report.settings.validation === checked.validation && report.settings.status === 'failed' && !report.settings.confirmed && !report.execution_ready;
    }, { timeout: 15_000 }).toBe(true);
    operation = 'reject one valid authenticated admission';
    const beforeResponse = await context.request.get('/ui/api/v1/jobs');
    expect(beforeResponse.status()).toBe(200);
    const before = await beforeResponse.json();
    operation = 'require empty initial Jobs';
    expect(before.jobs || []).toEqual([]);
    for (const repository of ['local', 'negative-control-unknown-repository']) {
    operation = `reject readiness-blocked admission for ${repository}`;
    const rejection = await context.request.post('/ui/api/v1/jobs', {
      headers: { 'X-CSRF-Token': session.csrf, 'Idempotency-Key': crypto.randomUUID(), Origin: 'https://localhost' },
      data: { repository, task: 'Change label.txt from draft to ready.' },
    });
    expect(rejection.status()).toBe(503);
    expect((await rejection.json()).error.code).toBe('execution_not_ready');
    const afterResponse = await context.request.get('/ui/api/v1/jobs');
    expect(afterResponse.status()).toBe(200);
    const after = await afterResponse.json();
    expect(Array.isArray(after.jobs)).toBe(true);
    expect(after).toEqual(before);
    }
    operation = 'return to blocked dashboard';
    await page.goto('/ui');
    operation = 'verify visible blocked-readiness warning';
    await expect(page.getByRole('heading', { name: 'Worker setup required' })).toBeVisible();
  } catch {
    // Never retain Playwright fill call logs, response bodies or credential values.
    throw new Error(`Live setup failed at operation: ${operation}`);
  }
});
