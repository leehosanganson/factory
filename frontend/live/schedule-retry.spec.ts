import { test, expect } from '@playwright/test';
import { readFileSync } from 'node:fs';

test.use({ trace: 'off', screenshot: 'off', video: 'off', actionTimeout: 10_000 });

test('lost schedule response retries the same committed creation', async ({ page, context }) => {
  test.setTimeout(80_000);
  const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8'));
  await page.goto('/ui');
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  await page.getByLabel('Username', { exact: true }).fill('test-operator');
  await page.getByLabel('Password', { exact: true }).fill(input.password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Create schedule', exact: true })).toBeVisible();
  const session = await context.request.get('/ui/session');
  expect(session.status()).toBe(200);
  expect((await session.json()).execution_ready).toBe(true);

  let firstID = '';
  const keys: string[] = [];
  await page.route('**/ui/api/v1/schedules', async route => {
    if (route.request().method() !== 'POST') return route.continue();
    keys.push(route.request().headers()['idempotency-key']);
    // Commit on the real server before hiding only the first response.
    const response = await route.fetch({ maxRetries: 0 });
    expect(response.status(), 'schedule creation must reach the Controller').toBe(keys.length === 1 ? 201 : 200);
    const result = await response.json();
    if (keys.length === 1) {
      firstID = result.schedule.id;
      expect(result.replayed).not.toBe(true);
      await route.abort('failed');
    } else {
      expect(keys).toHaveLength(2);
      expect(keys[1]).toBe(keys[0]);
      expect(result.schedule.id).toBe(firstID);
      expect(result.replayed).toBe(true);
      await route.fulfill({ response });
    }
  });
  const future = new Date(Date.now() + 30 * 24 * 60 * 60 * 1000);
  await page.locator('#schedule-cron').fill(`0 0 ${future.getUTCDate()} ${future.getUTCMonth() + 1} *`);
  await page.locator('#schedule-repository').fill('local');
  await page.locator('#schedule-task').fill('Synthetic retry test; do not execute.');
  await page.getByRole('button', { name: 'Create schedule', exact: true }).click();
  await expect.poll(() => firstID).not.toBe('');
  await expect(page.getByRole('button', { name: 'Create schedule', exact: true })).toBeEnabled();
  await page.getByRole('button', { name: 'Create schedule', exact: true }).click();
  await expect(page.getByText(`Schedule ${firstID} was already created.`, { exact: true })).toBeVisible();
  expect(keys).toHaveLength(2);
  expect(keys[0]).toBeTruthy();
  await page.reload();
  await expect(page.locator('.schedule-row')).toHaveCount(1);
  await expect(page.locator('.schedule-row h3')).toHaveText(firstID);
  const list = await context.request.get('/ui/api/v1/schedules');
  expect(list.status()).toBe(200);
  expect((await list.json()).schedules.map((s: { id: string }) => s.id)).toEqual([firstID]);
  const finalSession = await context.request.get('/ui/session');
  expect(finalSession.status()).toBe(200);
  expect((await finalSession.json()).execution_ready).toBe(true);
  page.once('dialog', dialog => dialog.accept());
  await page.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(page.locator('.schedule-heading > .status')).toHaveText('removed');
  console.log('PASS committed response loss, same-key replay, one retained schedule, schedule removed');
});
