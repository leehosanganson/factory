import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The combine and choose routes are not mocked here. The request goes through the dashboard
// proxy to the real server, so a refusal by the proxy shows as its plain 404 text, while the
// notebook API answers with its JSON error. The notebook does not exist in this fixture, so no
// job is admitted and no model runs.
test('combine and choose reach the notebook API through the dashboard proxy', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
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

// The live page routes go through the same proxy. This fixture has no Worker, so the notebook API answers each one with
// its JSON error; a proxy refusal would be its plain 404 text instead. The stream's declared query passes; an
// undeclared one is refused by the proxy.
test('live page routes and the stream query reach the notebook API through the dashboard proxy', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('link', { name: 'Tasks and schedules', exact: true })).toBeVisible();

  const live = `${fixture.url}/ui/api/v1/folder/notebooks/house-plan/pages/notes.md/live`;
  for (const url of [live, `${live}/events?client_id=c-1&epoch=e1&from_seq=0`]) {
    const response = await page.request.get(url);
    const text = await response.text();
    expect(response.headers()['content-type'] ?? '', `${url} ${response.status()} body: ${text.slice(0, 200)}`).toContain('application/json');
    expect((JSON.parse(text) as { error?: { code?: string } }).error?.code, `${url} error code`).toBeTruthy();
  }

  const refused = await page.request.get(`${live}/events?client_id=c-1&other=1`);
  expect(refused.status()).toBe(404);
  expect(refused.headers()['content-type'] ?? '').not.toContain('application/json');
});

// Asking an agent from a live page goes through the same proxy. The fixture's notebook API answers with its JSON error
// (this fixture has no Worker or notebook), where a proxy refusal would be its plain 404 text. No job is started.
test('a delegation request reaches the notebook API through the dashboard proxy', async ({ page }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;

  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('link', { name: 'Tasks and schedules', exact: true })).toBeVisible();

  const session = await page.request.get(`${fixture.url}/ui/session`);
  const { csrf } = await session.json() as { csrf: string };
  const response = await page.request.post(`${fixture.url}/ui/api/v1/folder/notebooks/house-plan/delegations`, {
    headers: { Origin: fixture.url, 'X-CSRF-Token': csrf, 'Idempotency-Key': 'proxy-delegation-check', 'Content-Type': 'application/json' },
    data: { page: 'notes.md', target: { kind: 'section', heading_path: ['Notes'] }, agent: 'automatic', instruction: 'Tidy this section.', result: 'suggestions' },
  });
  const text = await response.text();
  expect(response.headers()['content-type'] ?? '', `${response.status()} body: ${text.slice(0, 200)}`).toContain('application/json');
  expect((JSON.parse(text) as { error?: { code?: string } }).error?.code, 'delegation error code').toBeTruthy();
});
