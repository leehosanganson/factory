import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { visitPage } from './navigation.js';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';
import { noteChange, noteReview, receipt } from './note-result.js';

// A finished hand-off's result shows inline below the page title. Confirm acts on it there, against mocked routes.
const heading = '# Renovation plan\n\n';
const before = 'The kitchen needs new cabinets.';
const after = 'The kitchen needs new cabinets and a new sink.';
const task = 'Add what else the kitchen needs.';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

type Notebook = { content: string; pageReads: number; picks: string[] };

// mockNotebook serves one page whose saved text changes when the result is kept, and one hand-off that finishes at once.
async function mockNotebook(page: Page): Promise<Notebook> {
  const state: Notebook = { content: heading + before, pageReads: 0, picks: [] };
  const info = () => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(state.content), size: Buffer.byteLength(state.content), updated_at: created });
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info()], truncated: false, skipped: [] } });
    if (path === '/house-plan/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '/house-plan/results/hand-job-1') {
      return route.fulfill({ json: noteReview([noteChange('Renovation plan', heading + before, heading + after)]) });
    }
    if (path === '/house-plan/results/hand-job-1/decide') {
      const result = receipt(route);
      state.picks.push(...result.decisions.map(({ pick }) => pick));
      if (result.kept) state.content = heading + after;
      return route.fulfill({ json: result });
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

// handOff opens the page, sends one request and waits for its result to show inline with the new words.
async function handOff(page: Page) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expectPageValue(page.locator('#page-text'), before);
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByLabel('Describe the work').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  const review = page.locator('section.review');
  await expect(review.locator('ins')).toContainText('and a new sink', { timeout: 10_000 });
  return review;
}

const confirm = (review: Locator) => review.getByRole('button', { name: 'Confirm', exact: true });

test('keeping an inline result shows the updated text on the page', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  const reads = notebook.pageReads;
  await confirm(review).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Notes saved');
  await expectPageValue(page.locator('#page-text'), after);
  expect(notebook.picks).toEqual(['keep']);
  expect(notebook.pageReads).toBeGreaterThan(reads);
});

test('keeping an inline result does not replace text typed on the page and not yet saved', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  const typed = before + ' Measure the wall first.';
  await page.locator('#page-text').fill(typed);
  const reads = notebook.pageReads;
  await confirm(review).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Notes saved');
  // The page is read again after Confirm; the typed draft stays because it is not saved yet.
  await expect.poll(() => notebook.pageReads).toBeGreaterThan(reads);
  await expectPageValue(page.locator('#page-text'), typed);
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
  expect(notebook.picks).toEqual(['keep']);
});

test('dropping an inline result leaves the page text unchanged', async ({ page }) => {
  const notebook = await mockNotebook(page);
  const review = await handOff(page);
  await review.getByRole('button', { name: 'Drop', exact: true }).click();
  await confirm(review).click();
  await expect(review.locator('[data-message="note"]')).toHaveText('Discarded. These changes are not in your notes.');
  await expectPageValue(page.locator('#page-text'), before);
  expect(notebook.picks).toEqual(['drop']);
  expect(notebook.content).toBe(heading + before);
});
