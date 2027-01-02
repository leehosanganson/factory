import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';

// Choosing source files for a hand-off, and seeing them in the result's review, against mocked routes.
const pageText = '# Thesis notes\n\nChapter two needs the survey results.';
const task = 'Summarise what the survey found about commute times.';
const created = '2026-12-14T09:00:00Z';
const jobID = 'sources-job-1';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const sources = [{ file: 'Survey 2026.pdf', size: 2_411_724 }, { file: 'Budget 2026.docx', size: 48_210 }, { file: 'commute-times.csv', size: 18_432 }, { file: 'interview-notes.txt', size: 640 }];
const skipped = [
  { file: 'big scan.pdf', problem: 'Larger than 20 MB.' },
  { file: 'locked.docx', problem: "This Word file is protected with a password, so Factory can't read it. Save a copy without a password and use that." },
  { file: 'notes.pages', problem: "This type can't be used. Use PDF, Word (.docx), text, Markdown or CSV." },
];
const folderPath = '~/.factory/projects/thesis/sources';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function pageInfo() {
  return { file: 'notes.md', title: 'Thesis notes', hash: sha(pageText), size: Buffer.byteLength(pageText), updated_at: created };
}

// serveFolder answers the notebook routes. listed is the sources list the hand-off form reads.
function serveFolder(listed: { sources: object[]; skipped: object[] }, given: string[] = ['Survey 2026.pdf', 'Budget 2026.docx', 'interview-notes.txt', 'a.md']) {
  return (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'thesis', title: 'Thesis' }] } });
    if (path === '/working') return route.fulfill({ json: { hand_offs: [], more: false } });
    if (path === '/thesis/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    if (path === '/thesis/sources') return route.fulfill({ json: { ...listed, truncated: false, folder: folderPath } });
    if (path === `/thesis/results/${jobID}`) {
      return route.fulfill({ json: {
        kept: false, truncated: false, sources: given,
        pages: [{ path: 'pages/sources-j-commute.md', title: 'Commute times', status: 'added', regions: [{ before_start: 1, before_end: 0, after_start: 1, after_end: 3, before: '', after: '# Commute times\n\nMost people commute under 30 minutes (Survey 2026.pdf, p. 4). A bus pass costs 80 a month (Budget 2026.docx, section 2). The table is in data.md.\n\n| Area | Minutes |\n| --- | ---: |\n| North | 25 (Survey 2026.pdf, pp. 7–8) |\n| South | 40 |\n\nAbout 12% cycle (Survey 2026.pdf). Most want a shorter trip (interview-notes.txt). See https://example.org/2026 for the 2025 figures.\n\n1. Read the survey first\n2. Most drive (Survey 2026.pdf p. 9)\n\n- [ ] Ask the council @2026-12-18' }] }],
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
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

async function openHandOff(page: Page, listed: { sources: object[]; skipped: object[] }) {
  await signIn(page, listed);
  await page.evaluate(() => { window.location.hash = '#notebook/thesis/notes.md'; });
  await expect(page.getByRole('heading', { name: 'Thesis notes', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true, level: 2 })).toBeVisible();
  await expect(page.getByText('Sources (optional)', { exact: true })).toBeHidden();
  await page.getByRole('button', { name: 'Ticket options', exact: true }).click();
  await page.getByText('Add sources', { exact: true }).click();
}

test('the hand-off form lists the source files and sends the chosen ones with the request', async ({ page }) => {
  const posted: { repository: string; task: string; sources?: string[] }[] = [];
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, json: { thread: { id: 'sources-thread' }, job: { id: jobID, status: 'queued', created_at: created, updated_at: created, specification: { repository: 'thesis', task } } } });
  });
  await openHandOff(page, { sources, skipped });
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  const picker = form.getByRole('group', { name: 'Sources (optional)' });
  await expect(picker).toContainText('names the file and the page or section for each fact');
  await expect(picker.getByRole('checkbox')).toHaveCount(4);
  await expect(picker).toContainText('2.3 MB');
  await expect(picker.getByText(folderPath, { exact: true })).toBeVisible();
  await expect(picker).toContainText('Reopen this panel to see new files.');
  await expect(picker).toContainText('PDF, Word (.docx), text, Markdown or CSV, up to 20 MB each, 10 per hand-off.');
  await expect(picker.getByRole('list', { name: "Files that can't be used" }).getByRole('listitem')).toHaveText([
    'big scan.pdf — Larger than 20 MB.',
    "locked.docx — This Word file is protected with a password, so Factory can't read it. Save a copy without a password and use that.",
    "notes.pages — This type can't be used. Use PDF, Word (.docx), text, Markdown or CSV.",
  ]);
  await form.getByLabel('Describe the work').fill(task);
  await picker.getByRole('checkbox', { name: /Survey 2026\.pdf/ }).check();
  // The whole row is the label, so tapping the file name chooses it.
  await picker.getByText('interview-notes.txt', { exact: true }).click();
  await expect(picker.getByRole('checkbox', { name: /interview-notes\.txt/ })).toBeChecked();
  await picker.getByRole('checkbox', { name: /Budget 2026\.docx/ }).check();
  await checkScreen(page, 'hand-off-sources', { dark: true });
  await form.getByText('Add sources (3)', { exact: true }).click();
  await expect(picker).toBeHidden();
  await expect(form.getByText('Add sources (3)', { exact: true })).toBeVisible();
  await expect(form.getByText('Your ticket, your notes and the chosen files are sent to the AI service.', { exact: true })).toBeVisible();
  expect((await form.textContent())?.match(/the AI service/g)).toHaveLength(1);
  await form.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect.poll(() => posted).toEqual([{ repository: 'thesis', task, sources: ['Survey 2026.pdf', 'interview-notes.txt', 'Budget 2026.docx'] }]);
});

test('a hand-off without chosen sources sends no sources, and an empty folder says how to add files', async ({ page }) => {
  const posted: object[] = [];
  await page.route('**/ui/api/v1/threads', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, json: { thread: { id: 'sources-thread' }, job: { id: jobID, status: 'queued', created_at: created, updated_at: created, specification: { repository: 'thesis', task } } } });
  });
  await openHandOff(page, { sources: [], skipped: [] });
  const form = page.getByRole('form', { name: 'Assign to an agent', exact: true });
  const picker = form.getByRole('group', { name: 'Sources (optional)' });
  await expect(picker.getByText('No files to choose yet.', { exact: true })).toBeVisible();
  await expect(picker).toContainText(`To add files, put them in the sources folder of these notes (${folderPath}).`);
  await form.getByLabel('Describe the work').fill(task);
  await form.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  await expect.poll(() => posted).toEqual([{ repository: 'thesis', task }]);
});

test('the review names the sources the hand-off gave and which ones the changed text names', async ({ page }) => {
  await signIn(page, { sources, skipped: [] });
  await page.evaluate((hash) => { window.location.hash = hash; }, `#notebook/thesis/result/${jobID}`);
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  const list = page.getByRole('list', { name: 'Sources you gave the agent' });
  // a.md is part of data.md in the changed text, which does not name it.
  await expect(list.getByRole('listitem')).toHaveText(['Survey 2026.pdf (named in these changes: p. 4, pp. 7–8, p. 9)', 'Budget 2026.docx (named in these changes: section 2)', 'interview-notes.txt (named in these changes, with no page or section)', 'a.md (not named in these changes)']);
  // Only the South row states a number with no source: the cited lines, the web link line, the table rule, the
  // numbered step and the dated task are left out.
  const unsourced = page.locator('.review-unsourced');
  await expect(unsourced.locator('summary')).toHaveText('1 added line with a number names no source');
  await unsourced.locator('summary').click();
  await expect(page.getByRole('list', { name: 'Added lines with no source' }).getByRole('listitem')).toHaveText(['South · 40']);
  await checkScreen(page, 'review-sources', { dark: true, tap: false });
});

const existsMessage = (file: string) => `You already have a file called ${file}. Rename your copy and add it again.`;

// serveUploads answers the notebook routes for a Worker that takes added files. Each piece is kept, a file
// whose last piece arrives joins the list, and a name already in the list is refused as the Worker does.
// hold, when given, keeps the answer to the second piece of that file until it is released.
function serveUploads(listed: { file: string; size: number }[], hold?: { file: string; released: Promise<void> }, folder = folderPath) {
  const received = new Map<string, Buffer>();
  const aborted: string[] = [];
  const handler = async (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '/thesis/sources' && request.method() === 'POST') {
      const body = request.postDataJSON() as { upload: string; file?: string; offset?: number; data?: string; done?: boolean; abort?: boolean };
      if (body.abort) { aborted.push(body.upload); return route.fulfill({ json: { aborted: true } }); }
      const file = body.file ?? '';
      if (body.offset === 0 && listed.some((item) => item.file === file)) {
        return route.fulfill({ status: 409, json: { error: { code: 'source_exists', message: existsMessage(file) } } });
      }
      const sofar = received.get(body.upload) ?? Buffer.alloc(0);
      expect(body.offset).toBe(sofar.length);
      const next = Buffer.concat([sofar, Buffer.from(body.data ?? '', 'base64')]);
      received.set(body.upload, next);
      if (hold && file === hold.file && sofar.length > 0) await hold.released;
      if (body.done) listed.push({ file, size: next.length });
      return route.fulfill({ json: { file, size: next.length, done: body.done === true } });
    }
    if (path === '/thesis/sources') return route.fulfill({ json: { sources: [...listed].sort((a, b) => a.file.localeCompare(b.file)), skipped: [], truncated: false, folder, uploads: true } });
    return serveFolder({ sources: listed, skipped: [] })(route);
  };
  return { handler, received, aborted };
}

async function openHandOffWith(page: Page, handler: (route: Route) => Promise<void>) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', handler);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate(() => { window.location.hash = '#notebook/thesis/notes.md'; });
  await expect(page.getByRole('heading', { name: 'Thesis notes', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByRole('button', { name: 'Ticket options', exact: true }).click();
  await page.getByText('Add sources', { exact: true }).click();
  return page.getByRole('form', { name: 'Assign to an agent', exact: true }).getByRole('group', { name: 'Sources (optional)' });
}

const shotDir = process.env.SOURCE_UPLOAD_SHOT_DIR;

test('Add files sends a chosen file in pieces, and the new file is listed and can be chosen', async ({ page }) => {
  let release = () => {};
  const released = new Promise<void>((resolve) => { release = resolve; });
  const listed = [{ file: 'commute-times.csv', size: 18_432 }];
  const uploads = serveUploads(listed, { file: 'Field survey.pdf', released });
  const picker = await openHandOffWith(page, uploads.handler);
  // Add files comes first; where the folder is stays one tap away.
  const where = picker.getByText('You can also put files in the sources folder');
  await expect(where).toBeHidden();
  await checkScreen(page, 'source-add-button', { dark: true, dir: shotDir });
  await picker.getByText('Where are these files kept?').click();
  await expect(where).toBeVisible();
  await expect(where).toContainText(folderPath);

  // Three pieces: the second waits, so the progress shows partway.
  const content = Buffer.concat([Buffer.from('%PDF-1.7\n'), Buffer.alloc(600 * 1024, 'x')]);
  await picker.getByLabel('Add files').setInputFiles({ name: 'Field survey.pdf', mimeType: 'application/pdf', buffer: content });
  const progress = picker.getByRole('list', { name: 'Files you added' });
  await expect(progress).toContainText(/Field survey\.pdf — Adding… \d+%/);
  await expect(progress.getByRole('progressbar', { name: 'Field survey.pdf' })).toHaveAttribute('value', /^[1-9]\d?$/);
  await expect(picker.getByLabel('Add files')).toBeDisabled();
  await checkScreen(page, 'source-adding', { dark: true, dir: shotDir });
  release();
  await expect(progress).toContainText('Field survey.pdf — Added. You can choose it above.');
  expect([...uploads.received.values()][0].equals(content)).toBe(true);
  const added = picker.getByRole('checkbox', { name: /Field survey\.pdf/ });
  await expect(added).toBeVisible();
  await added.check();
  await expect(added).toBeChecked();
  await expect(picker.getByLabel('Add files')).toBeEnabled();
  await checkScreen(page, 'source-added', { dark: true, dir: shotDir });
});

test('Add files says plainly why a file of the wrong type or with a name already used is not added', async ({ page }) => {
  const listed = [{ file: 'commute-times.csv', size: 18_432 }];
  const uploads = serveUploads(listed);
  const picker = await openHandOffWith(page, uploads.handler);
  await picker.getByLabel('Add files').setInputFiles([
    { name: 'notes.pages', mimeType: 'application/octet-stream', buffer: Buffer.from('PK') },
    { name: 'commute-times.csv', mimeType: 'text/csv', buffer: Buffer.from('a,b\n1,2\n') },
  ]);
  const progress = picker.getByRole('list', { name: 'Files you added' });
  await expect(progress.getByRole('listitem')).toHaveText([
    "notes.pages — This kind of file can't be added. Use PDF, Word (.docx), text, Markdown or CSV.",
    `commute-times.csv — ${existsMessage('commute-times.csv')}`,
  ]);
  // The wrong type never leaves the browser; the refused name asks the Worker to drop anything it wrote.
  expect(uploads.received.size).toBe(0);
  await expect.poll(() => uploads.aborted.length).toBe(1);
  await expect(picker.getByRole('checkbox')).toHaveCount(1);
  await checkScreen(page, 'source-add-errors', { dark: true, dir: shotDir });
});

test('notes in the database have no folder to put files in', async ({ page }) => {
  const uploads = serveUploads([{ file: 'Survey.pdf', size: 10 }], undefined, '');
  const picker = await openHandOffWith(page, uploads.handler);
  await expect(picker.getByText('Survey.pdf')).toBeVisible();
  await expect(picker.getByText('Add files')).toBeVisible();
  await expect(picker.getByText('Where are these files kept?')).toHaveCount(0);
});

test('Add files is not offered when the Worker does not take added files', async ({ page }) => {
  await openHandOff(page, { sources, skipped });
  const picker = page.getByRole('form', { name: 'Assign to an agent', exact: true }).getByRole('group', { name: 'Sources (optional)' });
  await expect(picker.getByRole('checkbox')).toHaveCount(4);
  await expect(picker.getByLabel('Add files')).toHaveCount(0);
});
