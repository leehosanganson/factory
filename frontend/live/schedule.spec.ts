import { test, expect } from '@playwright/test';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';

// The host owns Docker; this test can request only the two fixed stop phases.
test('schedule pause, resume and bounded Worker recovery', async ({ page, context }) => {
  test.setTimeout(560_000);
  test.skip(process.env.FACTORY_TEST_LIVE_AUTHORIZATION !== 'approved', 'Requires live authorization');
  const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8'));
  const evidence: Record<string, unknown> = {};
  const get = async (path: string) => {
    const response = await context.request.get(`/ui/api/v1/${path}`);
    expect(response.status()).toBe(200);
    return response.json();
  };
  const jobs = async () => (await get('jobs?limit=100')).jobs || [];
  async function stopPhase(phase: 'idle' | 'interrupt') {
    writeFileSync(`/run/browser-state/${phase}`, '', { mode: 0o600 });
    await expect.poll(() => existsSync(`/run/browser-state/${phase}-stopped`), { timeout: 40_000 }).toBe(true);
    const response = await context.request.get('/ui/session');
    expect((await response.json()).execution_ready).toBe(false);
    writeFileSync(`/run/browser-state/${phase}-observed`, '', { mode: 0o600 });
    await expect.poll(() => existsSync(`/run/browser-state/${phase}-restored`), { timeout: 70_000 }).toBe(true);
    await expect.poll(async () => (await get('harness')).worker_online, { timeout: 45_000 }).toBe(true);
    expect((await (await context.request.get('/ui/session')).json()).execution_ready).toBe(false);
    if (phase === 'idle') {
      await page.goto('/ui#harness');
      await page.getByRole('button', { name: 'Check readiness', exact: true }).click();
      const confirm = page.getByRole('button', { name: 'Confirm readiness', exact: true });
      await expect(confirm).toBeEnabled({ timeout: 60_000 });
      await confirm.click();
      await expect.poll(async () => (await (await context.request.get('/ui/session')).json()).execution_ready, { timeout: 15_000 }).toBe(true);
      await page.goto('/ui#dashboard');
    }
  }
  try {
    await page.goto('/ui');
    await page.getByLabel('Username', { exact: true }).fill('test-operator');
    await page.getByLabel('Password', { exact: true }).fill(input.password);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await page.getByLabel('Cron (UTC)').fill('* * * * *');
    await page.getByLabel('Repository alias').last().fill('local');
    await page.locator('#schedule-task').fill('Change label.txt to exactly ready followed by a newline. Change no other files. Do not access network or publish anything.');
    await page.getByRole('button', { name: 'Create schedule', exact: true }).click();
    const row = page.locator('.schedule-row');
    await expect(row).toHaveCount(1);
    evidence.schedule = (await row.locator('h3').textContent())?.trim();
    await expect.poll(async () => (await jobs()).filter((j: { status: string }) => j.status === 'succeeded').length, { timeout: 180_000 }).toBe(1);
    const first = (await jobs()).find((j: { status: string }) => j.status === 'succeeded');
    evidence.firstJob = first.id;
    writeFileSync('/run/browser-state/first-job', first.id, { mode: 0o600 });
    await row.getByRole('button', { name: 'Pause', exact: true }).click();
    await expect(row.locator('.schedule-heading > .status')).toHaveText('paused');
    const before = (await jobs()).length;
    expect(before).toBe(1);
    evidence.pausedAt = new Date().toISOString();
    await page.waitForTimeout(65_000);
    expect((await jobs()).length).toBe(before);
    evidence.pauseCheckedAt = new Date().toISOString();
    await stopPhase('idle');
    await row.getByRole('button', { name: 'Resume', exact: true }).click();
    await expect(row.locator('.schedule-heading > .status')).toHaveText('active');
    let interrupted = '';
    await expect.poll(async () => {
      interrupted = (await jobs()).find((j: { status: string }) => j.status === 'running')?.id || '';
      return Boolean(interrupted);
    }, { timeout: 90_000, intervals: [100, 250, 500] }).toBe(true);
    evidence.interruptedJob = interrupted;
    writeFileSync('/run/browser-state/interrupted-job', interrupted, { mode: 0o600 });
    await stopPhase('interrupt');
    await row.getByRole('button', { name: 'Pause', exact: true }).click();
    await expect(row.locator('.schedule-heading > .status')).toHaveText('paused');
    await page.waitForTimeout(70_000);
    const interruptedResult = await get(`jobs/${interrupted}`);
    evidence.interruptedStatus = interruptedResult.status;
    evidence.recoveryState = interruptedResult.recovery_state;
    // Investigation is required, not automatic replay or a claimed recovery completion.
    expect(interruptedResult.status).toBe('running');
    expect(interruptedResult.recovery_state).toBe('needs_operator');
    page.once('dialog', dialog => dialog.accept());
    await row.getByRole('button', { name: 'Remove', exact: true }).click();
    await expect(row.locator('.schedule-heading > .status')).toHaveText('removed');
    evidence.finishedAt = new Date().toISOString();
    await page.screenshot({ path: '/evidence/schedule-removed.png', fullPage: true });
  } finally {
    writeFileSync('/evidence/schedule-result.json', JSON.stringify(evidence, null, 2), { mode: 0o600 });
  }
});
