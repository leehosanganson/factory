import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';

// The several-questions hand-off on a notebook page, against mocked routes. The helpers follow notebook-handoff.spec.ts.
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const shotDir = resolve(process.cwd(), '..', '.local', 'several-questions-shots');
const intro = 'Answer each of these questions about this notebook. Add one section to the notebook for each question, in the same order. Each section has a heading that repeats the question, a Markdown table with one row per fact and a source link for each fact, a one-line answer, and a line saying what you could not check.';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

async function serveFolder(route: Route) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
  return route.fulfill({ json: { page: pageInfo(), content: pageText } });
}

type Posted = { body: { repository: string; task: string }; key: string };

async function mockJobs(page: Page, posted: Posted[]) {
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] ?? '' });
    return route.fulfill({ status: 201, json: { thread: { id: 'hand-thread-1' }, job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task: posted.at(-1)?.body.task ?? '' } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({
    json: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task: '' } },
  }));
}

async function openPage(page: Page) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

async function openHandOff(page: Page) {
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true, level: 2 })).toBeVisible();
}

function form(page: Page) {
  return page.getByRole('form', { name: 'Assign to an agent', exact: true });
}

async function openSeveral(page: Page) {
  await openPage(page);
  await openHandOff(page);
  await page.getByRole('button', { name: 'Request options', exact: true }).click();
  await form(page).getByRole('button', { name: 'Ask several questions', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Several questions', exact: true, level: 3 })).toBeVisible();
}

function composed(questions: string[]) {
  return `${intro}\n\nQuestions:\n${questions.map((question, index) => `${index + 1}. ${question}`).join('\n')}`;
}

test('Use these questions writes a numbered instruction into the box, skips empty questions, and focuses the box', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('  Who is the builder?  ');
  await page.getByRole('button', { name: 'Add a question', exact: true }).click();
  await page.getByLabel('Question 3', { exact: true }).fill('What does the permit cost?');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  const box = form(page).getByLabel('What should the agent do?');
  await expect(box).toHaveValue(composed(['Who is the builder?', 'What does the permit cost?']));
  await expect(box).toBeFocused();
  await expect(page.getByRole('heading', { name: 'Several questions', exact: true, level: 3 })).toHaveCount(0);
  expect(posted).toHaveLength(0);
});

test('the list adds questions up to 8, removes them, and stops at the cap', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  const add = page.getByRole('button', { name: 'Add a question', exact: true });
  await expect(page.getByLabel('Question 1', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Question 2', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Question 3', { exact: true })).toHaveCount(0);
  for (let count = 3; count <= 8; count++) await add.click();
  await expect(page.getByLabel('Question 8', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Question 9', { exact: true })).toHaveCount(0);
  await expect(add).toBeDisabled();
  await expect(add).toHaveAccessibleDescription('Up to 8 questions.');
  await page.getByRole('button', { name: 'Remove question 8', exact: true }).click();
  await expect(page.getByLabel('Question 8', { exact: true })).toHaveCount(0);
  await expect(add).toBeEnabled();
  await expect(add).not.toHaveAccessibleDescription('Up to 8 questions.');
});

test('a question list with fewer than 2 filled-in questions says so with an alert, and sends nothing', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder?');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Fill in at least 2 questions to ask several at once.');
  await expect(form(page).getByLabel('What should the agent do?')).toHaveValue('');
  expect(posted).toHaveLength(0);
});

test('Use these questions does not overwrite text typed into the box while the list is open', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder?');
  await page.getByLabel('Question 2', { exact: true }).fill('What does the permit cost?');
  const box = form(page).getByLabel('What should the agent do?');
  await box.fill('A note I typed.');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Clear the box first to use these questions.');
  await expect(box).toHaveValue('A note I typed.');
});

test('focus moves to a new field on Add, and to the question that takes a removed place on Remove', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await expect(page.getByLabel('Question 1', { exact: true })).toBeFocused();
  await page.getByRole('button', { name: 'Add a question', exact: true }).click();
  await expect(page.getByLabel('Question 3', { exact: true })).toBeFocused();
  await page.getByRole('button', { name: 'Remove question 1', exact: true }).click();
  await expect(page.getByLabel('Question 1', { exact: true })).toBeFocused();
  await page.getByRole('button', { name: 'Remove question 2', exact: true }).click();
  await expect(page.getByLabel('Question 1', { exact: true })).toBeFocused();
  await expect(page.getByRole('button', { name: 'Remove question 1', exact: true })).toBeDisabled();
});

test('Send to the agent posts the composed instruction in the same request body as a hand-off', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder?');
  await page.getByLabel('Question 2', { exact: true }).fill('What does the permit cost?');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  await form(page).getByRole('button', { name: 'Send to the agent', exact: true }).click();
  expect(posted).toHaveLength(1);
  expect(posted[0].body).toEqual({ repository: 'house-plan', task: composed(['Who is the builder?', 'What does the permit cost?']) });
  expect(posted[0].key).toMatch(/^[0-9a-f-]{36}$/);
});

test('the several-questions list fits at 390 and 1280, in light and dark', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await checkScreen(page, 'several-questions', { dark: true, dir: shotDir, shoot: process.env.SEVERAL_QUESTIONS_SHOTS === '1' });
});

test('at 390 the several-questions form fits inside the page and its box, in light and dark', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder, and when can the kitchen work start?');
  await page.setViewportSize({ width: 390, height: 844 });
  for (const scheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    const fit = await page.locator('.several-questions').evaluate((box) => {
      const form = box.closest('form')!;
      const edge = box.getBoundingClientRect().right;
      const outside = Array.from(box.querySelectorAll<HTMLElement>('*')).filter((element) => element.getBoundingClientRect().right > edge).map((element) => element.textContent || element.tagName);
      return {
        page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
        form: form.scrollWidth - form.clientWidth,
        box: box.scrollWidth - box.clientWidth,
        outside,
      };
    });
    expect(fit, scheme).toEqual({ page: 0, form: 0, box: 0, outside: [] });
  }
});

test('Ask several questions is hidden while the list is open, and comes back after Use', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  const ask = form(page).getByRole('button', { name: 'Ask several questions', exact: true });
  await expect(ask).toHaveCount(0);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder?');
  await page.getByLabel('Question 2', { exact: true }).fill('What does the permit cost?');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  // The box now has the composed text, so the button is back but disabled, with the same reason as Compare options.
  await expect(ask).toBeVisible();
  await expect(ask).toBeDisabled();
  await expect(ask).toHaveAccessibleDescription('Clear the box first to use this.');
});

test('Stop closes the list, brings Ask several questions back enabled, and moves focus to it', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await page.getByRole('button', { name: 'Stop asking several questions', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Several questions', exact: true, level: 3 })).toHaveCount(0);
  const ask = form(page).getByRole('button', { name: 'Ask several questions', exact: true });
  await expect(ask).toBeEnabled();
  await expect(ask).toBeFocused();
  await expect(form(page).getByLabel('What should the agent do?')).toHaveValue('');
});

test('the alert clears when a question or the box is edited', async ({ page }) => {
  await mockJobs(page, []);
  await openSeveral(page);
  await page.getByLabel('Question 1', { exact: true }).fill('Who is the builder?');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('Fill in at least 2 questions to ask several at once.');
  await page.getByLabel('Question 2', { exact: true }).fill('What does the permit cost?');
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  await page.getByLabel('Question 1', { exact: true }).fill('');
  await page.getByRole('button', { name: 'Use these questions', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveCount(1);
  await form(page).getByLabel('What should the agent do?').fill('A note I typed.');
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
});
