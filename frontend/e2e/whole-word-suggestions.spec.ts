import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
import { LiveMock } from './live-mock.js';

// An agent changed one word and the end of the file. The suggestions are the ones the server makes of that:
// internal/livepage checks the same example (TestSuggestionsExample).
const example = JSON.parse(readFileSync(fileURLToPath(new URL('../../docs/roadmap/live-editing-fixtures/example-suggestions.json', import.meta.url)), 'utf8')) as
  { base_text: string; result_text: string; suggestions: { from: number; to: number; insert: string }[] };
const title = 'Notes on attention';
const body = example.base_text.replace(`# ${title}\n\n`, '');
const info = { file: 'attention.md', title, hash: createHash('sha256').update(example.base_text).digest('hex'), size: Buffer.byteLength(example.base_text), updated_at: '2026-12-10T09:00:00Z' };

async function openPage(page: Page, mock: LiveMock) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'reading', title: 'Reading' }] } });
    if (path === '/reading/pages') return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
    if (path === '/reading/download') return route.fulfill({ headers: { 'content-type': 'application/zip' }, body: 'PK pages' });
    if (path === '/reading/pages/attention.md') return route.fulfill({ json: { page: info, content: example.base_text } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  await mock.attach(page, 'reading', 'attention.md');
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'Reading', exact: true }).click();
  await page.getByRole('link', { name: title, exact: true }).click();
  await expectPageValue(page.getByLabel('Page text'), body);
}

test('one changed word is one suggestion of whole words, and Page options has the notebook\'s zip', async ({ page }) => {
  const mock = new LiveMock(example.base_text);
  for (const { from, to, insert } of example.suggestions) mock.suggest(from, to, insert);
  await openPage(page, mock);
  const bar = page.getByRole('region', { name: 'Suggestions' });
  await expect(bar).toContainText('1 suggestion from Research agent');
  await expect(page.locator('.live-suggest-chip')).toHaveCount(1);
  await expect(page.locator('.live-suggest-deleted')).toHaveText('basically');
  await expect(page.locator('.live-suggest-insert')).toHaveText('mostly');

  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Download notebook (.zip)', exact: true }).click()]);
  expect(download.suggestedFilename()).toBe('reading.zip');

  await bar.getByRole('button', { name: 'Keep all' }).click();
  await expect(bar).toHaveCount(0);
  // The page has the agent's word and keeps its own end.
  await expectPageValue(page.getByLabel('Page text'), body.replace('basically', 'mostly'));
  expect(mock.text).toBe(example.result_text.trimEnd());
});
