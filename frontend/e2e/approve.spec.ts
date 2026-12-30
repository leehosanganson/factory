import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Approve on the review sheet merges the request's pull request through POST /v1/threads/{id}/merge.
// The thread listing, the request, its discussion and the merge are mocked so each answer is fixed;
// the sign-in is the real runtime. No call reaches GitHub.
const id = 'approve-request';
const now = '2026-12-21T10:00:00Z';
const prLink = 'https://github.com/example/site/pull/3';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];

type Refusal = { status: number; code: string; message: string };
type Mock = {
  merges: number;
  merged: boolean;
  // refuse answers the next merges with a refusal instead of merging.
  refuse?: Refusal;
  // hold keeps the merge answer back until it resolves.
  hold?: Promise<void>;
};

async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
}

async function signIn(page: Page, token: string) {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// mockRequest serves a finished request whose pull request is waiting for review. pullRequest overrides the
// pull_request fields; readOnly serves it the way a teammate (or an owner who did not submit it) reads it.
async function mockRequest(page: Page, pullRequest: object, options: { readOnly?: boolean; ownerMine?: boolean; followUp?: boolean } = {}): Promise<Mock> {
  const mock: Mock = { merges: 0, merged: false };
  const thread = () => ({
    id, title: 'Fix the footer', status: 'done', created_at: now, updated_at: now, project: 'site',
    ...(options.readOnly ? { mine: false, owner: 'alice', owner_name: 'Alice', owner_mine: options.ownerMine === true } : { pull_request: { url: prLink, number: 3 } }),
    ...(options.followUp ? { outcome: 'failed', failure: 'no_changes' } : {}),
    ...(mock.merged ? { completed_at: now } : {}),
  });
  const job = () => ({
    id: 'approve-job', status: 'succeeded', created_at: now, updated_at: now, changes,
    verification: { limitations: ['Agent-reported completion is not an independent correctness verdict.', 'No operator-configured verification checks were run.'] },
    ...(options.readOnly ? {} : { reply: 'Updated the footer links.', specification: { repository: 'site', task: 'Fix the footer links' } }),
    pull_request: mock.merged
      ? { url: prLink, number: 3, review: { state: 'merged', by: 'maya', at: now } }
      : { url: prLink, number: 3, review: { state: 'waiting' }, ...pullRequest },
  });
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread()] } }));
  const followUp = { id: 'later', status: 'failed', created_at: now, updated_at: now,
    ...(options.readOnly ? {} : { specification: { repository: 'site', task: 'Why?' } }) };
  await page.route(`**/ui/api/v1/threads/${id}`, (route: Route) => route.fulfill({ json: { thread: thread(), jobs: options.followUp ? [job(), followUp] : [job()], ...(options.readOnly ? { read_only: true } : {}) } }));
  await page.route(`**/ui/api/v1/threads/${id}/entries**`, (route: Route) => route.fulfill({ json: {
    entries: mock.merged ? [{ id: 'merge-entry', kind: 'comment', author: 'alice', author_name: 'Alice', author_kind: 'person', body: 'Merged pull request #3 (squash).', created_at: now }] : [],
    has_more: false, next_cursor: '',
  } }));
  await page.route(`**/ui/api/v1/threads/${id}/merge`, async (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    mock.merges++;
    await mock.hold;
    if (mock.refuse) return route.fulfill({ status: mock.refuse.status, json: { error: { code: mock.refuse.code, message: mock.refuse.message } } });
    mock.merged = true;
    await route.fulfill({ json: { thread: thread(), merged: true, already_merged: false } });
  });
  return mock;
}

async function openRequest(page: Page) {
  await page.evaluate((target) => { window.location.hash = target; }, `#request/${id}`);
  await expect(page.locator('.thread-result h2')).toHaveText('Fix the footer');
}

const sheet = (page: Page) => page.locator('.thread-result');
const approveButton = (page: Page) => sheet(page).getByRole('button', { name: /^(Approve( earlier result)?|Merging…)$/i });
// Nothing checked these results, so Approve asks first. approve-question.spec.ts covers the question itself.
async function approveAnyway(page: Page) {
  await approveButton(page).click();
  await sheet(page).getByRole('button', { name: 'Approve anyway', exact: true }).click();
}

test.describe('Approve on the review sheet', () => {
  test('shows Approve only when the pull request can merge, with the GitHub link beside it', async ({ page }) => {
    const { submitterToken } = await fixture();
    await mockRequest(page, { can_merge: true });
    await signIn(page, submitterToken);
    const card = page.locator('.ticket-lane .request-card');
    await expect(card).toHaveAccessibleName('Ready to review');
    await card.getByRole('button', { name: 'Fix the footer' }).press('Enter');
    const approve = approveButton(page);
    await expect(approve).toHaveText('Approve');
    const link = sheet(page).locator('.decision-actions').getByRole('link', { name: 'Review changes, pull request #3' });
    await expect(link).toHaveAttribute('href', prLink);
    await expect(link).toHaveText('Review PR #3');
    // The review happens here, so nothing says it waits on GitHub.
    await expect(sheet(page)).not.toContainText('Waiting for your review');
    await expect(sheet(page).locator('.outcome-sentence')).toHaveCount(0);
    // Approve is the primary action; Send back below is plain secondary.
    const colours = await approve.evaluate((button) => {
      const probe = document.createElement('span');
      probe.style.color = 'var(--action)';
      document.body.append(probe);
      const action = getComputedStyle(probe).color;
      probe.remove();
      return { action, background: getComputedStyle(button).backgroundColor };
    });
    expect(colours.background).toBe(colours.action);
    await sheet(page).getByLabel('Add a comment').fill('Please also fix the header.');
    const sendBack = sheet(page).getByRole('button', { name: 'Send back' });
    await expect(sendBack).toBeEnabled();
    expect(await sendBack.evaluate((button) => getComputedStyle(button).backgroundColor)).not.toBe(colours.action);
  });

  for (const [name, pullRequest] of [['false', { can_merge: false }], ['missing', {}]] as const) {
    test(`hides Approve when can_merge is ${name}, and keeps the link`, async ({ page }) => {
      const { submitterToken } = await fixture();
      await mockRequest(page, pullRequest);
      await signIn(page, submitterToken);
      await openRequest(page);
      await expect(sheet(page).locator('.decision-actions').getByRole('link', { name: 'Review on GitHub (#3)' })).toBeVisible();
      await expect(approveButton(page)).toHaveCount(0);
      await expect(sheet(page).locator('.outcome-sentence')).toHaveCount(0);
    });
  }

  test('never shows Approve to a teammate, even if can_merge were sent', async ({ page }) => {
    const { submitterToken } = await fixture();
    await mockRequest(page, { can_merge: true }, { readOnly: true });
    await signIn(page, submitterToken);
    await openRequest(page);
    await expect(sheet(page).getByText('Read only.')).toBeVisible();
    await expect(sheet(page).getByRole('link', { name: 'Review changes, pull request #3' })).toBeVisible();
    await expect(approveButton(page)).toHaveCount(0);
  });

  test('offers Approve to the owner of a request someone else submitted', async ({ page }) => {
    const { submitterToken } = await fixture();
    const mock = await mockRequest(page, { can_merge: true }, { readOnly: true, ownerMine: true });
    await signIn(page, submitterToken);
    await openRequest(page);
    await expect(sheet(page).getByRole('link', { name: 'Review changes, pull request #3' })).toBeVisible();
    await approveAnyway(page);
    await expect(sheet(page).getByText('Merged pull request #3 (squash).')).toBeVisible();
    await expect(approveButton(page)).toHaveCount(0);
    expect(mock.merges).toBe(1);
  });

  for (const readOnly of [false, true]) {
    test(`${readOnly ? 'owner' : 'submitter'} merges an earlier pull request after a failed follow-up`, async ({ page }) => {
      const { submitterToken } = await fixture();
      const mock = await mockRequest(page, { can_merge: true, review: { state: readOnly ? 'waiting' : 'approved' } }, { readOnly, ownerMine: true, followUp: true });
      await signIn(page, submitterToken);
      await openRequest(page);
      const decision = sheet(page).locator('.decision-block').filter({ has: page.locator('.approve-note') });
      await expect(approveButton(page)).toBeVisible();
      await expect(decision).toContainText('Approve merges the pull request from an earlier run.');
      await expect(decision).toContainText(readOnly ? 'Waiting for review.' : 'Approved on GitHub');
      const link = sheet(page).locator('.ticket-choice').getByRole('link', { name: 'Review changes, pull request #3' });
      await expect(link).toHaveAttribute('href', prLink);
      await expect((readOnly ? sheet(page) : decision).locator('.file-total')).toHaveText('1 file');
      if (!readOnly) {
        const failed = sheet(page).locator('.thread-block[data-status=failed]');
        await expect(failed.getByRole('button', { name: 'Start again' })).toHaveClass(/secondary/);
        await expect(failed.getByRole('button', { name: 'Approve' })).toHaveCount(0);
        await expect(sheet(page).locator('.ticket-choice').getByRole('button').last()).toHaveText('Approve');
      }
      const request = page.waitForRequest(`**/threads/${id}/merge`);
      await approveAnyway(page);
      expect((await request).headers()['if-match']).toBe('"later"');
      await expect(approveButton(page)).toHaveCount(0);
      expect(mock.merges).toBe(1);
    });
  }

  test('pressing Approve shows Merging…, then the merged request in Done', async ({ page }) => {
    const { token } = await fixture();
    let release = () => {};
    const mock = await mockRequest(page, { can_merge: true });
    mock.hold = new Promise<void>((resolve) => { release = resolve; });
    await signIn(page, token);
    await openRequest(page);
    const approve = approveButton(page);
    await expect(sheet(page).locator('.check-mark')).toContainText('Not checked');
    await approve.press('Enter');
    await sheet(page).getByRole('button', { name: 'Approve anyway', exact: true }).press('Enter');
    await expect(approve).toHaveText('Merging…');
    await expect(approve).toBeFocused();
    await expect(approve).toHaveCSS('outline-style', 'solid');
    await expect(approve).toHaveAttribute('aria-disabled', 'true');
    await expect(approve).toHaveCSS('box-shadow', /inset.*2px|2px.*inset/);
    await expect(approve).toHaveCSS('cursor', 'wait');
    release();
    await expect(page.locator('[data-announcer="polite"]')).toContainText('Approved. Pull request #3 merged.');
    const decision = sheet(page).locator('.decision-block');
    await expect(decision.locator('.outcome-sentence')).toContainText('Merged by @maya');
    await expect(sheet(page).locator('.status-chip').first()).toHaveText(/Done/);
    await expect(sheet(page).locator('.check-mark')).toContainText('Not checked');
    await expect(approveButton(page)).toHaveCount(0);
    await expect(sheet(page).getByRole('list', { name: 'Discussion' }).getByText('Merged pull request #3 (squash).')).toBeVisible();
    await expect(page.locator(`section[data-lane="done"] [data-thread-id="${id}"]`)).toHaveCount(1);
    expect(mock.merges).toBe(1);
  });

  test('an operator approves a request someone else submitted, from its redacted job', async ({ page }) => {
    const { token } = await fixture();
    const mock: Mock = { merges: 0, merged: false };
    const thread = () => ({ id, status: 'done', created_at: now, updated_at: now, ...(mock.merged ? { completed_at: now } : {}) });
    // The operator's view of another person's request: no specification, reply or changes, only the pull request it may approve.
    const job = () => ({
      id: 'approve-job', status: 'succeeded', created_at: now, updated_at: now,
      ...(mock.merged ? {} : { pull_request: { url: prLink, number: 3, review: { state: 'waiting' }, can_merge: true } }),
    });
    await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread()] } }));
    await page.route(`**/ui/api/v1/threads/${id}`, (route: Route) => route.fulfill({ json: { thread: thread(), jobs: [job()] } }));
    await page.route(`**/ui/api/v1/threads/${id}/entries**`, (route: Route) => route.fulfill({ json: {
      entries: mock.merged ? [{ id: 'merge-entry', kind: 'comment', author: 'ops', author_name: 'Operator', author_kind: 'person', body: 'Merged pull request #3 (squash).', created_at: now }] : [],
      has_more: false, next_cursor: '',
    } }));
    await page.route(`**/ui/api/v1/threads/${id}/merge`, async (route: Route) => {
      mock.merges++;
      mock.merged = true;
      await route.fulfill({ json: { thread: thread(), merged: true, already_merged: false } });
    });
    await signIn(page, token);
    await page.evaluate((target) => { window.location.hash = target; }, `#request/${id}`);
    await expect(approveButton(page)).toHaveText('Approve');
    await expect(sheet(page).locator('.decision-actions').getByRole('link', { name: 'Review changes, pull request #3' })).toHaveAttribute('href', prLink);
    await approveAnyway(page);
    await expect(sheet(page).getByRole('list', { name: 'Discussion' }).getByText('Merged pull request #3 (squash).')).toBeVisible();
    await expect(approveButton(page)).toHaveCount(0);
    expect(mock.merges).toBe(1);
  });

  test('a double press sends one request', async ({ page }) => {
    const { submitterToken } = await fixture();
    let release = () => {};
    const mock = await mockRequest(page, { can_merge: true });
    mock.hold = new Promise<void>((resolve) => { release = resolve; });
    await signIn(page, submitterToken);
    await openRequest(page);
    const approve = approveButton(page);
    await approve.dblclick();
    await expect(sheet(page).getByRole('group', { name: 'Approve anyway?' })).toBeFocused();
    expect(mock.merges).toBe(0);
    await sheet(page).getByRole('button', { name: 'Approve anyway', exact: true }).dblclick();
    await expect(approve).toHaveText('Merging…');
    await approve.click({ force: true }); // aria-disabled keeps it focusable, so a press still lands and must do nothing.
    await approve.press('Enter');
    release();
    await expect(sheet(page).getByText('Merged pull request #3 (squash).')).toBeVisible();
    expect(mock.merges).toBe(1);
  });

  const refusals: [Refusal, boolean][] = [
    [{ status: 409, code: 'checks_pending', message: 'Checks are still running. Try again in a minute.' }, true],
    [{ status: 409, code: 'checks_failed', message: 'Checks failed on GitHub. Send it back for changes.' }, true],
    [{ status: 409, code: 'review_required', message: 'GitHub needs an approving review before this can merge.' }, true],
    [{ status: 409, code: 'conflicts', message: 'This change conflicts with newer work. Send it back to fix the conflicts.' }, true],
    [{ status: 409, code: 'behind', message: 'This change is behind the project. Refresh the ticket and choose Update. If it is not offered, update on GitHub.' }, true],
    [{ status: 409, code: 'branch_changed', message: 'The pull request changed after this run. Review it on GitHub.' }, false],
    [{ status: 422, code: 'not_permitted', message: "Factory's GitHub access may not merge this pull request." }, true],
    [{ status: 409, code: 'merge_in_progress', message: 'This request is already being approved.' }, true],
    [{ status: 503, code: 'provider_unavailable', message: 'GitHub is not responding. Try again in a minute.' }, true],
    [{ status: 409, code: 'changes_requested', message: 'A reviewer asked for changes. Send it back before approving.' }, false],
    [{ status: 409, code: 'pr_closed', message: 'This pull request was closed on GitHub.' }, false],
    [{ status: 422, code: 'not_available', message: 'Approve is not available for this project. Merge the change where it is hosted.' }, false],
  ];
  for (const [refusal, retry] of refusals) {
    test(`a refusal shows its words: ${refusal.code}`, async ({ page }) => {
      const { submitterToken } = await fixture();
      const mock = await mockRequest(page, { can_merge: true });
      mock.refuse = refusal;
      await signIn(page, submitterToken);
      await openRequest(page);
      await approveAnyway(page);
      const error = sheet(page).locator('.ticket-choice [data-message="error"]');
      await expect(error).toHaveText(refusal.message);
      await expect(page.locator('[data-announcer="assertive"]')).toContainText(refusal.message);
      // The words sit above the buttons, and the link to GitHub stays.
      const row = (await sheet(page).locator('.ticket-choice .decision-actions').boundingBox())!;
      const words = (await error.boundingBox())!;
      expect(words.y + words.height).toBeLessThanOrEqual(row.y);
      await expect(sheet(page).locator('.ticket-choice').getByRole('link', { name: 'Review changes, pull request #3' })).toBeVisible();
      if (retry) {
        await expect(approveButton(page)).toHaveText('Approve');
        await expect(approveButton(page)).not.toHaveAttribute('aria-disabled');
        mock.refuse = undefined;
        await approveAnyway(page);
        await expect(sheet(page).getByText('Merged pull request #3 (squash).')).toBeVisible();
        expect(mock.merges).toBe(2);
      } else {
        await expect(approveButton(page)).toHaveCount(0);
        await expect(sheet(page)).not.toContainText('Waiting for your review');
        expect(mock.merges).toBe(1);
      }
    });
  }
});

const refusal = 'A newer run is available. Review it before approving.';

async function openResult(page: Page, kind: 'practice' | 'answer', reader = false) {
  const state = { done: false, refuse: false };
  const thread = () => ({
    id, title: kind === 'practice' ? 'Fix the footer' : 'Check the footer', project: 'local', status: 'done', created_at: now, updated_at: now,
    ...(state.done ? { completed_at: now } : {}),
  });
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: [thread()] } }));
  const path = '**/ui/api/v1/threads/' + id;
  await page.route(path, route => route.fulfill({ json: {
    thread: thread(), read_only: reader,
    jobs: [{ id: 'result-job', status: 'succeeded', created_at: now, updated_at: now,
      ...(reader ? {} : {
        can_accept: !state.done, specification: { repository: 'local', task: thread().title },
        ...(kind === 'answer' ? { reply: 'The footer links already work.' } : { download: true, changes, reply: 'Updated the footer links.' }),
      }),
    }],
  } }));
  await page.route(path + '/entries**', route => route.fulfill({ json: {
    entries: [
      ...(!reader && kind === 'answer' ? [{ id: 'reply:result-job', job_id: 'result-job', kind: 'result', author_kind: 'agent', author: 'helper', author_name: 'Pi', body: 'The footer links already work.', created_at: now }] : []),
      ...(state.done ? [{ id: 'receipt', kind: 'comment', author: 'alice', author_name: 'Alice', author_kind: 'person', body: 'Alice approved this result.', created_at: now }] : []),
    ],
    has_more: false, next_cursor: '',
  } }));
  await page.route(path + '/merge', route => {
    expect(route.request().method()).toBe('POST');
    expect(route.request().headers()['if-match']).toBe('"result-job"');
    if (state.refuse) return route.fulfill({ status: 409, json: { error: { code: 'newer_run', message: refusal } } });
    state.done = true;
    return route.fulfill({ json: { thread: thread(), merged: false, already_merged: false } });
  });
  await signIn(page, (await fixture()).submitterToken);
  await page.evaluate(target => { window.location.hash = target; }, '#request/' + id);
  await expect(sheet(page).locator('h2').first()).toHaveText(thread().title);
  return state;
}

for (const width of [390, 1280]) {
  for (const kind of ['practice', 'answer'] as const) {
    test('submitter accepts the ' + kind + ' result at ' + width, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      const mock = await openResult(page, kind);
      const review = sheet(page);
      const approve = approveButton(page);
      const download = review.getByRole('link', { name: 'Download the changed files (.zip)' });
      await expect(approve).toBeVisible();
      // The sticky decision row ends with the primary action.
      if (width === 390) await expect(review.locator('.ticket-choice button')).toHaveText(['Send back', 'Approve']);
      await expect(review.getByText('No files were changed.', { exact: true })).toHaveCount(kind === 'answer' ? 1 : 0);
      if (kind === 'practice') {
        await expect(approve).toHaveAttribute('title', 'Approve marks this as done. Your files stay as they are.');
        await expect(download).toHaveClass(/secondary/);
        mock.refuse = true;
        await approveAnyway(page);
        await expect(review.getByText(refusal)).toBeVisible();
        await expect(review.getByText('Ready to review', { exact: true })).toBeVisible();
        mock.refuse = false;
      } else {
        await expect(approve).toHaveAttribute('title', 'Approve marks this answer as done.');
        await expect(review.getByText('The footer links already work.')).toBeVisible();
        await expect(download).toHaveCount(0);
      }
      if (kind === 'practice') await approveAnyway(page);
      else await approve.click();
      await expect(review.getByText('Done', { exact: true })).toBeVisible();
      await expect(review.getByText('Alice approved this result.')).toBeVisible();
      await expect(approve).toHaveCount(0);
      await expect(page.locator('[data-announcer="polite"]')).toContainText('Approved. Ticket marked as done.');
      if (kind === 'practice') await expect(download).toHaveClass(/secondary/);
    });
  }
}

// The run after a pull request only answered. Approve is about that answer, and the pull request keeps its link.
test('approves an answer that follows a pull request without merging', async ({ page }) => {
  let done = false;
  const thread = () => ({ id, title: 'Check the footer', project: 'site', status: 'done', created_at: now, updated_at: now, pull_request: { url: prLink, number: 3 }, ...(done ? { completed_at: now } : {}) });
  const path = '**/ui/api/v1/threads/' + id;
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: [thread()] } }));
  await page.route(path, route => route.fulfill({ json: { thread: thread(), assets: [{ title: '', at: now, group: 'changed', kind: 'pull_request', number: 3, url: prLink, state: '', removable: false }], jobs: [
    { id: 'change', status: 'succeeded', created_at: now, updated_at: now, changes, reply: 'Updated the footer links.', specification: { repository: 'site', task: 'Check the footer' }, pull_request: { url: prLink, number: 3 } },
    { id: 'answer', status: 'succeeded', created_at: now, updated_at: now, can_accept: !done, reply: 'The header links already work.', specification: { repository: 'site', task: 'And the header?' } },
  ] } }));
  await page.route(path + '/entries**', route => route.fulfill({ json: { entries: [
    { id: 'reply:change', job_id: 'change', kind: 'result', author_kind: 'agent', author: 'helper', author_name: 'Pi', body: 'Updated the footer links.', created_at: now },
    { id: 'reply:answer', job_id: 'answer', kind: 'result', author_kind: 'agent', author: 'helper', author_name: 'Pi', body: 'The header links already work.', created_at: now },
  ], has_more: false, next_cursor: '' } }));
  await page.route(path + '/merge', route => {
    expect(route.request().headers()['if-match']).toBe('"answer"');
    done = true;
    return route.fulfill({ json: { thread: thread(), merged: false, already_merged: false } });
  });
  await signIn(page, (await fixture()).submitterToken);
  await page.evaluate(target => { window.location.hash = target; }, '#request/' + id);
  const review = sheet(page);
  await expect(review.getByText('No files were changed.', { exact: true })).toBeVisible();
  await expect(review.getByRole('region', { name: 'Changed' }).locator(`a[href="${prLink}"]`)).toBeVisible();
  await expect(approveButton(page)).toHaveText('Approve');
  await expect(approveButton(page)).toHaveAttribute('title', 'Approve marks this answer as done.');
  await approveButton(page).click();
  await expect(page.locator('[data-announcer="polite"]')).toContainText('Approved. Ticket marked as done.');
});

test('a reader sees who can approve a practice result', async ({ page }) => {
  await openResult(page, 'practice', true);
  await expect(approveButton(page)).toHaveCount(0);
  await expect(sheet(page).getByText('The person who sent it, the owner or an admin can approve.')).toBeVisible();
});

test.describe('Approve on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });
  for (const colorScheme of ['light', 'dark'] as const) {
    test(`is tall enough to tap, works from the keyboard and passes axe (${colorScheme})`, async ({ page }) => {
      await page.emulateMedia({ colorScheme });
      const { submitterToken } = await fixture();
      const mock = await mockRequest(page, { can_merge: true });
      mock.refuse = { status: 409, code: 'checks_pending', message: 'Checks are still running. Try again in a minute.' };
      await signIn(page, submitterToken);
      await openRequest(page);
      const approve = approveButton(page);
      await expect(approve).toBeVisible();
      const box = (await approve.boundingBox())!;
      expect(box.height).toBeGreaterThanOrEqual(44);
      expect(box.width).toBeGreaterThanOrEqual(44);
      await approve.focus();
      await page.keyboard.press('Enter');
      // Past the two safe choices, to the last button.
      for (let press = 0; press < 3; press++) await page.keyboard.press('Tab');
      await page.keyboard.press('Enter');
      await expect(sheet(page).locator('.ticket-choice [data-message="error"]')).toHaveText(mock.refuse.message);
      await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
      const results = await new AxeBuilder({ page }).include('.thread-result').withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(results.violations).toEqual([]);
      mock.refuse = undefined;
      await approve.focus();
      await page.keyboard.press('Space');
      // Past the two safe choices, to the last button.
      for (let press = 0; press < 3; press++) await page.keyboard.press('Tab');
      await page.keyboard.press('Space');
      await expect(sheet(page).getByText('Merged pull request #3 (squash).')).toBeVisible();
      expect(mock.merges).toBe(2);
    });
  }
});
