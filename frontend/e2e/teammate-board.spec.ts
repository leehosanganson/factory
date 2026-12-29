import { expect, test, reopen } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { colour } from './colours.js';

// A teammate on the same project sees the project's requests read-only, with no owner controls.
// The thread responses are the only mocked parts; the sign-in is the real runtime.
// The server maps an owner's pending question to in_progress for a teammate, so the mocks do too.
const ownThreadID = 'teammate-own-thread';
const otherThreadID = 'teammate-other-thread';
const waitingThreadID = 'teammate-waiting-thread';
const created = '2026-01-01T12:00:00Z';
const ownThread = { id: ownThreadID, title: 'Add a greeting to hello.txt', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' };
const otherThread = { id: otherThreadID, title: 'Rename the sample heading', agent: 'Claude Code', run_agent: 'Claude Code', status: 'done', created_at: created, updated_at: created, mine: false, project: 'fixture' };
const waitingThread = { id: waitingThreadID, title: 'Tighten the README wording', agent: 'Claude Code', run_agent: 'Claude Code', owner: 'carol', owner_name: 'Carol Chen', status: 'in_progress', created_at: created, updated_at: created, mine: false, project: 'fixture' };
const changes = [{ path: 'hello.txt', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+hello\n+from\n+Factory\n' }];
const otherDetail = {
  thread: otherThread,
  read_only: true,
  jobs: [{
    id: 'teammate-other-job', specification: { task: 'Private original request', repository: 'fixture' }, status: 'succeeded', created_at: created, updated_at: created,
    pull_request: { url: 'https://github.com/example/fixture/pull/12', number: 12 },
    changes, verification: { checks: [{ name: 'tests', outcome: 'passed' }], limitations: ['Agent-reported completion is not an independent correctness verdict.', 'The sandbox or model gateway on the Worker failed, not the agent.'] },
  }],
};
const waitingDetail = {
  thread: waitingThread,
  read_only: true,
  jobs: [{ id: 'teammate-waiting-job', status: 'running', created_at: created, updated_at: created }],
};

// shot captures an element in page coordinates and stops at 900px, so phone shots stay short.
async function shot(page: Page, locator: Locator, path: string) {
  await locator.scrollIntoViewIfNeeded();
  const box = await locator.boundingBox();
  if (!box) throw new Error('Screenshot target has no box');
  const scroll = await page.evaluate(() => ({ x: window.scrollX, y: window.scrollY }));
  await page.screenshot({ path, fullPage: true, clip: { x: box.x + scroll.x, y: box.y + scroll.y, width: box.width, height: Math.min(box.height, 900) } });
}

async function signIn(page: Page, fixtureURL: string, token: string) {
  await page.goto(fixtureURL);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

async function mockBoard(page: Page) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [ownThread] } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({
    json: { threads: [ownThread, otherThread, waitingThread], has_more: false },
  }));
  await page.route(`**/ui/api/v1/threads/${otherThreadID}`, (route) => route.fulfill({ json: otherDetail }));
  await page.route(`**/ui/api/v1/threads/${waitingThreadID}`, (route) => route.fulfill({ json: waitingDetail }));
}

async function runtimeFixture(testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function openEveryone(page: Page, testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }) {
  const fixture = await runtimeFixture(testInfo);
  await mockBoard(page);
  await signIn(page, fixture.url, fixture.submitterToken);
  await reopen(page);
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  await expect(page.getByRole('region', { name: "Everyone's tickets", exact: true })).toBeVisible();
}

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`teammate view on ${name}`, () => {
    test.use({ viewport });

    test('the switch shows one selected option and teammate cards are marked and read-only', async ({ page }, testInfo) => {
      await openEveryone(page, testInfo);
      const scope = page.getByRole('group', { name: 'Which tickets to show' });
      const everyone = scope.getByRole('button', { name: 'Everyone', exact: true });
      const mine = scope.getByRole('button', { name: 'Mine', exact: true });
      await expect(everyone).toHaveAttribute('aria-pressed', 'true');
      await expect(mine).toHaveAttribute('aria-pressed', 'false');
      await expect(everyone).toHaveCSS('color', await colour(page, 'accent'));
      expect(await everyone.evaluate(el => getComputedStyle(el, '::before').height)).toBe('2px');
      await expect(mine).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      const card = page.locator(`[data-thread-id="${otherThreadID}"]`).locator('xpath=ancestor::article[1]');
      await expect(card).toHaveAccessibleName("Someone else's ticket");
      await expect(card.getByText('fixture', { exact: true })).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0);
      await await shot(page, scope, testInfo.outputPath(`switch-everyone-${name}.png`));
      await await shot(page, card, testInfo.outputPath(`teammate-card-${name}.png`));
      await mine.click();
      await expect(mine).toHaveAttribute('aria-pressed', 'true');
      await await shot(page, scope, testInfo.outputPath(`switch-mine-${name}.png`));
    });

    test('a teammate sees the result and can discuss a question without seeing the first request or controlling jobs', async ({ page }, testInfo) => {
      await openEveryone(page, testInfo);
      // On a phone the empty review is left out, so the lanes come first.
      await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toHaveCount(0);
      await expect(page.getByText('send a follow-up', { exact: false })).toHaveCount(0);
      const waitingCard = page.locator(`[data-thread-id="${waitingThreadID}"]`).locator('xpath=ancestor::article[1]');
      await expect(waitingCard.locator('.ticket-open')).toHaveText(waitingThread.title);
      // A card has one face: the agent's. Its name also says who looks after the ticket.
      await expect(waitingCard.locator('.ticket-agent')).toHaveAccessibleName(/Claude Code.*reviewer Carol Chen/);
      const progress = waitingCard.locator('.ticket-progress');
      // The Working lane says the state, so the card does not repeat it.
      await expect(progress.locator('.ticket-state')).toHaveCount(0);
      await expect(progress.locator('.agent-face')).toHaveCount(1);
      await expect(progress.locator('.ticket-owner')).toHaveCount(0);
      const label = waitingCard.locator('.ticket-label');
      expect(await label.evaluate(el => el.scrollWidth <= el.clientWidth && el.clientHeight < 40)).toBe(true);
      await expect(waitingCard.getByText('Needs your answer', { exact: false })).toHaveCount(0);
      await expect(waitingCard.locator('.status-chip')).toHaveCount(0);
      await await shot(page, waitingCard, testInfo.outputPath(`teammate-waiting-card-${name}.png`));

      const timeline = [
        { id: 'seen', kind: 'comment', author_kind: 'person', author: 'May', body: 'Keep this.', delivery: 'delivered', created_at: created },
        { id: 'q', kind: 'question', author_kind: 'agent', author: 'Agent', body: 'Which heading?', created_at: created }];
      await page.route('**/threads/' + otherThreadID + '/entries?*', route => route.fulfill({ json: { entries: timeline, has_more: false } }));
      await page.route('**/threads/' + otherThreadID + '/comments', route => {
        expect(route.request().headers()['idempotency-key']).toBeTruthy();
        const entry = { id: 'reply', kind: 'comment', author_kind: 'person', author: 'Carol', delivery: 'none', body: route.request().postDataJSON().body, created_at: created };
        timeline.push(entry);
        return route.fulfill({ json: { entry } });
      });
      await page.locator(`[data-thread-id="${otherThreadID}"]`).click();
      const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
      await expect(review.getByRole('heading', { level: 2 })).toBeVisible();
      await expect(review.getByText('Read only. You can comment', { exact: false })).toBeVisible();
      await expect(review.locator('.trust-line, .run-place')).toHaveCount(0);
      await expect(review.locator('.outcome-sentence')).toHaveCount(0);
      await expect(review.locator('.request-context .ticket-agent')).toHaveAccessibleName('Claude Code');
      await expect(review.getByRole('img', { name: 'Any agent' }).locator('[data-kind=agent]')).toBeVisible();
      await expect(review).not.toContainText(/Waiting for your review|Approved by|Changes requested by|Merged by|closed without merging/);
      // The limits of the checks are for the person who holds the request; a teammate reads the results only.
      await review.locator('.check-mark').click();
      await expect(review.locator('.check-results > li')).toHaveText(['Project tests passed.']);
      await expect(review).not.toContainText(/correctness verdict|model gateway/);
      const link = review.getByRole('link', { name: 'Review changes, pull request #12', exact: true });
      await expect(link).toHaveAttribute('href', 'https://github.com/example/fixture/pull/12');
      await expect(review.locator('.file-total')).toHaveText('1 file');
      await expect(review.locator('.changed-files, .diff-line')).toHaveCount(0);
      for (const control of ['Stop', 'Check this work']) {
        await expect(review.getByRole('button', { name: control, exact: true })).toHaveCount(0);
      }
      await expect(review.getByRole('button', { name: 'Send back' })).toHaveCount(0);
      await expect(review.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toHaveCount(0);
      await expect(review.getByText('Needs your answer', { exact: false })).toHaveCount(0);
      await expect(review.getByText('Which heading?')).toBeVisible();
      await review.getByPlaceholder('Add a comment').fill('Use the second heading.');
      await review.getByRole('button', { name: 'Comment', exact: true }).click();
      await expect(review.getByText('Use the second heading.')).toBeVisible();
      await expect(review.getByRole('img', { name: 'Seen by the agent', exact: true })).toBeVisible();
      await expect(review.getByRole('img', { name: 'The agent will see this on its next run', exact: true })).toBeVisible();
      await expect(review).not.toContainText('Private original request');
      await await shot(page, review, testInfo.outputPath(`teammate-request-${name}.png`));

      await page.getByRole('button', { name: 'Close', exact: true }).click();
      await page.locator(`[data-thread-id="${waitingThreadID}"]`).click();
      await expect(page.getByText('Needs your answer', { exact: false })).toHaveCount(0);
      await expect(review.getByRole('button', { name: 'Answer', exact: true })).toHaveCount(0);
      await expect(review.getByRole('heading', { level: 2 })).toHaveText('Tighten the README wording');
      await expect(review.getByText('Working', { exact: true })).toHaveCount(1);
      await expect(review.locator('.trust-line, .run-place')).toHaveCount(0);
      await expect(review).not.toContainText('Done by');
      await await shot(page, review, testInfo.outputPath(`teammate-waiting-request-${name}.png`));
    });
  });
}

test('a teammate request stays redacted on its full page', async ({ page }, testInfo) => {
  const fixture = await runtimeFixture(testInfo);
  await page.route(`**/ui/api/v1/threads/${failedTeammateID}`, route => route.fulfill({ json: failedDetail }));
  await signIn(page, fixture.url, fixture.submitterToken);
  await page.goto(new URL(`#request/${failedTeammateID}/page`, fixture.url).href);
  const review = page.getByRole('region', { name: 'Ticket review' });
  await expect(review.getByRole('heading', { level: 2 })).toHaveText(failedTeammate.title);
  await expect(review).toContainText('Read only. You can comment');
  await expect(review).not.toContainText(/Private reason|Private agent|Private task|Private question|Partway through/);
  await expect(review.locator('.decision-block, .submitted-specification, .comment-composer[data-answering]')).toHaveCount(0);
});

// A teammate's failed request shows the same caution and closed disclosure, and still no owner controls.
const failedTeammateID = 'teammate-failed-thread';
const failedTeammate = { id: failedTeammateID, outcome: 'failed', failure_reason: 'Private reason', agent: 'Private agent', title: 'Tidy the README', status: 'need_attention', created_at: created, updated_at: created, mine: false, project: 'fixture' };
const failedDetail = {
  thread: failedTeammate,
  read_only: true,
  jobs: [{
    id: 'teammate-failed-job', status: 'failed', created_at: created, updated_at: created, changes, reply: 'Partway through.',
    specification: { repository: 'fixture', task: 'Private task' }, awaiting_answer: { question: 'Private question' }, download: true,
    verification: { checks: [{ name: 'tests', outcome: 'not_completed' }], limitations: ['Agent-reported completion is not an independent correctness verdict.'] },
  }],
};

for (const [failure, reason] of [
  ['no_changes', 'The agent finished without changing any files, so there is no pull request.'],
  ['timeout', 'The run reached its time limit.'],
]) {
  test(`a teammate sees ${failure} but not the agent reply`, async ({ page }, info) => {
    const fixture = await runtimeFixture(info);
    const thread = { ...failedTeammate, failure, failure_reason: reason };
    await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: [ownThread] } }));
    await page.route('**/ui/api/v1/threads?scope=project', route => route.fulfill({ json: { threads: [ownThread, thread], has_more: false } }));
    await page.route(`**/ui/api/v1/threads/${failedTeammateID}`, route => route.fulfill({ json: { ...failedDetail, thread } }));
    await signIn(page, fixture.url, fixture.submitterToken);
    await reopen(page);
    await page.getByRole('button', { name: 'Everyone', exact: true }).click();
    const card = page.locator('[data-thread-id="teammate-failed-thread"]');
    await expect(page.locator('article').filter({ has: card }).locator('.ticket-reason')).toHaveText(reason);
    await card.click();
    const review = page.getByRole('dialog', { name: 'Ticket review' });
    await expect(review).toContainText(reason);
    await expect(review).toContainText('You can comment');
    await expect(review).not.toContainText(/Partway through|Reply from a failed run/);
  });
}

test('a teammate failed request shows the unfinished caution behind a closed disclosure, with no controls', async ({ page }, testInfo) => {
  const fixture = await runtimeFixture(testInfo);
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [ownThread] } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({ json: { threads: [ownThread, otherThread, waitingThread, failedTeammate], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${failedTeammateID}`, (route) => route.fulfill({ json: failedDetail }));
  await signIn(page, fixture.url, fixture.submitterToken);
  await reopen(page);
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  await expect(page.getByRole('region', { name: "Everyone's tickets", exact: true })).toBeVisible();
  // A teammate cannot act on someone else's failure, so it sits in Done for them.
  const failed = page.getByRole('region', { name: 'Done' });
  await expect(failed.getByText('Run failed', { exact: true })).toBeVisible();
  await expect(failed).not.toContainText(/Private reason|Private agent/);
  await failed.getByText('Tidy the README').click();
  const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  await expect(review.getByText('Read only. You can comment', { exact: false })).toBeVisible();
  await expect(review).not.toContainText(/Private reason|Private agent|Private task|Private question|Partway through/);
  await expect(review.locator('.decision-block, .submitted-specification, .comment-composer[data-answering]')).toHaveCount(0);
  await expect(review.locator('.unfinished-caution')).toHaveText("Don't use these changes yet. They are unfinished.");
  await expect(review.locator('.unfinished-changes')).not.toHaveAttribute('open', '');
  await expect(review.locator('.changed-files')).toBeHidden();
  await review.getByText('Show the unfinished changes', { exact: true }).click();
  await expect(review.locator('.changed-files')).toContainText('hello.txt');
  await expect(review.getByPlaceholder('Add a comment')).toBeVisible();
  for (const control of ['Send back', 'Close ticket', 'Stop', 'Check this work', 'Start again', 'Approve', 'Undo', 'Save for reuse']) {
    await expect(review.getByRole('button', { name: control, exact: true })).toHaveCount(0);
  }
  await expect(review.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toHaveCount(0);
  await expect(review.getByRole('button', { name: 'Send back' })).toHaveCount(0);
});
