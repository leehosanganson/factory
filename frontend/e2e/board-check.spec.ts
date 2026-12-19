import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A finished card that was not checked offers the request page's check follow-up on the board.
// The thread responses are the only mocked parts; the sign-in is the real runtime.
const checkRequestTask = 'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
const cardButton = 'Ask Factory to check this';
const created = '2026-01-01T12:00:00Z';
const ownID = 'board-check-own';
const failedID = 'board-check-failed';
const passedID = 'board-check-passed';
const teammateID = 'board-check-teammate';
const own = { id: ownID, title: 'Add a greeting to hello.txt', status: 'done', check: 'not_checked', created_at: created, updated_at: created, mine: true, project: 'fixture' };
const failed = { id: failedID, title: 'Fix the footer link', status: 'done', check: 'check_failed', created_at: created, updated_at: created, mine: true, project: 'fixture' };
const passed = { id: passedID, title: 'Rename the sample heading', status: 'done', check: 'passed', check_count: 2, created_at: created, updated_at: created, mine: true, project: 'fixture' };
const passedOne = { ...passed, id: 'board-check-passed-one', title: 'Fix the README typo', check_count: 1 };
const plain = { id: 'board-check-plain', title: 'Tidy the sample page', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' };
const teammate = { id: teammateID, title: 'Tighten the README wording', status: 'done', check: 'not_checked', created_at: created, updated_at: created, mine: false, project: 'fixture' };
const detail = (thread: typeof own) => ({
  thread,
  jobs: [{ id: `${thread.id}-job`, status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: thread.title }, verification: { checks: [] } }],
});

async function signIn(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }) {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await reopen(page);
}

// mockBoard serves the listing from rows(), so a test can change what the next refresh returns.
async function mockBoard(page: Page, rows: () => object[]) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: rows() } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({ json: { threads: [own, teammate], has_more: false } }));
  for (const thread of [own, failed]) await page.route(`**/ui/api/v1/threads/${thread.id}`, (route) => route.fulfill({ json: detail(thread) }));
}

const card = (page: Page, id: string) => page.locator('article.ticket').filter({ has: page.locator(`[data-thread-id="${id}"]`) });
const lane = (page: Page, id: string) => page.locator(`.ticket-lane[data-lane="${id}"]`);

test('the card sends the check follow-up without opening the request, then moves to Work', async ({ page }, testInfo) => {
  let sent = false;
  await mockBoard(page, () => [sent ? { ...own, status: 'in_progress', check: undefined } : own, passed]);
  let posts = 0;
  let postedBody: unknown = null;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route(`**/ui/api/v1/threads/${ownID}/jobs`, async (route: Route) => {
    posts++;
    postedBody = route.request().postDataJSON();
    await gate;
    sent = true;
    await route.fulfill({ status: 202, json: { thread: { ...own, status: 'in_progress' }, job: { id: 'board-check-followup', status: 'queued', created_at: created, updated_at: created }, replayed: false } });
  });
  await signIn(page, testInfo);

  const ownCard = card(page, ownID);
  await expect(lane(page, 'finished').locator(`[data-thread-id="${ownID}"]`)).toBeVisible();
  await expect(ownCard.locator('.ticket-state')).toHaveText('Ready to review');
  await expect(ownCard.getByRole('img', { name: 'Not checked', exact: true })).toBeVisible();
  await expect(card(page, passedID).getByRole('button', { name: cardButton, exact: true })).toHaveCount(0);

  const peek = page.getByRole('dialog', { name: 'Request review' });
  await ownCard.locator('[data-thread-id]').click();
  await expect(peek.getByRole('heading', { level: 2 })).toHaveText(own.title);
  await peek.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(peek).toHaveCount(0);

  const button = ownCard.getByRole('button', { name: cardButton, exact: true });
  await button.click();
  await expect(ownCard.getByRole('button', { name: 'Asking…', exact: true })).toBeDisabled();
  await expect(ownCard.locator(`[data-thread-id="${ownID}"]`)).toHaveAttribute('aria-pressed', 'false');
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
  release();

  await expect(lane(page, 'work').locator(`[data-thread-id="${ownID}"]`)).toBeVisible();
  await expect(card(page, ownID).getByRole('button', { name: cardButton, exact: true })).toHaveCount(0);
  expect(posts).toBe(1);
  expect(postedBody).toEqual({ repository: 'fixture', task: checkRequestTask });
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
});

test('a card whose check failed offers the same follow-up and shows a plain error when it is not sent', async ({ page }, testInfo) => {
  await mockBoard(page, () => [failed]);
  await page.route(`**/ui/api/v1/threads/${failedID}/jobs`, (route) => route.fulfill({ status: 503, json: { error: { code: 'not_ready', message: 'Service is not ready.' } } }));
  await signIn(page, testInfo);

  const failedCard = card(page, failedID);
  await expect(failedCard.locator('.ticket-state')).toHaveText('Ready to review');
  await expect(failedCard.getByRole('img', { name: 'A check failed', exact: true })).toBeVisible();
  await failedCard.hover();
  const button = failedCard.getByRole('button', { name: cardButton, exact: true });
  await button.click();
  await expect(failedCard.locator('[data-message="error"]')).toHaveText('Factory is starting up or busy. Nothing was sent. Try again.');
  await expect(button).toBeEnabled();
  await expect(lane(page, 'finished').locator(`[data-thread-id="${failedID}"]`)).toBeVisible();
});

test('the card stays clickable to open the request', async ({ page }, testInfo) => {
  await mockBoard(page, () => [own]);
  await signIn(page, testInfo);
  await card(page, ownID).locator(`[data-thread-id="${ownID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Ask Factory to check this work', exact: true })).toBeVisible();
});

test('a teammate card that was not checked has no check button', async ({ page }, testInfo) => {
  await mockBoard(page, () => [own]);
  await signIn(page, testInfo);
  await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Requests on this project', exact: true })).toBeVisible();
  await expect(card(page, teammateID).getByRole('img', { name: 'Not checked', exact: true })).toBeVisible();
  await expect(card(page, teammateID).getByRole('button', { name: cardButton, exact: true })).toHaveCount(0);
  await card(page, ownID).hover();
  await expect(card(page, ownID).getByRole('button', { name: cardButton, exact: true })).toBeVisible();
});

test('a finished card whose checks all passed says how many passed in the calm tone, with no check button', async ({ page }, testInfo) => {
  await mockBoard(page, () => [passed, passedOne, plain, own]);
  await signIn(page, testInfo);

  // The check result is one small icon named for screen readers; the single status chip still says Ready to review.
  await expect(card(page, passedID).locator('.ticket-state')).toHaveText('Ready to review');
  const passedCheck = card(page, passedID).getByRole('img', { name: 'All 2 checks passed', exact: true });
  await expect(passedCheck).toHaveAttribute('data-check', 'passed');
  await expect(card(page, passedID).getByRole('button', { name: cardButton, exact: true })).toHaveCount(0);
  await expect(card(page, passedOne.id).getByRole('img', { name: '1 check passed', exact: true })).toBeVisible();
  await expect(card(page, passedOne.id).getByRole('button', { name: cardButton, exact: true })).toHaveCount(0);
  await expect(card(page, plain.id).locator('.ticket-state')).toHaveText('Ready to review');
  await expect(card(page, plain.id).locator('.ticket-check')).toHaveCount(0);
  await expect(card(page, ownID).getByRole('img', { name: 'Not checked', exact: true })).toHaveAttribute('data-check', 'unchecked');
  await card(page, ownID).hover();
  await expect(card(page, ownID).getByRole('button', { name: cardButton, exact: true })).toBeVisible();

  await page.setViewportSize({ width: 360, height: 740 });
  await expect(passedCheck).toBeVisible();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
});
