import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';

// Choosing source files for a hand-off, and seeing them in the result's review, against mocked routes.
const pageText = '# Thesis notes\n\nChapter two needs the survey results.';
const task = 'Summarise what the survey found about commute times.';
const created = '2026-12-14T09:00:00Z';
const jobID = 'sources-job-1';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const sources = [{ file: 'Survey 2026.pdf', size: 2_411_724 }, { file: 'commute-times.csv', size: 18_432 }, { file: 'interview-notes.txt', size: 640 }];
const skipped = [
  { file: 'big scan.pdf', problem: 'Larger than 20 MB.' },
  { file: 'notes.docx', problem: "This type can't be used. Use PDF, text, Markdown or CSV." },
];
const folderPath = '~/.factory/projects/thesis/sources';

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'notes.md', title: 'Thesis notes', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

// serveFolder answers the notebook routes. listed is the sources list the hand-off form reads.
function serveFolder(listed: { sources: object[]; skipped: object[] }, given: string[] = ['Survey 2026.pdf', 'interview-notes.txt', 'a.md']) {
  return (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'thesis', title: 'Thesis' }] } });
    if (path === '/working') return route.fulfill({ json: { hand_offs: [], more: false } });
    if (path === '/thesis/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    if (path === '/thesis/sources') return route.fulfill({ json: { ...listed, truncated: false, folder: folderPath } });
    if (path === `/thesis/results/${jobID}`) {
      return route.fulfill({ json: {
        kept: false, truncated: false, sources: given,
        pages: [{ path: 'pages/sources-j-commute.md', title: 'Commute times', status: 'added', regions: [{ before_start: 1, before_end: 0, after_start: 1, after_end: 3, before: '', after: '# Commute times\n\nMost people commute under 30 minutes (Survey 2026.pdf, p. 4). The table is in data.md.' }] }],
      } });
    }
    return route.fulfill({ json: { page: pageInfo(), content: pageText } });
  };
}

async function signIn(page: Page, listed: { sources: object[]; skipped: object[] }) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', serveFolder(listed));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

async function openHandOff(page: Page, listed: { sources: object[]; skipped: object[] }) {
  await signIn(page, listed);
  await page.evaluate(() => { window.location.hash = '#notebook/thesis/notes.md'; });
  await expect(page.getByRole('heading', { name: 'Thesis notes', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Hand to an agent', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Hand to an agent', exact: true, level: 2 })).toBeVisible();
}

test('the hand-off form lists the source files and sends the chosen ones with the request', async ({ page }) => {
  const posted: { repository: string; task: string; sources?: string[] }[] = [];
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, json: { thread: { id: 'sources-thread' }, job: { id: jobID, status: 'queued', created_at: created, updated_at: created, specification: { repository: 'thesis', task } } } });
  });
  await openHandOff(page, { sources, skipped });
  const form = page.getByRole('form', { name: 'Hand to an agent', exact: true });
  const picker = form.getByRole('group', { name: 'Sources (optional)' });
  await expect(picker).toContainText('names the file and the page or section for each fact');
  await expect(picker.getByRole('checkbox')).toHaveCount(3);
  await expect(picker).toContainText('2.3 MB');
  await expect(picker.getByText(folderPath, { exact: true })).toBeVisible();
  await expect(picker).toContainText('Reopen this panel to see new files.');
  await expect(picker).toContainText('PDF, text, Markdown or CSV, up to 20 MB each, 10 per hand-off.');
  await expect(picker.getByRole('list', { name: "Files that can't be used" }).getByRole('listitem')).toHaveText([
    'big scan.pdf — Larger than 20 MB.',
    "notes.docx — This type can't be used. Use PDF, text, Markdown or CSV.",
  ]);
  await form.getByLabel('What should the agent do?').fill(task);
  await picker.getByRole('checkbox', { name: /Survey 2026\.pdf/ }).check();
  // The whole row is the label, so tapping the file name chooses it.
  await picker.getByText('interview-notes.txt', { exact: true }).click();
  await expect(picker.getByRole('checkbox', { name: /interview-notes\.txt/ })).toBeChecked();
  await checkScreen(page, 'hand-off-sources', { dark: true });
  await form.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  expect(posted).toEqual([{ repository: 'thesis', task, sources: ['Survey 2026.pdf', 'interview-notes.txt'] }]);
});

test('a hand-off without chosen sources sends no sources, and an empty folder says how to add files', async ({ page }) => {
  const posted: object[] = [];
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, json: { thread: { id: 'sources-thread' }, job: { id: jobID, status: 'queued', created_at: created, updated_at: created, specification: { repository: 'thesis', task } } } });
  });
  await openHandOff(page, { sources: [], skipped: [] });
  const form = page.getByRole('form', { name: 'Hand to an agent', exact: true });
  const picker = form.getByRole('group', { name: 'Sources (optional)' });
  await expect(picker.getByText('No files to choose yet.', { exact: true })).toBeVisible();
  await expect(picker).toContainText(`To add files, put them in the sources folder inside this notebook's folder (${folderPath}).`);
  await form.getByLabel('What should the agent do?').fill(task);
  await form.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  expect(posted).toEqual([{ repository: 'thesis', task }]);
});

test('the review names the sources the hand-off gave and which ones the changed text names', async ({ page }) => {
  await signIn(page, { sources, skipped: [] });
  await page.evaluate((hash) => { window.location.hash = hash; }, `#notebook/thesis/result/${jobID}`);
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  const list = page.getByRole('list', { name: 'Sources you gave the agent' });
  // a.md is part of data.md in the changed text, which does not name it.
  await expect(list.getByRole('listitem')).toHaveText(['Survey 2026.pdf (named in these changes)', 'interview-notes.txt (not named in these changes)', 'a.md (not named in these changes)']);
  await expect(page.getByText('Named means the file name appears in the changed text.')).toBeVisible();
  await checkScreen(page, 'review-sources', { dark: true, tap: false });
});
