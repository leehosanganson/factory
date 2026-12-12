import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// The combine and choose routes are not mocked here. The request goes through the dashboard
// proxy to the real server, so a refusal by the proxy shows as its plain 404 text, while the
// notebook API answers with its JSON error. The notebook does not exist in this fixture, so no
// job is admitted and no model runs.
test('combine and choose reach the notebook API through the dashboard proxy', async ({ page }) => {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('link', { name: 'Tasks and schedules', exact: true })).toBeVisible();

  const session = await page.request.get(`${fixture.url}/ui/session`);
  expect(session.ok()).toBe(true);
  const { csrf } = await session.json() as { csrf: string };

  const base = `${fixture.url}/ui/api/v1/folder/notebooks/house-plan/results/1a2b3c4d`;
  const routes = [
    { action: 'combine', body: {} },
    { action: 'choose', body: { choice: 'mine' } },
  ];
  for (const { action, body } of routes) {
    const response = await page.request.post(`${base}/${action}`, {
      headers: { Origin: fixture.url, 'X-CSRF-Token': csrf, 'Idempotency-Key': `proxy-${action}-check`, 'Content-Type': 'application/json' },
      data: body,
    });
    const text = await response.text();
    expect(response.headers()['content-type'] ?? '', `${action} ${response.status()} body: ${text.slice(0, 200)}`).toContain('application/json');
    const answer = JSON.parse(text) as { error?: { code?: string } };
    expect(answer.error?.code, `${action} error code`).toBeTruthy();
  }
});
