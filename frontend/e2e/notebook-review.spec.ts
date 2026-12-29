import { colour } from './colours.js';
import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';
import { expectNoBannedNotebookWords } from './notebook-wording.js';
import { oldContainers } from './review-mock.js';

// The review of an agent's result in a notebook, against mocked routes. The mock answers the review and the
// Keep, Discard and Restore the version before this routes with the same status codes and error bodies the
// server sends, and it keeps the result's state, so a refused action changes nothing.
const jobID = 'review-job-1';
const created = '2026-12-10T09:00:00Z';
const task = 'Add the builder questions and the kitchen sink to the plan.';
const reviewHash = `#notebook/house-plan/result/${jobID}`;
const askThread = 'review-thread';
const askJobID = 'review-job-2';
const askShots = resolve(process.cwd(), '..', '.local', 'ask-changes-shots');
const askShotsOn = Boolean(process.env.ASK_CHANGES_SHOTS);
const askInstruction = 'Compare these two mortgages again with a 25-year term.';
const askSent = 'Sent. When the new result is ready, find it on the Board.';
const finishedWords = "This ticket is finished, so it can't take more changes. Start a new ticket from the note.";
const reviewHandOff = { notebook: 'house-plan', job_id: jobID, thread_id: askThread, status: 'succeeded', changes_waiting: true, request: task };
const reviewShots = resolve(process.cwd(), '..', '.local', 'notebooks-f1');
const cantKeepShots = resolve(process.cwd(), '..', '.local', 'review', 'notebook-cant-keep');
const notebookLimitation = 'Factory did not run checks because this is a notebook.';
const keptNotice = 'Kept. These changes are now in your notes.';
const keptStateNotice = 'These changes are in your notes.';
const discardedNotice = "Discarded. These changes are not in your notes.";
const restoredNotice = "Restored. The pages show the versions from before this was kept. The newer text is still in each page's History.";
const staleMessage = 'These pages changed after this was kept, so nothing was restored. Open History on each page to choose a version:';
const goneMessage = 'This result is no longer saved. It may have been discarded.';
const truncatedReason = 'The changed text is too long to show in full, so later regions are left out. Keep or Discard still applies to the whole result.';

type Refusal = { status: number; code: string; message: string; pages?: string[] };
type ReviewPage = { path: string; title: string; status: string; problem?: string; regions: { before_start: number; before_end: number; after_start: number; after_end: number; before: string; after: string }[] };
type Mock = {
  trust?: { agent: string; run?: { service_label: string; isolation: string }; checks_skipped: boolean };
  kept: boolean;
  // open keeps the ticket open after a Keep, as when something else on it waits.
  open?: boolean;
  gone: boolean;
  truncated: boolean;
  calls: string[];
  keep?: Refusal;
  keepSome?: Refusal;
  discard?: Refusal;
  restore?: Refusal;
  load?: Refusal;
  delayMs?: number;
  pages: ReviewPage[];
  // handOffs is the hand-off list the review reads to find its Thread. ask refuses a follow-up request; asks records each one.
  handOffs?: object[];
  working?: Refusal;
  ask?: Refusal;
  asks: { key: string; body: unknown }[];
};
const loadFailure = "Factory couldn't load this review. Try again.";

// cantKeepSentences are the server's sentence for each reason a page cannot be kept. Each says what happened and
// the next step, and each is the text the review shows under Can't keep.
const cantKeepSentences = {
  outside: "This change touches a file outside the notebook's pages, which Factory can't keep. Discard these changes, then assign the work again and limit it to the notebook's pages.",
  link: 'This page is a link to another file, which Factory can\'t show or keep. Discard these changes, then assign the work again and say the page must be a normal file.',
  text: 'This page is not plain text, which Factory can\'t show or keep. Discard these changes, then assign the work again and say the page must be plain text.',
  large: 'This page is larger than 256 KB, which Factory can\'t keep. Discard these changes, then assign the work again and say the page must be shorter.',
  unread: "Factory couldn't read this page's changes. Discard these changes, then assign the work again.",
};
const keepRefusedUnsupported = "Factory can't keep this result. It changes files outside the notebook's pages, or a page Factory cannot read. Discard it instead.";
const keepRestShots = resolve(process.cwd(), '..', '.local', 'keep-rest-shots');
const keepRestButton = 'Keep the 3 pages that can be kept';
const keepRestAsk = "Keep the 3 pages that can be kept? Shared links can't be kept, so it is left out and not changed. You can restore the version before this from History.";
const keepRestYes = 'Yes, keep the 3 pages';
const keepRestNotice = 'Kept 3 pages. Shared links was left out, so it is not in your notes.';
const keepRestLeftOut = "This page is a link to another file, which Factory can't show or keep. It will be left out if you keep the rest.";

// freshMock is a result with a new page, a changed page, a removed page and a page Factory cannot keep.
function freshMock(): Mock {
  return {
    kept: false,
    gone: false,
    truncated: false,
    calls: [],
    asks: [],
    pages: [
      {
        path: 'pages/questions.md',
        title: 'Questions for the builder',
        status: 'added',
        regions: [{ before_start: 1, before_end: 0, after_start: 1, after_end: 4, before: '', after: '# Questions for the builder\n\n- Who is the builder?\n- [ ] Agree who decides' }],
      },
      {
        path: 'pages/plan.md',
        title: 'Renovation plan',
        status: 'changed',
        regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before: 'The kitchen needs new cabinets.', after: 'The kitchen needs new cabinets and a sink.' }],
      },
      {
        path: 'pages/old-notes.md',
        title: 'Old notes',
        status: 'removed',
        regions: [{ before_start: 1, before_end: 2, after_start: 1, after_end: 0, before: 'Measure the hallway.\nCheck the boiler.', after: '' }],
      },
      {
        path: 'pages/linked.md',
        title: 'Shared links',
        status: 'changed',
        problem: cantKeepSentences.link,
        regions: [],
      },
    ],
  };
}

// keepableMock is freshMock without the page Factory cannot keep, so the whole result can be kept.
function keepableMock(): Mock {
  const mock = freshMock();
  mock.pages = mock.pages.filter((item) => !item.problem);
  return mock;
}

// reviewBody is the review as the Worker sends it through the server, including its truncation fields.
function reviewBody(mock: Mock) {
  return {
    kept: mock.kept,
    pages: mock.pages,
    ...mock.trust,
    truncated: mock.truncated,
    ...(mock.truncated ? { truncated_reason: truncatedReason } : {}),
  };
}

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// serveNotebook answers the notebook list and the one result's routes.
async function serveNotebook(route: Route, mock: Mock) {
  const request = route.request();
  const path = new URL(request.url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts.length === 0) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
  if (parts[0] === 'working') {
    if (mock.working) return route.fulfill({ status: mock.working.status, json: { error: { code: mock.working.code, message: mock.working.message } } });
    return route.fulfill({ json: { hand_offs: mock.handOffs ?? [], more: false } });
  }
  if (parts[0] !== 'house-plan' || parts[1] !== 'results' || parts[2] !== jobID) {
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This result is not in this notebook.' } } });
  }
  const action = parts[3] ?? '';
  // A Keep whose body asks to keep the pages that can be kept is recorded as keep-rest, so a test can tell it apart.
  const body = request.postData() ? request.postDataJSON() : null;
  const keepRest = action === 'keep' && body?.skip_pages_with_problems === true;
  mock.calls.push(keepRest ? 'keep-rest' : action || 'review');
  if (action === '') {
    // A load with no code answers with the raw message as plain text, which is not an error body the page can read.
    if (mock.load && !mock.load.code) return route.fulfill({ status: mock.load.status, contentType: 'text/plain', body: mock.load.message });
    if (mock.load) return route.fulfill({ status: mock.load.status, json: { error: { code: mock.load.code, message: mock.load.message } } });
    if (mock.gone) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: goneMessage } } });
    return route.fulfill({ json: reviewBody(mock) });
  }
  const refusal = keepRest ? mock.keepSome : action === 'keep' ? mock.keep : action === 'discard' ? mock.discard : mock.restore;
  // A slow answer keeps the action in progress, so a second click can land while it is busy.
  if (mock.delayMs) await new Promise((resolve) => setTimeout(resolve, mock.delayMs));
  if (refusal) {
    return route.fulfill({ status: refusal.status, json: { error: { code: refusal.code, message: refusal.message, ...(refusal.pages ? { pages: refusal.pages } : {}) } } });
  }
  if (action === 'keep') mock.kept = true;
  if (action === 'discard') mock.gone = true;
  if (action === 'restore-before') mock.kept = false;
  return route.fulfill({ json: { done: true } });
}

// serveAsk records each follow-up sent on the Thread, with its Idempotency-Key, and refuses it while mock.ask is set.
async function serveAsk(route: Route, mock: Mock) {
  const request = route.request();
  mock.asks.push({ key: request.headers()['idempotency-key'] ?? '', body: request.postDataJSON() });
  if (mock.ask) return route.fulfill({ status: mock.ask.status, json: { error: { code: mock.ask.code, message: mock.ask.message } } });
  return route.fulfill({ status: 201, json: { thread: { id: askThread }, job: { id: askJobID, status: 'queued' } } });
}

// openResult signs in and opens the result's own review page.
async function openResult(page: Page, mock: Mock) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate((hash) => { window.location.hash = hash; }, reviewHash);
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: /^Loading/ })).toHaveCount(0);
}

// The request holding the notebook job, as the Worker records it: no checks, the notebook limitation and one new page.
const notebookJob = {
  id: jobID,
  status: 'succeeded',
  created_at: created,
  updated_at: created,
  specification: { repository: 'house-plan', task },
  reply: 'Added a page of questions and a sink note.',
  download: false,
  changes: [{ path: 'pages/questions.md', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+# Questions for the builder\n' }],
  verification: { checks: [], limitations: [notebookLimitation] },
  folder_result: { project: 'house-plan', branch: `factory/${jobID.slice(0, 8)}`, applied: false, undone: false },
};

// openThread signs in with the given token and opens the request holding the job.
async function openThread(page: Page, token: string, mock: Mock, job: object = notebookJob) {
  const runtime = await fixture();
  const thread = { id: askThread, title: task, status: 'done', created_at: created, updated_at: created,
    get completed_at() { return mock.kept && !mock.open ? created : undefined; },
  };
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${thread.id}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route(`**/ui/api/v1/threads/${thread.id}/complete`, (route) => { mock.open = false; return route.fulfill({ json: { thread, jobs: [job] } }); });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Your tickets' })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${thread.id}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

// resultPictures answers the result's own pictures and records which were asked for. The notebook's pictures are not
// the result's, so the review must never ask for them.
async function resultPictures(page: Page): Promise<string[]> {
  const asked: string[] = [];
  await page.route('**/house-plan/**/pictures/**', (route) => {
    asked.push(new URL(route.request().url()).pathname.split(`/results/${jobID}/pictures/`)[1] ?? 'the notebook');
    return route.fulfill({ body: Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64'), contentType: 'image/gif' });
  });
  await page.route('**/house-plan/pictures/**', (route) => {
    asked.push('the notebook');
    return route.fulfill({ status: 404, body: '' });
  });
  return asked;
}

const pictureRow = (file: string, status: string, problem?: string): ReviewPage => ({ path: `pages/${file}`, title: file.replace(/\.[^.]+$/, ''), status, problem, regions: [] });
const pictureKindProblem = 'This file is not the kind of picture its name says, so Factory can\'t show or keep it. Discard these changes, then assign the work again and ask for a real PNG, JPEG, GIF or WebP picture.';

test('a picture in changed text is the one the result had, before and after', async ({ page }) => {
  const mock = keepableMock();
  mock.pages[1].regions[0].before = '![Pine](Shelf.gif)';
  mock.pages[1].regions[0].after = '![Oak](Shelf.gif)';
  await openResult(page, mock);
  const asked = await resultPictures(page);
  await page.reload();
  await expect(page.locator('.review-block:not(.review-after)').getByAltText('Pine')).toBeVisible();
  await expect(page.locator('.review-after').getByAltText('Oak')).toBeVisible();
  await expect.poll(() => [...new Set(asked)].sort()).toEqual(['after/Shelf.gif', 'before/Shelf.gif']);
});

test('a result shows the pictures it adds, changes and removes, and none of them has a page or a History', async ({ page }) => {
  const mock = keepableMock();
  mock.pages.push(pictureRow('Kitchen plan.png', 'added'), pictureRow('Tiles.jpg', 'changed'), pictureRow('Old wall.webp', 'removed'));
  mock.restore = { status: 409, code: 'notebook_pages_changed', message: 'Changed.', pages: ['pages/Tiles.jpg'] };
  await openResult(page, mock);
  const asked = await resultPictures(page);
  await page.reload();
  const rows = page.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li');
  for (const [title, mark, blocks] of [['Kitchen plan', 'New picture', ['Added']], ['Tiles', 'Changed', ['Before', 'After']], ['Old wall', 'Removed', ['Before']]] as const) {
    const row = rows.filter({ has: page.getByRole('heading', { name: title, exact: true }) });
    await expect(row.getByRole('img', { name: mark, exact: true })).toBeVisible();
    await expect(row.locator('.review-block > .visually-hidden')).toHaveText([...blocks]);
    const pictures = row.getByRole('button', { name: title, exact: true });
    await expect(pictures).toHaveCount(blocks.length);
    for (let at = 0; at < blocks.length; at++) {
      await pictures.nth(at).scrollIntoViewIfNeeded();
      await expect(pictures.nth(at)).toHaveAttribute('data-loading', 'false');
    }
  }
  expect([...new Set(asked)].sort()).toEqual(['after/Kitchen%20plan.png', 'after/Tiles.jpg', 'before/Old%20wall.webp', 'before/Tiles.jpg']);
  const names = page.getByRole('list', { name: 'Changed pages', exact: true }).getByRole('heading');
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(names.getByRole('link')).toHaveText(['Questions for the builder', 'Renovation plan']);
  await page.getByRole('button', { name: 'Restore the version before this', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore it', exact: true }).click();
  const refused = page.locator('[data-message="error"]');
  await expect(refused).toHaveText('These changed after this was kept, so nothing was restored:Tiles');
  await expect(refused.getByRole('link')).toHaveCount(0);
});

test('a result counts its pictures apart from pages and files, and gives the reason a picture cannot be kept', async ({ page }) => {
  const mock = keepableMock();
  mock.pages = [mock.pages[1], pictureRow('Kitchen plan.png', 'added'), pictureRow('Fake.png', 'added', pictureKindProblem), { path: 'notes.txt', title: 'Notes.txt', status: 'added', problem: cantKeepSentences.outside, regions: [] }];
  await openResult(page, mock);
  await resultPictures(page);
  await page.reload();
  await expect(page.locator('.review-cannot-keep')).toHaveText("1 picture and 1 file can't be kept (Fake and notes.txt), so they will be left out if you keep the rest. The other 1 page and 1 picture can be kept.");
  const fake = page.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li').filter({ hasText: 'Fake' });
  await expect(fake.locator('.review-problem')).toHaveText("This file is not the kind of picture its name says, so Factory can't show or keep it. It will be left out if you keep the rest.");
  await expect(fake.getByRole('button')).toHaveCount(0);
  await page.getByRole('button', { name: 'Keep the 1 page and 1 picture that can be kept', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep the 1 page and 1 picture', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Kept 1 page and 1 picture. Fake and notes.txt were left out, so they are not in your notes.' })).toBeVisible();
});

test('a link with no words shows its address', async ({ page }) => {
  const mock = keepableMock();
  mock.pages[1].regions[0].after = 'See [](budget.md) and [](notes.txt).';
  await openResult(page, mock);
  const after = page.locator('.review-page').filter({ hasText: 'Renovation plan' }).locator('.review-after');
  await expect(after.getByRole('link', { name: 'budget.md' })).toBeVisible();
  await expect(after).toContainText('and notes.txt.');
});

test('a result says a new type in words, without the dashes around it', async ({ page }) => {
  const mock = keepableMock();
  const text = '# Questions for the builder\n\nWho is the builder?';
  mock.pages[0].regions[0].after = `---\ntype: research\n---\n${text}`;
  mock.pages[1].regions[0] = { before_start: 2, before_end: 2, after_start: 2, after_end: 2, before: 'type: note', after: 'type: decision' };
  mock.pages[2].regions[0] = { ...mock.pages[2].regions[0], before_start: 1, before: '---\ntype: decision\n---' };
  await openResult(page, mock);
  const texts = page.locator('.review-page .review-text');
  await expect(texts).toHaveText(['type: researchWho is the builder?', 'type: note', 'type: decision', 'type: decision']);
  await expect(page.locator('.review-page hr')).toHaveCount(0);
});

test('a change in the middle of a page keeps its dividers', async ({ page }) => {
  const mock = keepableMock();
  mock.pages[1].regions[0] = { ...mock.pages[1].regions[0], after_start: 8, after: '---\ntype: decision\n---\nmore' };
  await openResult(page, mock);
  const after = page.locator('.review-page').filter({ hasText: 'Renovation plan' }).locator('.review-after');
  await expect(after).toContainText('more');
  await expect(after.locator('hr')).not.toHaveCount(0);
});

test('a page link in a result opens that page of the notebook', async ({ page }) => {
  const mock = keepableMock();
  mock.pages[1].regions[0].after = 'The kitchen costs are in [the budget](budget.md).';
  const budget = { file: 'budget.md', title: 'Budget', hash: 'a'.repeat(64), size: 9, updated_at: created };
  await openResult(page, mock);
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/pages')) return route.fulfill({ json: { pages: [budget], truncated: false, skipped: [] } });
    if (path.endsWith('/pages/budget.md')) return route.fulfill({ json: { page: budget, content: '# Budget\n' } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This page is not in this notebook.' } } });
  });
  await page.getByRole('list', { name: 'Changed pages', exact: true }).getByRole('link', { name: 'the budget' }).click();
  await expect(page).toHaveURL(/#notebook\/house-plan\/budget\.md$/);
  await expect(page.getByRole('heading', { name: 'Budget', exact: true, level: 1 })).toBeVisible();
});

test('the review shows new, changed and removed pages as readable Before and After text, with a page it cannot keep', async ({ page }) => {
  const mock = freshMock();
  await openResult(page, mock);
  const list = page.getByRole('list', { name: 'Changed pages', exact: true });
  await expect(list.locator(':scope > li')).toHaveCount(4);
  const added = list.locator(':scope > li').filter({ hasText: 'Questions for the builder' });
  await expect(added.getByRole('img', { name: 'New page', exact: true })).toBeVisible();
  await expect(added.locator('.review-after')).toContainText('Added');
  await expect(added).toContainText('Who is the builder?');
  await expect(added).not.toContainText('- Who is the builder?');
  await expect(added.getByRole('listitem').filter({ hasText: 'Agree who decides' }).getByRole('img', { name: 'Not done', exact: true })).toBeVisible();
  await expect(added).not.toContainText('[ ]');
  await expect(added).not.toContainText('# Questions');
  const changed = list.locator(':scope > li').filter({ hasText: 'Renovation plan' });
  // The marks carry the state for the eye, and the words stay for a screen reader.
  await expect(changed.getByRole('img', { name: 'Changed', exact: true })).toBeVisible();
  await expect(changed.locator('.review-block').first()).toContainText('Before');
  await expect(changed.locator('.review-after')).toContainText('After');
  await expect(changed).toContainText('The kitchen needs new cabinets and a sink.');
  const removed = list.locator(':scope > li').filter({ hasText: 'Old notes' });
  await expect(removed.getByRole('img', { name: 'Removed', exact: true })).toBeVisible();
  await expect(removed.locator('.review-status')).toHaveCount(0);
  await expect(removed.locator('.review-block')).toContainText('Before');
  await expect(removed).toContainText('Check the boiler.');
  const problem = list.locator(':scope > li').filter({ hasText: 'Shared links' });
  await expect(problem.locator('.review-status')).toHaveText('Will be left out');
  await expect(problem.locator('.review-problem')).toHaveText(keepRestLeftOut);
  await expect(page.locator('.review-cannot-keep')).toHaveText("1 page can't be kept (Shared links), so it will be left out if you keep the rest. The other 3 pages can be kept.");
  await expect(page.locator('.review code, .review pre')).toHaveCount(0);
  await expect(page.getByText('Some of this review is left out.')).toHaveCount(0);
  await expect(page.getByRole('button', { name: keepRestButton, exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
  await checkScreen(page, 'review', { dir: reviewShots });
});

// Each reason a page cannot be kept shows its own sentence under Can't keep, and a summary sits above the actions. No
// page can be kept, so the server would refuse any Keep: only Discard is offered. A file
// outside your notes is named by its path and counted as a file, not a page.
test('each reason a page cannot be kept gives its sentence, and the result offers Discard instead of Keep', async ({ page }) => {
  const mock = freshMock();
  const reasons = [
    { title: 'notes.txt', problem: cantKeepSentences.outside, path: 'notes.txt' },
    { title: 'Shared link page', problem: cantKeepSentences.link, path: 'pages/link.md' },
    { title: 'Picture page', problem: cantKeepSentences.text, path: 'pages/picture.md' },
    { title: 'Long page', problem: cantKeepSentences.large, path: 'pages/long.md' },
    { title: 'Unreadable page', problem: cantKeepSentences.unread, path: 'pages/unreadable.md' },
  ];
  // Every page has a problem, so no page can be kept.
  mock.pages = reasons.map((reason) => ({ path: reason.path, title: reason.title, status: 'changed', problem: reason.problem, regions: [] }));
  mock.keep = { status: 422, code: 'result_unsupported', message: keepRefusedUnsupported };
  await openResult(page, mock);
  const list = page.getByRole('list', { name: 'Changed pages', exact: true });
  await expect(list.locator(':scope > li')).toHaveCount(5);
  for (const reason of reasons) {
    const item = list.locator(':scope > li').filter({ hasText: reason.title });
    await expect(item.locator('.review-status')).toHaveText("Can't keep");
    await expect(item.locator('.review-problem')).toHaveText(reason.problem);
  }
  const summary = page.locator('.review-cannot-keep');
  await expect(summary).toHaveText("4 pages and 1 file can't be kept, so this result can't be kept. Discard these changes, then hand the work to an agent again.");
  await expect(summary).toContainText("so this result can't be kept.");
  await expect(page.locator('.review-intro')).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^Keep/ })).toHaveCount(0);
  const discard = page.getByRole('button', { name: 'Discard these changes', exact: true });
  await expect(discard).toBeVisible();
  await expect(discard).toHaveCSS('color', await colour(page, 'bad'));
  await expect(discard).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const summaryBox = await summary.boundingBox();
  const discardBox = await discard.boundingBox();
  expect(summaryBox && discardBox && summaryBox.y + summaryBox.height <= discardBox.y).toBe(true);
  await checkScreen(page, 'cant-keep', { dark: true, dir: cantKeepShots });
  await discard.click();
  await expect(summary).toHaveCount(0);
  await page.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  expect(mock.kept).toBe(false);
  await expect.poll(() => mock.calls).toEqual(['review', 'discard']);
});

test('a review with no page Factory cannot keep shows no summary', async ({ page }) => {
  const mock = freshMock();
  mock.pages = mock.pages.filter((item) => !item.problem);
  await openResult(page, mock);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(page.locator('.review-cannot-keep')).toHaveCount(0);
});

test('a truncated review says so and gives the reason in plain words', async ({ page }) => {
  const mock = freshMock();
  mock.truncated = true;
  await openResult(page, mock);
  const note = page.getByText('Some of this review is left out.', { exact: false });
  await expect(note).toContainText(truncatedReason);
  await expectNoBannedNotebookWords(page);
});

test('Keep asks first, then keeps the result, names the changed pages and offers Restore the version before this', async ({ page }) => {
  const mock = keepableMock();
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await expect(page.getByText('Keep these changes in your notes. You can restore the version before this from History.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Yes, keep these changes', exact: true })).toBeFocused();
  expect(mock.calls).toEqual(['review']);
  await checkScreen(page, 'keep-confirm', { dir: reviewShots });
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeFocused();
  expect(mock.calls).toEqual(['review', 'keep']);
  // A kept page's name opens it in the notebook.
  const links = page.getByRole('list', { name: 'Changed pages', exact: true }).getByRole('heading');
  await expect(links.getByRole('link', { name: 'Questions for the builder', exact: true })).toHaveAttribute('href', '#notebook/house-plan/questions.md');
  await expect(links.getByRole('link', { name: 'Renovation plan', exact: true })).toHaveAttribute('href', '#notebook/house-plan/plan.md');
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
  await checkScreen(page, 'kept', { dir: reviewShots });
});

test('Keep refused because some pages changed names the pages, offers Discard, and keeps nothing', async ({ page }) => {
  const mock = keepableMock();
  mock.keep = {
    status: 409,
    code: 'notebook_changes_clash',
    message: "Some pages changed both in this notebook and in Factory's result, so the changes clash. Nothing was kept.",
    pages: ['pages/plan.md'],
  };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  const alert = page.locator('[data-message="error"]').filter({ hasText: 'Your pages changed while Factory was working' });
  await expect(alert).toContainText("Combine them into one page you can review, or discard Factory's changes.");
  await expect(alert.getByRole('link', { name: 'History for Renovation plan', exact: true })).toHaveAttribute('href', '#notebook/house-plan/plan.md/history');
  await expect(alert).toBeFocused();
  await expect(page.getByText('Nothing was kept')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
  await checkScreen(page, 'clash', { dir: reviewShots });
});

test('Keep refused because the result is already kept shows the server message and offers Restore', async ({ page }) => {
  const mock = keepableMock();
  mock.keep = { status: 409, code: 'result_kept', message: 'This result is already kept. Use Restore instead.' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('This result is already kept. Use Restore instead.');
  await expect(page.locator('[data-message="error"]')).toBeFocused();
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
});

test('Discard asks first, then removes the result with a notice', async ({ page }) => {
  const mock = freshMock();
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await expect(page.getByText("Discard these changes? This can't be undone.")).toBeVisible();
  expect(mock.calls).toEqual(['review']);
  await checkScreen(page, 'discard-confirm', { dir: reviewShots });
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  expect(mock.calls).toEqual(['review']);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toBeFocused();
  await page.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: discardedNotice })).toBeVisible();
  expect(mock.calls).toEqual(['review', 'discard']);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toHaveCount(0);
});

test('Discard after the result was kept shows the server message and offers Restore the version before this', async ({ page }) => {
  const mock = freshMock();
  mock.discard = { status: 409, code: 'result_kept', message: 'This result is already kept. Use Restore instead.' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('This result is already kept. Use Restore instead.');
  await expect(page.locator('[data-message="error"]')).toBeFocused();
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: discardedNotice })).toHaveCount(0);
});

test('Restore the version before this asks first, then restores the pages and says so', async ({ page }) => {
  const mock = freshMock();
  mock.kept = true;
  await openResult(page, mock);
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptStateNotice })).toBeVisible();
  await page.getByRole('button', { name: 'Restore the version before this', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Yes, restore it', exact: true })).toBeFocused();
  await expect(page.getByText("The pages this result changed go back to how they were before it was kept.")).toBeVisible();
  expect(mock.calls).toEqual(['review']);
  await page.getByRole('button', { name: 'Yes, restore it', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: restoredNotice })).toBeVisible();
  expect(mock.calls).toEqual(['review', 'restore-before']);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
});

test('Restore says when the ticket stays closed because another plan is open', async ({ page }) => {
  const mock = freshMock();
  mock.kept = true;
  await openResult(page, mock);
  await page.route('**/results/*/restore-before', route => route.fulfill({ json: { done: true, ticket_reopened: false, message: 'Pages restored. The ticket stayed closed because another plan is open.' } }));
  await page.getByRole('button', { name: 'Restore the version before this', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore it', exact: true }).click();
  await expect(page.getByText('The ticket stayed closed because another plan is open.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toHaveCount(0);
});

test('Restore refused because a page changed lists the pages and links each one to its History', async ({ page }) => {
  const mock = freshMock();
  mock.kept = true;
  mock.restore = {
    status: 409,
    code: 'notebook_pages_changed',
    message: 'These pages changed after this result was kept, so nothing was restored. Open History on each page to choose a version.',
    pages: ['pages/plan.md'],
  };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Restore the version before this', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore it', exact: true }).click();
  const alert = page.locator('[data-message="error"]').filter({ hasText: staleMessage });
  await expect(alert).toBeVisible();
  await expect(alert).toBeFocused();
  await expect(alert.getByRole('link', { name: 'Open History for Renovation plan', exact: true })).toHaveAttribute('href', '#notebook/house-plan/plan.md/history');
  await expect(page.locator('[data-message="note"]').filter({ hasText: restoredNotice })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
  await checkScreen(page, 'restore-before-refused', { dir: reviewShots });
});

test('a result that is no longer saved says so in plain words', async ({ page }) => {
  const mock = freshMock();
  mock.gone = true;
  await openResult(page, mock);
  await expect(page.getByText(goneMessage, { exact: true })).toBeVisible();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
});

for (const restore of [false, true]) {
  test('Keep finishes the ticket and ' + (restore ? 'Restore' : 'Undo') + ' reopens it', async ({ page }) => {
    // Stop the five-second poll. The actions themselves must update both views.
    await page.clock.install({ time: new Date(created) });
    await page.clock.pauseAt(new Date(Date.parse(created) + 60000));
    await openThread(page, (await fixture()).submitterToken, keepableMock());
    const review = page.locator('.thread-result');
    const status = review.locator('.status-chip').first();
    const card = (lane: string) => page.locator(`[data-lane="${lane}"] [data-thread-id="${askThread}"]`);
    await expect(status).toContainText('Ready to review');
    await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
    await review.getByRole('button', { name: 'Yes, keep these changes' }).click();
    await expect(status).toContainText('Done');
    await expect(card('done')).toHaveCount(1);
    if (restore) {
      await review.getByRole('button', { name: 'Restore the version before this' }).click();
      await review.getByRole('button', { name: 'Yes, restore it' }).click();
    } else {
      const ticket = page.getByRole('dialog', { name: 'Ticket review' });
      const undo = ticket.getByRole('button', { name: 'Undo', exact: true });
      const clear = async () => {
        await expect(undo).toBeInViewport({ ratio: 1 });
        expect(await ticket.locator('.action-toast').evaluate(node => window.innerHeight - node.getBoundingClientRect().bottom), 'the message stays at the foot of the window').toBeLessThan(40);
        const link = (await review.getByRole('link', { name: 'Open this review on its own page' }).boundingBox())!;
        const button = (await undo.boundingBox())!;
        expect(button.x + button.width <= link.x || link.x + link.width <= button.x ||
          button.y + button.height <= link.y || link.y + link.height <= button.y, 'Undo clears the review link').toBe(true);
      };
      await expect(ticket.locator('.action-toast [data-outcome]')).toBeFocused();
      await clear();
      await oldContainers(page);
      await page.setViewportSize({ width: 1180, height: 440 });
      await ticket.evaluate(node => { node.scrollTop = 0; });
      await clear();
      expect(await ticket.evaluate(node => { node.scrollTop = node.scrollHeight; return node.scrollTop; })).toBeGreaterThan(0);
      await clear();
      await undo.click();
    }
    await expect(status).toContainText('Ready to review');
    await expect(card('finished')).toHaveCount(1);
  });
}

test('a ticket that stays open after Keep offers Complete', async ({ page }) => {
  await openThread(page, (await fixture()).submitterToken, { ...keepableMock(), open: true });
  const review = page.locator('.thread-result');
  const complete = review.getByRole('button', { name: 'Complete', exact: true });
  await expect(review.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(complete).toHaveCount(0);
  await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await review.getByRole('button', { name: 'Yes, keep these changes' }).click();
  await complete.click();
  await expect(review.locator('.status-chip').first()).toContainText('Done');
  await expect(complete).toHaveCount(0);
});

test('a submitter can review their own hand-off and choose Keep or Discard', async ({ page }) => {
  const mock = keepableMock();
  const runtime = await fixture();
  await openThread(page, runtime.submitterToken, mock);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(review.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(review.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
  await checkScreen(page, 'submitter-view', { tap: false, scope: '.thread-result', dir: reviewShots });
});

test('an operator sees the review on the request, and can open it on its own page', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  await openThread(page, runtime.token, mock);
  const review = page.locator('.thread-result');
  await expect(review.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toBeVisible();
  await expect(review.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li')).toHaveCount(4);
  await expect(review.getByRole('heading', { name: 'What changed', exact: true })).toHaveCount(0);
  await expect(review.getByText('Details', { exact: true })).toHaveCount(1);
  await expect(review.getByRole('heading', { name: 'How it was checked', exact: true })).toHaveCount(0);
  await review.getByRole('link', { name: 'Open this review on its own page', exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`#notebook/house-plan/result/${jobID}$`));
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  await expectNoBannedNotebookWords(page);
});

for (const applied of [false, true]) {
  test(`a code project job shows its folder result with ${applied ? 'Undo once applied' : 'Approve before it is applied'}, and no notebook review`, async ({ page }) => {
    const mock = freshMock();
    const runtime = await fixture();
    const codeJob = {
      id: 'code-job-1',
      status: 'succeeded',
      created_at: created,
      updated_at: created,
      specification: { repository: 'site', task: 'Fix the contact form.' },
      reply: 'Fixed the contact form.',
      download: false,
      changes: [{ path: 'src/contact.js', added: 2, deleted: 1, preview: '@@ -1 +1,2 @@\n-old\n+new\n+more\n' }],
      verification: { checks: [], limitations: [] },
      folder_result: { project: 'site', branch: 'factory/code-job', can_approve: !applied, applied, undone: false },
    };
    await openThread(page, runtime.token, mock, codeJob);
    const thread = page.locator('.thread-result');
    await expect(thread.getByRole('img', { name: applied ? 'The changes are now in “site”.' : 'The changes are kept apart from “site” until someone approves them.', exact: true })).toBeVisible();
    await expect(thread.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(applied ? 0 : 1);
    await expect(thread.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(applied ? 1 : 0);
    await expect(thread.getByRole('heading', { name: 'Review', exact: true, level: 3 })).toHaveCount(0);
    expect(mock.calls).toEqual([]);
  });
}

test('Keep refused because the result was restored shows the server message and keeps nothing', async ({ page }) => {
  const mock = keepableMock();
  mock.keep = { status: 409, code: 'result_restored', message: 'This result was kept and then restored. Hand the work to an agent again to redo it.' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  const alert = page.locator('[data-message="error"]');
  await expect(alert).toHaveText(mock.keep.message);
  await expect(alert).toBeFocused();
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  expect(mock.calls).toEqual(['review', 'keep']);
});

test('Discard refused because the result was restored shows the server message and keeps nothing', async ({ page }) => {
  const mock = freshMock();
  mock.discard = { status: 409, code: 'result_restored', message: 'This result was kept and then restored. Hand the work to an agent again to redo it.' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText(mock.discard.message);
  await expect(page.locator('[data-message="error"]')).toBeFocused();
  expect(mock.calls).toEqual(['review', 'discard']);
});

test('Keep refused as unsupported shows the server message and offers Discard', async ({ page }) => {
  const mock = keepableMock();
  const message = "Factory can't keep this result. It changes files outside the notebook's pages, or a page Factory cannot read. Discard it instead.";
  mock.keep = { status: 422, code: 'result_unsupported', message };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText(message);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
});

test('Restore refused because the result is not kept shows the server message', async ({ page }) => {
  const mock = freshMock();
  mock.kept = true;
  mock.restore = { status: 409, code: 'result_not_kept', message: 'This result is not kept yet, so there is no earlier version to restore.' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Restore the version before this', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, restore it', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText(mock.restore.message);
  await expect(page.locator('[data-message="error"]')).toBeFocused();
});

test('Keep refused because the notebook is full shows the server message and keeps nothing', async ({ page }) => {
  const mock = keepableMock();
  mock.keep = { status: 409, code: 'notebook_full', message: 'This notebook is full (200 pages).' };
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText('This notebook is full (200 pages).');
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toHaveCount(0);
});

test('a review that fails to load says so and retries when asked', async ({ page }) => {
  const mock = keepableMock();
  mock.load = { status: 503, code: '', message: 'service unavailable' };
  await openResult(page, mock);
  await expect(page.locator('[data-message="error"]')).toHaveText(loadFailure);
  mock.load = undefined;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
});

test('an answer the page cannot read shows the plain load failure, not a raw error', async ({ page }) => {
  const mock = freshMock();
  mock.load = { status: 500, code: '', message: '<html>internal error</html>' };
  await openResult(page, mock);
  await expect(page.locator('[data-message="error"]')).toHaveText(loadFailure);
  await expect(page.getByText('internal error')).toHaveCount(0);
});

test('a double click on Yes, keep sends one request', async ({ page }) => {
  const mock = keepableMock();
  mock.delayMs = 400;
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).dblclick();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  expect(mock.calls.filter((call) => call === 'keep')).toHaveLength(1);
});

// A mixed result offers Keep of the pages that can be kept. It asks first and names the page left out, then keeps
// only the pages that can be kept as one version. The screenshots show the mixed review, the confirm panel and the
// result after Keep, in both colour schemes at both widths.
test('a mixed result offers Keep the pages that can be kept, asks first, and keeps only those pages', async ({ page }) => {
  const mock = freshMock();
  await openResult(page, mock);
  await checkScreen(page, 'mixed-before', { dark: true, dir: keepRestShots });
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: keepRestButton, exact: true }).click();
  await expect(page.getByText(keepRestAsk, { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: keepRestYes, exact: true })).toBeFocused();
  expect(mock.calls).toEqual(['review']);
  await checkScreen(page, 'mixed-confirm', { dark: true, dir: keepRestShots });
  await page.getByRole('button', { name: keepRestYes, exact: true }).click();
  const notice = page.locator('[data-message="note"]').filter({ hasText: keepRestNotice });
  await expect(notice).toBeVisible();
  await expect(notice).toBeFocused();
  expect(mock.calls).toEqual(['review', 'keep-rest']);
  expect(mock.kept).toBe(true);
  // A kept page's name opens it in the notebook.
  const links = page.getByRole('list', { name: 'Changed pages', exact: true }).getByRole('heading');
  await expect(links.getByRole('link')).toHaveCount(2);
  await expect(links.getByRole('link', { name: 'Questions for the builder', exact: true })).toHaveAttribute('href', '#notebook/house-plan/questions.md');
  await expect(links.getByRole('link', { name: 'Renovation plan', exact: true })).toHaveAttribute('href', '#notebook/house-plan/plan.md');
  await expect(links.getByRole('link', { name: 'Shared links', exact: true })).toHaveCount(0);
  const left = page.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li').filter({ hasText: 'Shared links' });
  await expect(left.locator('.review-status')).toHaveText('Left out');
  await expect(page.locator('.review-problem')).toHaveCount(0);
  await expect(page.getByRole('button', { name: keepRestButton, exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
  await checkScreen(page, 'mixed-kept', { dark: true, dir: keepRestShots });
  await page.setViewportSize({ width: 390, height: 844 });
  for (const link of await links.getByRole('link').all()) {
    const box = (await link.boundingBox())!;
    expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
  }
});

// A page is a page whatever a person calls it, so its title and its own problem show, not its path.
test('a review treats a page with a human name as a page', async ({ page }) => {
  const mock = keepableMock();
  mock.pages.push({ path: 'pages/Opening hours.md', title: 'Opening hours', status: 'added', problem: 'Another page already has this name, or one that differs only in capital letters or accents. Discard these changes, then assign the work again and ask for another name.', regions: [] });
  await openResult(page, mock);
  const added = page.getByRole('list', { name: 'Changed pages', exact: true }).locator(':scope > li').filter({ hasText: 'Opening hours' });
  await expect(added.locator('.review-problem')).toHaveText('Another page already has this name, or one that differs only in capital letters or accents. It will be left out if you keep the rest.');
  await expect(page.locator('.review-cannot-keep')).toHaveText("1 page can't be kept (Opening hours), so it will be left out if you keep the rest. The other 3 pages can be kept.");
});

// A file outside your notes is left out like a page with a problem. The review names it by its path, says
// why it can't be kept, and offers Keep of the pages that can be kept; the kept view says what was left out. The
// screenshots show the review before Keep, in both colour schemes at both widths.
test('a mixed result with a file outside pages/ keeps the pages that can be kept and leaves the file out', async ({ page }) => {
  const mock = freshMock();
  // The server titles a file outside the pages from its name, as it does a page; the review shows its path instead.
  mock.pages.push({ path: 'notes.txt', title: 'Notes.txt', status: 'added', problem: cantKeepSentences.outside, regions: [] });
  mock.keep = { status: 422, code: 'result_unsupported', message: keepRefusedUnsupported };
  await openResult(page, mock);
  await expect(page.locator('.review-cannot-keep')).toHaveText("1 page and 1 file can't be kept (Shared links and notes.txt), so they will be left out if you keep the rest. The other 3 pages can be kept.");
  const changed = page.getByRole('list', { name: 'Changed pages', exact: true });
  const outside = changed.locator(':scope > li').filter({ has: page.getByRole('heading', { name: 'notes.txt', exact: true }) });
  await expect(outside.locator('.review-status')).toHaveText('Will be left out');
  await expect(outside.locator('.review-problem')).toHaveText("This file is outside your notes, so Factory can't keep it. It will be left out if you keep the rest.");
  await expect(changed.getByRole('heading', { name: 'Notes.txt', exact: true })).toHaveCount(0);
  const link = changed.locator(':scope > li').filter({ hasText: 'Shared links' });
  await expect(link.locator('.review-problem')).toHaveText(keepRestLeftOut);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toHaveCSS('color', await colour(page, 'bad'));
  await checkScreen(page, 'outside-before', { dark: true, dir: keepRestShots });
  await page.getByRole('button', { name: keepRestButton, exact: true }).click();
  await expect(page.getByText("Keep the 3 pages that can be kept? Shared links and notes.txt can't be kept, so they are left out and not changed. You can restore the version before this from History.", { exact: true })).toBeVisible();
  await page.getByRole('button', { name: keepRestYes, exact: true }).click();
  const notice = page.locator('[data-message="note"]').filter({ hasText: 'Kept 3 pages. Shared links and notes.txt were left out, so they are not in your notes.' });
  await expect(notice).toBeVisible();
  await expect(notice).toBeFocused();
  expect(mock.calls).toEqual(['review', 'keep-rest']);
  expect(mock.kept).toBe(true);
  await expect(outside.locator('.review-status')).toHaveText('Left out');
  await expect(page.locator('.review-problem')).toHaveCount(0);
  // A kept page's name opens it in the notebook.
  const links = page.getByRole('list', { name: 'Changed pages', exact: true }).getByRole('heading');
  await expect(links.getByRole('link')).toHaveCount(2);
  await expect(links.getByRole('link', { name: 'notes.txt' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Restore the version before this', exact: true })).toBeVisible();
});

// The server checks a Keep of the pages that can be kept again. A refusal shows its message and keeps nothing.
test('a mixed result that the server refuses to keep shows the message and keeps nothing', async ({ page }) => {
  const mock = freshMock();
  mock.keepSome = { status: 422, code: 'result_unsupported', message: keepRefusedUnsupported };
  await openResult(page, mock);
  await page.getByRole('button', { name: keepRestButton, exact: true }).click();
  await page.getByRole('button', { name: keepRestYes, exact: true }).click();
  await expect(page.locator('[data-message="error"]')).toHaveText(keepRefusedUnsupported);
  expect(mock.kept).toBe(false);
  expect(mock.calls).toEqual(['review', 'keep-rest']);
  await expect(page.getByRole('button', { name: keepRestButton, exact: true })).toBeVisible();
});

// askRoutes answers the follow-up route of the review's Thread for one page.
async function askRoutes(page: Page, mock: Mock) {
  await page.route(`**/ui/api/v1/threads/${askThread}/jobs`, (route) => serveAsk(route, mock));
}

const sandboxed = { agent: 'Claude Code', run: { service_label: 'Anthropic', isolation: 'sandbox' }, checks_skipped: true };

test('review names the agent and service and explains the skipped checks', async ({ page }) => {
  await openResult(page, { ...keepableMock(), trust: sandboxed });
  const line = page.locator('.review .trust-line');
  await expect(line.getByRole('img', { name: 'Claude Code' })).toBeVisible();
  await expect(line).toContainText('Anthropic');
  await expect(line.getByRole('img', { name: 'Sandboxed on your server', exact: true })).toBeVisible();
  await expect(page.locator('.review .check-mark')).toHaveText('No automatic checks');
  await expect(page.locator('.review')).not.toContainText(/passed/i);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    // Buttons fade between theme colours; check contrast only once the fade has finished.
    await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
  }
});

test('older reviews omit unknown run details', async ({ page }) => {
  await openResult(page, { ...keepableMock(), trust: { agent: 'Pi', checks_skipped: true } });
  const line = page.locator('.review .trust-line');
  await expect(line.getByRole('img', { name: 'Pi' })).toBeVisible();
  await expect(line).not.toContainText(/without a sandbox|Anthropic/i);
  await expect(page.locator('.review .run-place')).toHaveCount(0);
});

test('review decisions fit on the first phone screen before the end of the changes', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = keepableMock();
  // Keep the review longer than one screen even with compact spacing.
  mock.pages.splice(1, 0, ...['plumber', 'builder', 'painter', 'tiler', 'roofer', 'joiner', 'glazier', 'surveyor', 'plasterer']
    .map((trade) => ({ ...mock.pages[0], title: `Questions for the ${trade}`, path: `pages/${trade}.md` })));
  mock.handOffs = [reviewHandOff];
  mock.trust = sandboxed;
  await openResult(page, mock);
  await expect(page.locator('.trust-line')).toBeInViewport({ ratio: 1 });
  for (const name of ['Keep these changes', 'Discard these changes', 'Review options']) {
    await expect(page.getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 });
  }
  await expect(page.locator('.review-page').first().getByRole('heading').first()).toBeInViewport({ ratio: 1 });
  await expect(page.locator('.review-page').last()).not.toBeInViewport();
  await expect(page.locator('.phone-bar')).toBeHidden();
  await expect(page.locator('.selection-action')).toBeHidden();
  expect((await page.locator('.review-actions').boundingBox())!.height).toBeLessThanOrEqual(68);
});

test('the sticky bar leaves the last diff and decision panels visible on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = keepableMock();
  mock.handOffs = [reviewHandOff];
  await openResult(page, mock);
  const bar = page.locator('.review-actions');
  const ask = bar.getByRole('button', { name: 'Review options' });
  await expect(ask).toBeVisible();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  const last = page.locator('.review-page').last();
  await expect(last).toBeInViewport({ ratio: 1 });
  const top = (await bar.boundingBox())!.y;
  for (const content of [last, last.locator('.review-block').last()]) {
    const box = (await content.boundingBox())!;
    expect(box.y + box.height).toBeLessThanOrEqual(top);
  }
  for (const name of ['Keep these changes', 'Discard these changes']) {
    await bar.getByRole('button', { name }).click();
    const confirm = page.locator('.review-confirm');
    await expect(confirm).toBeInViewport({ ratio: 1 });
    await expect(bar).toBeHidden();
    await confirm.getByRole('button', { name: 'Cancel' }).click();
  }
  await ask.click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const form = page.getByRole('form', { name: 'Change this' });
  await expect(form).toBeInViewport({ ratio: 1 });
  const actions = (await bar.boundingBox())!;
  expect(actions.y + actions.height).toBeLessThanOrEqual((await form.boundingBox())!.y);
});

test('an operator can send back on an open result, and the change goes to the same Thread', async ({ page }) => {
  const mock = keepableMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  const ask = page.getByRole('button', { name: 'Change this', exact: true });
  await expect(ask).toBeVisible();
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await ask.click();
  const field = page.getByLabel('What should change?', { exact: true });
  await expect(field).toBeFocused();
  await field.fill(askInstruction);
  await checkScreen(page, 'ask-open', { shoot: askShotsOn, dir: askShots });
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await expect(page.getByLabel('What should change?', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
  expect(mock.asks).toHaveLength(1);
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
  expect(mock.asks[0].key).not.toBe('');
  await checkScreen(page, 'ask-sent', { shoot: askShotsOn, dir: askShots });
});

test('Cancel closes the change form and returns focus to Change this', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.getByLabel('What should change?', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toBeFocused();
  expect(mock.asks).toHaveLength(0);
});

test('a refused change keeps its text, and an identical retry reuses the same Idempotency-Key', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  mock.ask = { status: 503, code: 'queue_full', message: 'Job queue is full.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const field = page.getByLabel('What should change?', { exact: true });
  await field.fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Job queue is full.' })).toBeVisible();
  await expect(field).toHaveValue(askInstruction);
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
  delete mock.ask;
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks).toHaveLength(2);
  expect(mock.asks[1].key).toBe(mock.asks[0].key);
  expect(mock.asks[1].body).toEqual(mock.asks[0].body);
});

test('a result that is kept no longer offers Change this', async ({ page }) => {
  const mock = keepableMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  expect(mock.asks).toHaveLength(0);
});

test('the review on a request offers Change this to the operator', async ({ page }) => {
  const mock = freshMock();
  const runtime = await fixture();
  await askRoutes(page, mock);
  await openThread(page, runtime.token, mock);
  const review = page.locator('.thread-result');
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await review.locator('.review-actions').getByRole('button', { name: 'Change this', exact: true }).click();
  await review.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await review.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(review.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
});

test('a submitter can send back on their own request review', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  const runtime = await fixture();
  await askRoutes(page, mock);
  await openThread(page, runtime.submitterToken, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.locator('.thread-result .review-actions').getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  expect(mock.asks[0].body).toEqual({ repository: 'house-plan', task: askInstruction });
});

test('a follow-up refused because the request is finished says so in plain words and keeps the text', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  mock.ask = { status: 409, code: 'thread_closed', message: 'Thread is already completed.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  const field = page.getByLabel('What should change?', { exact: true });
  await field.fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: finishedWords })).toBeVisible();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Thread' })).toHaveCount(0);
  await expect(field).toHaveValue(askInstruction);
  expect(mock.asks).toHaveLength(1);
});

test('Keep after a sent change shows no Sent line, and reopening the form clears it', async ({ page }) => {
  const mock = keepableMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: keptNotice })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
  await expect(page.getByText(askSent, { exact: false })).toHaveCount(0);
});

test('reopening Change this after a sent change clears the Sent line', async ({ page }) => {
  const mock = freshMock();
  mock.handOffs = [reviewHandOff];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await page.getByLabel('What should change?', { exact: true }).fill(askInstruction);
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toBeVisible();
  await page.getByRole('button', { name: 'Review options', exact: true }).click();
  await page.getByRole('button', { name: 'Change this', exact: true }).click();
  await expect(page.getByLabel('What should change?', { exact: true })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: askSent })).toHaveCount(0);
});

test('a result with no matching hand-off in the hand-off list offers no Change this, and Keep still works', async ({ page }) => {
  const mock = keepableMock();
  mock.handOffs = [{ ...reviewHandOff, job_id: 'other-job-9' }];
  await askRoutes(page, mock);
  await openResult(page, mock);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  expect(mock.asks).toHaveLength(0);
});

test('a failed hand-off lookup offers no Change this, and the review still loads', async ({ page }) => {
  const mock = keepableMock();
  mock.working = { status: 503, code: 'working_unavailable', message: 'Could not read what is being worked on. Try again.' };
  await askRoutes(page, mock);
  await openResult(page, mock);
  await expect(page.getByRole('button', { name: 'Review options', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  expect(mock.asks).toHaveLength(0);
});
