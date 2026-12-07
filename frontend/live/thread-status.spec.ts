import { test, expect } from '@playwright/test';
import { readFileSync } from 'node:fs';

const id = '11111111-1111-4111-8111-111111111111';
const summary = { id, status: 'in_progress', created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:01Z' };

test('operator detail updates list; failed reload retries without a false empty result', async ({ page }) => {
  let failList = false;
  let listReads = 0;
  await page.route('https://localhost/**', async route => {
    const url = new URL(route.request().url());
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (url.pathname === '/ui/setup') return json({ required: false });
    if (url.pathname === '/ui/session') return json({ authenticated: true, role: 'operator', csrf: 'fixture', execution_ready: true });
    if (url.pathname === '/ui/api/v1/threads') {
      listReads++;
      return failList ? json({ message: 'Controlled list failure' }, 503) : json({ threads: [summary] });
    }
    if (url.pathname === `/ui/api/v1/threads/${id}`) return json({ thread: { ...summary, status: 'done', updated_at: '2026-01-01T00:00:02Z' }, jobs: [] });
    if (url.pathname.startsWith('/ui/api/')) return json({ jobs: [], schedules: [], workers: [], sessions: [] });
    const file = url.pathname.endsWith('.js') ? 'dashboard.js' : url.pathname.endsWith('.css') ? 'dashboard.css' : 'index.html';
    return route.fulfill({ contentType: file.endsWith('.js') ? 'text/javascript' : file.endsWith('.css') ? 'text/css' : 'text/html', body: readFileSync(`/run/test-assets/${file}`) });
  });
  await page.clock.install();
  await page.goto('/ui');
  const row = page.locator('.thread-row').filter({ has: page.getByRole('button', { name: id, exact: true }) });
  await expect(row.locator('.status')).toHaveText('in_progress');
  await row.getByRole('button', { name: id, exact: true }).click();
  await expect(page.locator('.thread-result > .status')).toBeVisible();
  await expect(row.locator('.status')).toHaveText('done');
  failList = true;
  await page.reload();
  await expect(page.locator('.thread-list').getByRole('alert')).toHaveText('Controlled list failure');
  await expect(page.getByText('No retained Threads yet.', { exact: true })).toHaveCount(0);
  const readsAfterFailure = listReads;
  failList = false;
  await page.clock.runFor(11_000);
  await expect(row).toBeVisible();
  expect(listReads).toBeGreaterThan(readsAfterFailure);
  await expect(page.locator('.thread-list').getByRole('alert')).toHaveCount(0);
});
