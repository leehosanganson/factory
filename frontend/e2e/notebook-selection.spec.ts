import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';
import { expectNoBannedNotebookWords } from './notebook-wording.js';

// Delegating work on a highlighted part of a notebook page, against mocked routes. The request names the
// highlight, its place in the page and what the agent should start with.
const pageText = '# Renovation plan\n\nThe kitchen needs new cabinets.\n\nThe bathroom can wait.';
const highlighted = 'The kitchen needs new cabinets.';
const instruction = 'Turn this into a shopping list.';
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const actionName = 'Hand this to an agent';
const sendName = 'Send to the agent';
const shortenedNote = 'Shortened here. The full highlight is sent.';
const longNote = '(The highlight is longer than 4,000 characters, so only the first 4,000 are sent.)';
const selectionHelp = 'The highlighted words, your request and the notebook text are sent to the AI service.';

type Posted = { body: { repository: string; task: string }; key: string };

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

// mockFolder answers the notebook list and one page with the given text.
async function mockFolder(page: Page, content: string) {
  const info = { file: 'plan.md', title: 'Renovation plan', hash: sha(content), size: Buffer.byteLength(content), updated_at: created };
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: info, content } });
  });
}

// mockJobs records each admission. Failures, when given, are answered in order before the job is accepted.
async function mockJobs(page: Page, posted: Posted[], failures: number[] = []) {
  await page.route('**/ui/api/v1/jobs', async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push({ body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] ?? '' });
    const failure = failures[posted.length - 1];
    if (failure) return route.fulfill({ status: failure, json: { error: { code: 'unavailable', message: 'Factory is not ready to start work yet.' } } });
    return route.fulfill({ status: 201, json: { job: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task: posted[posted.length - 1].body.task } } } });
  });
  await page.route('**/ui/api/v1/jobs/hand-job-1', (route) => route.fulfill({
    json: { id: 'hand-job-1', status: 'queued', created_at: created, updated_at: created },
  }));
}

async function openPage(page: Page, content: string) {
  const runtime = await fixture();
  await mockFolder(page, content);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
}

// selectText selects the whole rendered block that contains the needle, as a drag across it would.
async function selectText(page: Page, needle: string) {
  await page.evaluate((text) => {
    const block = Array.from(document.querySelectorAll<HTMLElement>('.page-body p, .page-body li')).find((element) => element.textContent?.includes(text));
    if (!block) throw new Error(`no block holds ${text}`);
    const range = document.createRange();
    range.selectNodeContents(block);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);
  }, needle);
}

function action(page: Page) {
  return page.getByRole('button', { name: actionName, exact: true });
}

function selectionForm(page: Page) {
  return page.getByRole('form', { name: 'Hand this to an agent', exact: true });
}

// expectedRequest is the whole request the dashboard builds for one highlight, so every part is checked at once.
function expectedRequest(quote: string, lines: string, hash = sha(pageText)) {
  return [
    instruction,
    '',
    'Page: Renovation plan',
    'Path: pages/plan.md',
    `Page version: ${hash}`,
    `Source lines: ${lines}`,
    '',
    'Highlighted words, as shown on the page and quoted exactly:',
    `> ${quote}`,
    '',
    'Start with the highlighted part. You may read any page in this notebook. Edit other pages only if the work needs it.',
  ].join('\n');
}

test('a mouse selection on the page shows the action, and a plain click hides it again', async ({ page }) => {
  await openPage(page, pageText);
  await page.locator('.page-body p', { hasText: highlighted }).click({ clickCount: 3 });
  await expect(action(page)).toBeVisible();
  await expect(page.locator('.selection-action')).toContainText(highlighted);
  await page.locator('.page-body p', { hasText: 'bathroom' }).click();
  await expect(action(page)).toHaveCount(0);
});

test('an empty selection and a selection outside the page body do not show the action', async ({ page }) => {
  await openPage(page, pageText);
  await page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 }).click({ clickCount: 3 });
  await expect(action(page)).toHaveCount(0);
  await page.locator('.page-body p', { hasText: highlighted }).click();
  await expect(action(page)).toHaveCount(0);
});

test('the request names the instruction, page, path, exact quote, source lines and guidance', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await action(page).click();
  const form = selectionForm(page);
  await expect(form.getByRole('heading', { name: 'Hand this to an agent', exact: true, level: 2 })).toBeVisible();
  await expect(form.getByText('Highlighted words', { exact: true })).toBeVisible();
  await expect(form.locator('blockquote')).toHaveText(highlighted);
  await expect(form.getByLabel('What should the agent do with this part?')).toBeVisible();
  await expect(form.locator('#hand-off-help')).toContainText(selectionHelp);
  await form.getByLabel('What should the agent do with this part?').fill(instruction);
  await form.getByRole('button', { name: sendName, exact: true }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted).toHaveLength(1);
  expect(posted[0].body).toEqual({ repository: 'house-plan', task: expectedRequest(highlighted, '3-3') });
  expect(posted[0].key).toMatch(/^[0-9a-f-]{36}$/);
});

test('a long highlight is shown shortened, and the request says it was cut at 4,000 characters', async ({ page }) => {
  const long = 'word '.repeat(1000).trim();
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, `# Renovation plan\n\n${long}`);
  await selectText(page, 'word word');
  await action(page).click();
  const form = selectionForm(page);
  await expect(form.locator('blockquote')).toHaveText(`${long.slice(0, 240)}…`);
  await expect(form.getByText(shortenedNote, { exact: true })).toBeVisible();
  await expect(form.getByText('The highlight is longer than 4,000 characters, so only the first 4,000 are sent.', { exact: true })).toBeVisible();
  await form.getByLabel('What should the agent do with this part?').fill(instruction);
  await form.getByRole('button', { name: sendName, exact: true }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  const quote = posted[0].body.task.split('\n').find((line) => line.startsWith('> '));
  expect(quote).toBe(`> ${long.slice(0, 4000)}`);
  expect(posted[0].body.task).toContain(longNote);
});

test('the keyboard reaches the action right after the page tools, and the form takes the text', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await page.getByRole('button', { name: 'Hand to an agent', exact: true }).focus();
  await page.keyboard.press('Tab');
  await expect(action(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('What should the agent do with this part?')).toBeFocused();
  await page.keyboard.type(instruction);
  await page.keyboard.press('Tab');
  await expect(selectionForm(page).getByRole('button', { name: sendName, exact: true })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted).toHaveLength(1);
  expect(posted[0].body.task).toBe(expectedRequest(highlighted, '3-3'));
});

test.describe('on a 390px phone with touch', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });

  test('a tap on the action opens the selection form with the highlight', async ({ page }) => {
    const posted: Posted[] = [];
    await mockJobs(page, posted);
    await openPage(page, pageText);
    await selectText(page, highlighted);
    await expect(action(page)).toBeVisible();
    await action(page).tap();
    const form = selectionForm(page);
    await expect(form.locator('blockquote')).toHaveText(highlighted);
    await form.getByLabel('What should the agent do with this part?').fill(instruction);
    await form.getByRole('button', { name: sendName, exact: true }).tap();
    await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
    expect(posted[0].body.task).toBe(expectedRequest(highlighted, '3-3'));
  });
});

test('clearing the selection returns the form to a whole-page hand-off, and the selection is gone', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await action(page).click();
  await selectionForm(page).getByRole('button', { name: 'Clear the selection', exact: true }).click();
  const form = page.getByRole('form', { name: 'Hand to an agent', exact: true });
  await expect(form.getByLabel('What should the agent do?')).toBeVisible();
  await expect(form.locator('blockquote')).toHaveCount(0);
  await expect(page.locator('#hand-off-help')).toContainText('The agent may read the whole notebook.');
  expect(await page.evaluate(() => window.getSelection()?.isCollapsed)).toBe(true);
  await form.getByLabel('What should the agent do?').fill(instruction);
  await form.getByRole('button', { name: sendName, exact: true }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted[0].body).toEqual({ repository: 'house-plan', task: instruction });
});

test('a retried selection hand-off sends the same idempotency key, so a lost reply cannot queue a second job', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted, [503]);
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await action(page).click();
  const form = selectionForm(page);
  await form.getByLabel('What should the agent do with this part?').fill(instruction);
  const send = form.getByRole('button', { name: sendName, exact: true });
  await send.click();
  await expect(page.getByRole('alert')).toHaveText('Factory is not ready to start work yet.');
  await send.click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  expect(posted).toHaveLength(2);
  expect(posted[1].key).toBe(posted[0].key);
  expect(posted[0].key).toMatch(/^[0-9a-f-]{36}$/);
  expect(posted[1].body).toEqual(posted[0].body);
});

test('editing a page hides the selection action, so the editor is unchanged', async ({ page }) => {
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await expect(action(page)).toBeVisible();
  await page.getByRole('button', { name: 'Edit page', exact: true }).click();
  await expect(page.getByLabel('Page text')).toBeVisible();
  await expect(action(page)).toHaveCount(0);
});

test('the selection screens pass the layout, tap target and wording checks at both widths', async ({ page }) => {
  const posted: Posted[] = [];
  await mockJobs(page, posted);
  await openPage(page, pageText);
  await selectText(page, highlighted);
  await checkScreen(page, 'selection-action');
  await action(page).click();
  await checkScreen(page, 'selection-form');
  await selectionForm(page).getByLabel('What should the agent do with this part?').fill(instruction);
  await selectionForm(page).getByRole('button', { name: sendName, exact: true }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent', exact: true })).toBeVisible();
  await checkScreen(page, 'selection-sent');
  await expectNoBannedNotebookWords(page);
});

test('the long highlight form passes the layout, tap target and wording checks at both widths', async ({ page }) => {
  const long = 'word '.repeat(1000).trim();
  await mockJobs(page, []);
  await openPage(page, `# Renovation plan\n\n${long}`);
  await selectText(page, 'word word');
  await action(page).click();
  await checkScreen(page, 'selection-form-long');
});
