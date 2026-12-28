import { colour } from './colours.js';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { checkScreen } from './notebook-screens.js';

// Combining a clashing result, and the hand choices, against mocked routes. The mock answers with the same
// status codes and error codes the server sends, keeps the combine job's status, and records each request's
// Idempotency-Key, so a test can see how many requests were sent.
const jobID = 'review-job-1';
const combineJobID = 'combine-job-1';
const reviewHash = `#notebook/house-plan/result/${jobID}`;
const combinedHash = `#notebook/house-plan/result/${combineJobID}`;
const task = 'Add the builder questions and the kitchen sink to the plan.';
const shots = resolve(process.cwd(), '..', '.local', 'notebooks-f2');
const combineStarting = "Combining your changes with Factory's…";
const combinedWords = "This combines your changes with Factory's.";
const limitWords = 'Factory has tried to combine these twice.';
const failedWords = "Factory couldn't combine these pages. Choose what to keep:";
const supersededWords = 'A combined version of this result is already kept, so this result is done.';
const mineNotice = "Kept your pages. Factory's changes are not in your notes.";
const releasedMessage = 'A combined version of this result was restored, so its changes are not in the notebook. Discard this result to remove it.';
const noClashMessage = 'These changes no longer clash. Keep them instead.';

type Refusal = { status: number; code: string; message: string; pages?: string[] };
type Mock = {
  calls: string[];
  keys: Record<string, string[]>;
  bodies: string[];
  clash: boolean;
  combine?: Refusal;
  choose?: Refusal;
  combineStatus: 'queued' | 'running' | 'succeeded' | 'failed';
  // combining is set once a combine request is accepted, as the server then names the pending job on the review.
  combining?: boolean;
  delayMs?: number;
  keep?: Refusal;
};

function freshMock(): Mock {
  return { calls: [], keys: {}, bodies: [], clash: true, combineStatus: 'running' };
}

const changedPage = {
  path: 'pages/plan.md',
  title: 'Renovation plan',
  status: 'changed',
  regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before: 'The kitchen needs new cabinets.', after: 'The kitchen needs new cabinets and a sink.' }],
};

function reviewFor(id: string) {
  return id === combineJobID
    ? { kept: false, pages: [changedPage], truncated: false, combined: { request: task } }
    : { kept: false, pages: [changedPage], truncated: false };
}

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

function record(mock: Mock, action: string, route: Route) {
  mock.calls.push(action);
  const key = route.request().headers()['idempotency-key'];
  if (key) (mock.keys[action] ??= []).push(key);
}

// serveNotebook answers the review, the Keep, Combine and choice routes for the two results.
async function serveNotebook(route: Route, mock: Mock) {
  const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
  const parts = path.split('/').filter(Boolean).map((part) => decodeURIComponent(part));
  if (parts[0] !== 'house-plan' || parts[1] !== 'results' || (parts[2] !== jobID && parts[2] !== combineJobID)) {
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This result is not in this notebook.' } } });
  }
  const id = parts[2];
  const action = parts[3] ?? '';
  if (action === '') {
    mock.calls.push('review');
    const pending = mock.combining && id === jobID && (mock.combineStatus === 'queued' || mock.combineStatus === 'running');
    return route.fulfill({ json: pending ? { ...reviewFor(id), combine_job: combineJobID } : reviewFor(id) });
  }
  record(mock, action, route);
  mock.bodies.push(route.request().postData() ?? '');
  if (mock.delayMs) await new Promise((resolve) => setTimeout(resolve, mock.delayMs));
  if (action === 'keep') {
    if (mock.keep) return route.fulfill({ status: mock.keep.status, json: { error: { code: mock.keep.code, message: mock.keep.message } } });
    if (mock.clash) return route.fulfill({ status: 409, json: { error: { code: 'notebook_changes_clash', message: 'Some pages changed since the agent started.', pages: ['pages/plan.md'] } } });
    return route.fulfill({ json: { done: true } });
  }
  if (action === 'combine') {
    if (mock.combine) return route.fulfill({ status: mock.combine.status, json: { error: { code: mock.combine.code, message: mock.combine.message } } });
    mock.combining = true;
    return route.fulfill({ status: 202, json: { job: { id: combineJobID, status: 'queued' }, replayed: false, links: { self: `/v1/jobs/${combineJobID}` } } });
  }
  if (action === 'choose') {
    if (mock.choose) return route.fulfill({ status: mock.choose.status, json: { error: { code: mock.choose.code, message: mock.choose.message } } });
    return route.fulfill({ json: { done: true } });
  }
  if (action === 'discard') return route.fulfill({ json: { done: true } });
  return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
}

// openReview signs in and opens the review at the given hash.
async function openReview(page: Page, mock: Mock, hash = reviewHash) {
  const runtime = await fixture();
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => serveNotebook(route, mock));
  await page.route(`**/ui/api/v1/jobs/${combineJobID}`, (route) => route.fulfill({ json: { id: combineJobID, status: mock.combineStatus } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate((target) => { window.location.hash = target; }, hash);
  await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
}

// clashed opens the review and tries Keep, which the mock refuses as a clash, so Combine is offered.
async function clashed(page: Page, mock: Mock) {
  await openReview(page, mock);
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Combine the changes', exact: true })).toBeVisible();
  await checkScreen(page, 'clash-combine', { dir: shots });
}

async function expectAxeClean(page: Page) {
  const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(results.violations).toEqual([]);
}

test('Combine the changes asks first, sends one combine with a key, and then links to the combined review', async ({ page: browser }) => {
  const mock = freshMock();
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Yes, combine the changes', exact: true })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'combine')).toHaveLength(0);
  await checkScreen(browser, 'combine-confirm', { dir: shots, tap: true });
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: combineStarting })).toBeVisible();
  expect(mock.keys.combine).toHaveLength(1);
  await checkScreen(browser, 'combining', { dir: shots });
  await expectAxeClean(browser);
  mock.combineStatus = 'succeeded';
  const link = browser.getByRole('link', { name: 'Review the combined changes', exact: true });
  await expect(link).toHaveAttribute('href', combinedHash, { timeout: 10000 });
  await link.click();
  await expect(browser.getByText(combinedWords, { exact: true })).toBeVisible();
  await expect(browser.getByText(`Original ticket: “${task}”`, { exact: true })).toBeVisible();
  await checkScreen(browser, 'combined-review', { dir: shots });
  await expectAxeClean(browser);
});

test('a reload during a combine keeps the combining state and does not offer the clash again', async ({ page: browser }) => {
  const mock = freshMock();
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: combineStarting })).toBeVisible();
  await reopen(browser);
  await expect(browser.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: combineStarting })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Combine the changes', exact: true })).toHaveCount(0);
  expect(mock.keys.combine).toHaveLength(1);
  mock.combineStatus = 'succeeded';
  const link = browser.getByRole('link', { name: 'Review the combined changes', exact: true });
  await expect(link).toHaveAttribute('href', combinedHash, { timeout: 10000 });
});

test('a combine that Factory refuses at its limit offers the hand choices, and Keep mine settles the result', async ({ page: browser }) => {
  const mock = freshMock();
  mock.combine = { status: 409, code: 'combine_limit', message: 'Factory has already combined these changes twice.' };
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.getByText(limitWords, { exact: true })).toBeVisible();
  for (const label of ['Keep mine', "Use Factory's", 'Keep both', 'Discard these changes']) {
    await expect(browser.getByRole('button', { name: label, exact: true })).toBeVisible();
  }
  await checkScreen(browser, 'hand-choices', { dir: shots });
  await expectAxeClean(browser);
  await browser.setViewportSize({ width: 390, height: 844 });
  const discard = browser.getByRole('button', { name: 'Discard these changes', exact: true });
  expect((await discard.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await browser.mouse.move(0, 0);
  await expect(discard).toHaveCSS('color', await colour(browser, 'bad'));
  await expect(discard).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await expect(browser.getByRole('button', { name: 'Keep mine', exact: true })).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await browser.getByRole('button', { name: 'Keep mine', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Yes, keep mine', exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Yes, keep mine', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: mineNotice })).toBeFocused();
  expect(mock.bodies.filter((body) => body.includes('"choice":"mine"'))).toHaveLength(1);
  await expect(browser.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
});

test('a combine that fails leaves the hand choices, and Cancel returns focus to the choice that was opened', async ({ page: browser }) => {
  const mock = freshMock();
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  mock.combineStatus = 'failed';
  await expect(browser.getByText(failedWords, { exact: true })).toBeVisible({ timeout: 10000 });
  await browser.getByRole('button', { name: "Use Factory's", exact: true }).click();
  await browser.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(browser.getByRole('button', { name: "Use Factory's", exact: true })).toBeFocused();
  expect(mock.bodies.filter((body) => body.includes('"choice"'))).toHaveLength(0);
  await browser.getByRole('button', { name: 'Keep both', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, keep both', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: 'Kept both versions.' })).toBeVisible();
});

test('a second click on Yes while Combine is starting sends one request', async ({ page: browser }) => {
  const mock = freshMock();
  mock.delayMs = 500;
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  const yes = browser.getByRole('button', { name: 'Yes, combine the changes', exact: true });
  await yes.dblclick();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: combineStarting })).toBeVisible();
  expect(mock.keys.combine).toHaveLength(1);
  expect(mock.calls.filter((call) => call === 'combine')).toHaveLength(1);
});

// atLimit opens the clash and combines, which the mock refuses at the limit, so the hand choices are offered.
async function atLimit(page: Page, mock: Mock) {
  mock.combine = { status: 409, code: 'combine_limit', message: 'Factory has already combined these changes twice.' };
  await clashed(page, mock);
  await page.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(page.getByText(limitWords, { exact: true })).toBeVisible();
}

test('Use Factory\'s asks first, sends one choose with the factory choice, and says the result is kept', async ({ page: browser }) => {
  const mock = freshMock();
  await atLimit(browser, mock);
  await browser.getByRole('button', { name: "Use Factory's", exact: true }).click();
  await expect(browser.getByRole('button', { name: "Yes, use Factory's", exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(browser.getByRole('button', { name: "Use Factory's", exact: true })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'choose')).toHaveLength(0);
  await browser.getByRole('button', { name: "Use Factory's", exact: true }).click();
  await browser.getByRole('button', { name: "Yes, use Factory's", exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: "Kept. Factory's version of the pages you both changed is now in your notes." })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'choose')).toHaveLength(1);
  expect(mock.keys.choose).toHaveLength(1);
  expect(mock.bodies.filter((body) => body === '{"choice":"factory"}')).toHaveLength(1);
  await expect(browser.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Keep mine', exact: true })).toHaveCount(0);
});

test('Keep both asks first, sends one choose with the both choice, and says both versions are kept', async ({ page: browser }) => {
  const mock = freshMock();
  await atLimit(browser, mock);
  await browser.getByRole('button', { name: 'Keep both', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Yes, keep both', exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Keep both', exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Keep both', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, keep both', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: 'Kept both versions. Each page you both changed has your text, then Factory' })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'choose')).toHaveLength(1);
  expect(mock.bodies.filter((body) => body === '{"choice":"both"}')).toHaveLength(1);
});

test('Discard from the hand choices asks first, then removes the result and says so', async ({ page: browser }) => {
  const mock = freshMock();
  await atLimit(browser, mock);
  await browser.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Yes, discard these changes', exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Discard these changes', exact: true })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'discard')).toHaveLength(0);
  await browser.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: 'Discarded. These changes are not in your notes.' })).toBeFocused();
  expect(mock.calls.filter((call) => call === 'discard')).toHaveLength(1);
});

test('a result that was released says so, and Discard stays available', async ({ page: browser }) => {
  const mock = freshMock();
  mock.keep = { status: 409, code: 'result_released', message: releasedMessage };
  await openReview(browser, mock);
  await browser.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(browser.locator('[data-message="error"]').filter({ hasText: releasedMessage })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Combine the changes', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
});

test('Combine refused because the changes no longer clash says so and offers Keep again', async ({ page: browser }) => {
  const mock = freshMock();
  mock.combine = { status: 409, code: 'notebook_no_clash', message: noClashMessage };
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.locator('[data-message="error"]').filter({ hasText: noClashMessage })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep these changes', exact: true })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Combine the changes', exact: true })).toHaveCount(0);
});

test('a combine on a result that is already kept says it is done, with no choices offered', async ({ page: browser }) => {
  const mock = freshMock();
  mock.combine = { status: 409, code: 'result_superseded', message: supersededWords };
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.locator('[data-message="error"]').filter({ hasText: supersededWords })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep mine', exact: true })).toHaveCount(0);
});

test('Keep both that would make a page too long says so, and the hand choices stay open', async ({ page: browser }) => {
  const mock = freshMock();
  mock.combine = { status: 409, code: 'combine_limit', message: 'Factory has already combined these changes twice.' };
  mock.choose = { status: 409, code: 'keep_both_too_long', message: 'Keeping both versions would make plan.md too long. Choose one version instead.' };
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.getByText(limitWords, { exact: true })).toBeVisible();
  await browser.getByRole('button', { name: 'Keep both', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, keep both', exact: true }).click();
  await expect(browser.locator('[data-message="error"]').filter({ hasText: mock.choose.message })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep both', exact: true })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep mine', exact: true })).toBeVisible();
  expect(mock.bodies.filter((body) => body.includes('"choice":"both"'))).toHaveLength(1);
});

test('a hand choice that finds its original settled says so, and Discard is still offered and works', async ({ page: browser }) => {
  const mock = freshMock();
  mock.combine = { status: 409, code: 'combine_limit', message: 'Factory has already combined these changes twice.' };
  mock.choose = { status: 409, code: 'result_settled_elsewhere', message: 'You already settled these changes another way.' };
  await clashed(browser, mock);
  await browser.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
  await expect(browser.getByText(limitWords, { exact: true })).toBeVisible();
  await browser.getByRole('button', { name: 'Keep mine', exact: true }).click();
  await browser.getByRole('button', { name: 'Yes, keep mine', exact: true }).click();
  await expect(browser.locator('[data-message="error"]').filter({ hasText: mock.choose.message })).toBeVisible();
  await expect(browser.getByRole('button', { name: 'Keep mine', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: "Use Factory's", exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Keep both', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Keep these changes', exact: true })).toHaveCount(0);
  await expect(browser.getByRole('button', { name: 'Combine the changes', exact: true })).toHaveCount(0);
  await browser.getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await expect(browser.getByRole('button', { name: 'Yes, discard these changes', exact: true })).toBeFocused();
  await browser.getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(browser.locator('[data-message="note"]').filter({ hasText: 'Discarded. These changes are not in your notes.' })).toBeVisible();
  expect(mock.calls.filter((call) => call === 'discard')).toHaveLength(1);
});
