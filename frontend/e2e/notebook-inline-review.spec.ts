import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';

// A finished hand-off's result shows inline below the page title. Keep and Discard act on it there, against mocked routes.
const heading = '# Renovation plan\n\n';
const before = 'The kitchen needs new cabinets.';
const after = 'The kitchen needs new cabinets and a new sink.';
const task = 'Add what else the kitchen needs.';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

type Notebook = { content: string; pageReads: number; actions: string[] };

// mockNotebook serves one page whose saved text changes when the result is kept, and one hand-off that finishes at once.
async function mockNotebook(page: Page): Promise<Notebook> {
  const state: Notebook = { content: heading + before, pageReads: 0, actions: [] };
  const info = () => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(state.content), size: Buffer.byteLength(state.content), updated_at: created });
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info()], truncated: false, skipped: [] } });
    if (path === '/house-plan/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '/house-plan/results/hand-job-1') {
      return route.fulfill({ json: { kept: false, pages: [{ path: 'pages/plan.md', title: 'Renovation plan', status: 'changed', regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before, after }] }], truncated: false } });
    }
    const action = path.match(/^\/house-plan\/results\/hand-job-1\/(keep|discard)$/)?.[1];
    if (action && route.request().method() === 'POST') {
      state.actions.push(action);
      if (action === 'keep') state.content = heading + after;
      return route.fulfill({ json: {} });
    }
    if (path === '/house-plan/pages/plan.md' && route.request().method() === 'GET') {
      state.pageReads++;
      return route.fulfill({ json: { page: info(), content: state.content } });
    }
    return route.fallback();
  });
  await page.route('**/ui/api/v1/threads', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({
    json: { id: 'hand-job-1', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } },
  }));
  return state;
}

// handOff opens the page, sends one request and waits for its result to show inline as Before and After text.
async function handOff(page: Page) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Notebooks', exact: true }).click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expectPageValue(page.locator('#page-text'), before);
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByLabel('What should the agent do?').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  const review = page.locator('section.review');
  await expect(review.locator('.review-block').filter({ hasText: 'Before' })).toContainText(before, { timeout: 10_000 });
  await expect(review.locator('.review-after')).toContainText('After');
  await expect(review.locator('.review-after')).toContainText(after);
  return review;
}

test('keeping an inline result shows the updated text on the page', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  const reads = notebook.pageReads;
  await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await review.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Kept. These changes are now in your notebook.');
  await expectPageValue(page.locator('#page-text'), after);
  expect(notebook.actions).toEqual(['keep']);
  expect(notebook.pageReads).toBeGreaterThan(reads);
});

test('keeping an inline result does not replace text typed on the page and not yet saved', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  const typed = before + ' Measure the wall first.';
  await page.locator('#page-text').fill(typed);
  const reads = notebook.pageReads;
  await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await review.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Kept. These changes are now in your notebook.');
  // The page is read again after Keep; the typed draft stays because it is not saved yet.
  await expect.poll(() => notebook.pageReads).toBeGreaterThan(reads);
  await expectPageValue(page.locator('#page-text'), typed);
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
  expect(notebook.actions).toEqual(['keep']);
});

test('discarding an inline result leaves the page text unchanged', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  await review.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await review.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Discarded. These changes are not in your notebook.');
  await expectPageValue(page.locator('#page-text'), before);
  expect(notebook.actions).toEqual(['discard']);
  expect(notebook.content).toBe(heading + before);
});
